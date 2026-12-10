package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// Blocks contain per-dimension minima and scales, one error norm per vector,
// and row-major uint8 codes. The original file supplies IDs and FP32 scores.
const (
	compactBlockRows = 256
	compactMagic     = "TIMISQ81"
	compactPrefix    = len(compactMagic) + sha256.Size
)

type compactMigration struct {
	checkWrites func() error
	pending     atomic.Bool
	retryAfter  atomic.Int64
}

func (s *CatalogStore) requestCompactMigration() {
	s.compactMigration.pending.Store(true)
}

// PendingCompactIndexMigration is an inexpensive admission check for the shared scheduler.
func (s *Service) PendingCompactIndexMigration() bool {
	return s != nil && s.catalog != nil && s.catalog.compactMigration.pending.Load()
}

// MigrateCompactIndexes waits for a quiet window before opening each published
// index. Once admitted, that file runs under the scheduler's lifetime context.
func (s *Service) MigrateCompactIndexes(ctx context.Context, beforeIndex func(context.Context) error) bool {
	if !s.PendingCompactIndexMigration() {
		return false
	}
	m := &s.catalog.compactMigration
	if time.Now().UnixNano() < m.retryAfter.Load() || !m.pending.Swap(false) {
		return false
	}
	m.retryAfter.Store(0)
	if err := s.catalog.reconcileCompactIndexes(ctx, beforeIndex); err != nil {
		if ctx.Err() == nil {
			log.Printf("timich-agent compact semantic index retrying error=%v", err)
			m.retryAfter.Store(time.Now().Add(time.Minute).UnixNano())
		}
		m.pending.Store(true)
		return false
	}
	return true
}

// CompactIndexMigrationRetryAt returns the next retry reserved by a failed conversion.
func (s *Service) CompactIndexMigrationRetryAt() time.Time {
	if s.PendingCompactIndexMigration() {
		if at := s.catalog.compactMigration.retryAfter.Load(); at != 0 {
			return time.Unix(0, at)
		}
	}
	return time.Time{}
}

func (s *Service) CompactIndexMigrationReady() bool {
	return s.PendingCompactIndexMigration() && time.Now().UnixNano() >= s.catalog.compactMigration.retryAfter.Load()
}

func (s *CatalogStore) reconcileCompactIndexes(ctx context.Context, beforeIndex func(context.Context) error) error {
	dir := filepath.Join(s.root, semanticBinaryIndexDirName)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var failures error
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".active.json") {
			continue
		}
		manifestPath := filepath.Join(dir, entry.Name())
		if err := ctx.Err(); err != nil {
			return err
		}
		manifest, err := readSemanticBinaryActiveManifest(manifestPath)
		if err == nil {
			h := manifest.Header
			profile := semanticIndexFileProfile{h.ModelID, h.VectorSpaceID, h.EmbeddingDim}
			if manifestPath != s.semanticBinaryActiveManifestPath(h.SourceKey, profile) {
				continue
			}
			if beforeIndex != nil {
				if err := beforeIndex(ctx); err != nil {
					return err
				}
			}
			err = s.ensureCompactIndex(ctx, s.semanticBinaryIndexPath(h.SourceKey, profile, h.AssetGeneration), manifest)
		}
		failures = errors.Join(failures, err)
	}
	return failures
}

func compactSize(h semanticBinaryIndexHeader) int64 {
	blocks := (int64(h.NodeCount) + compactBlockRows - 1) / compactBlockRows
	return int64(compactPrefix) + blocks*8*int64(h.EmbeddingDim) + int64(h.NodeCount)*(int64(h.EmbeddingDim)+4) + sha256.Size
}

func verifyCompactFile(ctx context.Context, file *os.File, manifest semanticBinaryActiveManifest) error {
	var prefix [compactPrefix]byte
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Size() != compactSize(manifest.Header) {
		return errSemanticBinaryIndexUnavailable
	}
	if _, err = file.ReadAt(prefix[:], 0); err != nil {
		return err
	}
	if string(prefix[:len(compactMagic)]) != compactMagic || hex.EncodeToString(prefix[len(compactMagic):]) != manifest.FileSHA256 {
		return errSemanticBinaryIndexUnavailable
	}
	hash := sha256.New()
	if _, err = copyWithContext(ctx, hash, io.NewSectionReader(file, 0, info.Size()-sha256.Size)); err != nil {
		return err
	}
	var tail [sha256.Size]byte
	if _, err = file.ReadAt(tail[:], info.Size()-sha256.Size); err != nil {
		return err
	}
	if !bytes.Equal(tail[:], hash.Sum(nil)) {
		return errSemanticBinaryIndexUnavailable
	}
	return nil
}

// Validate an existing sidecar on first use, including when background writes
// are paused. One checksum read at a time avoids concurrent full HDD scans.
func (s *CatalogStore) checkCompactFile(ctx context.Context, file *os.File, m semanticBinaryActiveManifest) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	path := file.Name()
	if s.semanticBinaryIntegrityMatches(path, info, m.FileSHA256) {
		return nil
	}
	s.compactVerifyOnce.Do(func() { s.compactVerifySlot = make(chan struct{}, 1) })
	select {
	case s.compactVerifySlot <- struct{}{}:
		defer func() { <-s.compactVerifySlot }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if s.semanticBinaryIntegrityMatches(path, info, m.FileSHA256) {
		return nil
	}
	invalid := "invalid:" + m.FileSHA256
	if s.semanticBinaryIntegrityMatches(path, info, invalid) {
		return errSemanticBinaryIndexUnavailable
	}
	err = verifyCompactFile(ctx, file, m)
	if err != nil && !errors.Is(err, errSemanticBinaryIndexUnavailable) {
		return err
	}
	after, statErr := file.Stat()
	if statErr != nil {
		return statErr
	}
	if !sameSemanticBinaryFileInfo(info, after) {
		return errSemanticBinaryIndexUnavailable
	}
	digest := m.FileSHA256
	if err != nil {
		digest = invalid
	}
	s.rememberSemanticBinaryIntegrity(path, info, digest)
	return err
}

func (s *CatalogStore) ensureCompactIndex(ctx context.Context, path string, manifest semanticBinaryActiveManifest) error {
	if err := s.verifySemanticBinaryActiveFile(ctx, path, manifest, false); err != nil {
		return err
	}
	target := path + ".sq8"
	file, err := os.Open(target)
	if err == nil {
		info, statErr := file.Stat()
		if statErr == nil && s.semanticBinaryIntegrityMatches(target, info, manifest.FileSHA256) {
			file.Close()
			return nil
		}
		err = s.checkCompactFile(ctx, file, manifest)
		file.Close()
		if err == nil {
			return cleanCompactStagingFiles(target)
		}
		if !errors.Is(err, errSemanticBinaryIndexUnavailable) {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if check := s.compactMigration.checkWrites; check != nil {
		if err := check(); err != nil {
			return err
		}
	}
	source, err := os.Open(path)
	if err != nil {
		return err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return err
	}
	if !s.semanticBinaryIntegrityMatches(path, info, manifest.FileSHA256) {
		return errSemanticBinaryIndexUnavailable
	}
	s.compactPublishMu.Lock()
	current, err := os.Stat(path)
	if err == nil && !sameSemanticBinaryFileInfo(info, current) {
		err = errSemanticBinaryIndexUnavailable
	}
	var temp *os.File
	if err == nil {
		temp, err = os.CreateTemp(filepath.Dir(path), filepath.Base(target)+".*.tmp")
	}
	s.compactPublishMu.Unlock()
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	hash := sha256.New()
	writer := io.MultiWriter(temp, hash)
	digest, err := hex.DecodeString(manifest.FileSHA256)
	if err != nil {
		return err
	}
	if _, err = writer.Write(append([]byte(compactMagic), digest...)); err != nil {
		return err
	}
	if err = writeCompactBlocks(ctx, writer, source, manifest.Header, s.compactMigration.checkWrites); err != nil {
		return err
	}
	if _, err = temp.Write(hash.Sum(nil)); err != nil {
		return err
	}
	if err = temp.Sync(); err != nil {
		return err
	}
	newInfo, err := temp.Stat()
	if err != nil {
		return err
	}
	if newInfo.Size() != compactSize(manifest.Header) {
		return errSemanticBinaryIndexUnavailable
	}
	if err = temp.Close(); err != nil {
		return err
	}
	// Cleanup and activation share this lock. A retired or replaced source
	// cannot acquire a new sidecar after its generation has been collected.
	s.compactPublishMu.Lock()
	defer s.compactPublishMu.Unlock()
	current, err = os.Stat(path)
	if err != nil {
		return err
	}
	if !sameSemanticBinaryFileInfo(info, current) {
		return errSemanticBinaryIndexUnavailable
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = os.Rename(temp.Name(), target); err != nil {
		return err
	}
	if err = syncDirectory(filepath.Dir(path)); err != nil {
		return err
	}
	s.rememberSemanticBinaryIntegrity(target, newInfo, manifest.FileSHA256)
	log.Printf("timich-agent compact semantic index ready generation=%d vectors=%d bytes=%d", manifest.Header.AssetGeneration, manifest.Header.NodeCount, newInfo.Size())
	return cleanCompactStagingFiles(target)
}

// An unclean shutdown can leave a partial file. Once a complete replacement
// exists, any other staging file for exactly this generation is redundant.
func cleanCompactStagingFiles(target string) error {
	dir := filepath.Dir(target)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), filepath.Base(target)+".") || !strings.HasSuffix(entry.Name(), ".tmp") {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func writeCompactBlocks(ctx context.Context, w io.Writer, file *os.File, h semanticBinaryIndexHeader, checkWrites func() error) error {
	dim := h.EmbeddingDim
	rowsPerBlock := min(compactBlockRows, h.NodeCount)
	raw := make([]byte, rowsPerBlock*h.VectorStride)
	block := make([]byte, (8+rowsPerBlock)*dim+4*rowsPerBlock)
	low, scale := make([]float32, dim), make([]float32, dim)
	for first := 0; first < h.NodeCount; first += compactBlockRows {
		if checkWrites != nil && first%(64*compactBlockRows) == 0 {
			if err := checkWrites(); err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rows := min(compactBlockRows, h.NodeCount-first)
		values := raw[:rows*h.VectorStride]
		if _, err := file.ReadAt(values, h.VectorOffset+int64(first)*int64(h.VectorStride)); err != nil {
			return err
		}
		for j := range dim {
			low[j] = math.MaxFloat32
			scale[j] = -math.MaxFloat32
		}
		for i := 0; i < rows; i++ {
			for j := range dim {
				v := compactFloat(values[(i*dim+j)*4:])
				if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
					return fmt.Errorf("non-finite semantic vector at ordinal %d", first+i)
				}
				low[j] = min(low[j], v)
				scale[j] = max(scale[j], v)
			}
		}
		for j := range dim {
			scale[j] = float32((float64(scale[j]) - float64(low[j])) / 255)
			binary.LittleEndian.PutUint32(block[j*4:], math.Float32bits(low[j]))
			binary.LittleEndian.PutUint32(block[(dim+j)*4:], math.Float32bits(scale[j]))
		}
		errors := block[dim*8:][:rows*4]
		codes := block[dim*8+len(errors):][:rows*dim]
		for i := 0; i < rows; i++ {
			var squaredError float64
			for j := range dim {
				k := i*dim + j
				v := compactFloat(values[k*4:])
				codes[k] = 0
				if scale[j] != 0 {
					codes[k] = uint8(min(255., max(0., (float64(v)-float64(low[j]))/float64(scale[j])+.5)))
				}
				delta := float64(v) - float64(low[j]) - float64(codes[k])*float64(scale[j])
				squaredError += delta * delta
			}
			binary.LittleEndian.PutUint32(errors[i*4:], math.Float32bits(math.Nextafter32(float32(math.Sqrt(squaredError)), float32(math.Inf(1)))))
		}
		if _, err := w.Write(block[:dim*8+len(errors)+len(codes)]); err != nil {
			return err
		}
	}
	return nil
}

func compactFloat(raw []byte) float32 { return math.Float32frombits(binary.LittleEndian.Uint32(raw)) }

func (s *CatalogStore) openCompactFile(ctx context.Context, path string, manifest semanticBinaryActiveManifest) *os.File {
	target := path + ".sq8"
	file, err := os.Open(target)
	if err == nil {
		if s.checkCompactFile(ctx, file, manifest) == nil {
			return file
		}
		file.Close()
	}
	s.requestCompactMigration()
	return nil
}

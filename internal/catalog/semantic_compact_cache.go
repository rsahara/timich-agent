package catalog

import (
	"bytes"
	"context"
	"io"
	"os"
	"sync"
	"time"
)

const compactSessionIdle = 2 * time.Minute
const compactCacheMaxBytes = 384 << 20

// One immutable working set shared across search screens and concurrent pages.
// Large indexes and other sources can always stream directly from their file.
type compactSearchCache struct {
	mu      sync.Mutex
	info    os.FileInfo
	data    []byte
	loading os.FileInfo
	ready   chan struct{}
	expires time.Time
	timer   *time.Timer
	closed  bool
}

func (c *compactSearchCache) reader(ctx context.Context, file *os.File, loadOnMiss bool) (io.ReaderAt, error) {
	if c == nil {
		return file, nil
	}
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > compactCacheMaxBytes {
		return file, nil
	}
	for {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return file, nil
		}
		if sameSemanticBinaryFileInfo(c.info, info) {
			data := c.data
			c.expires = time.Now().Add(compactSessionIdle)
			c.mu.Unlock()
			return bytes.NewReader(data), nil
		}
		// Keep the first source hot across pages. Other sources stream from
		// disk until this working set expires.
		if !loadOnMiss || c.info != nil {
			c.mu.Unlock()
			return file, nil
		}
		if c.ready != nil {
			ready := c.ready
			same := sameSemanticBinaryFileInfo(c.loading, info)
			c.mu.Unlock()
			if !same {
				return file, nil
			}
			select {
			case <-ready:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		c.ready = make(chan struct{})
		c.loading = info
		c.mu.Unlock()
		break
	}
	data := make([]byte, int(info.Size()))
	for pos := 0; pos < len(data); {
		if err = ctx.Err(); err != nil {
			break
		}
		next := min(len(data), pos+(1<<20))
		if _, err = file.ReadAt(data[pos:next], int64(pos)); err != nil {
			break
		}
		pos = next
	}
	c.mu.Lock()
	if err == nil && !c.closed {
		c.info, c.data = info, data
		c.expires = time.Now().Add(compactSessionIdle)
		if c.timer == nil {
			c.timer = time.AfterFunc(compactSessionIdle, c.expire)
		}
	}
	close(c.ready)
	c.ready = nil
	c.loading = nil
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(data), nil
}

func (c *compactSearchCache) expire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	if left := time.Until(c.expires); left > 0 {
		c.timer.Reset(left)
		return
	}
	c.data, c.info, c.timer = nil, nil, nil
}

func (c *compactSearchCache) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if c.timer != nil {
		c.timer.Stop()
	}
	c.data, c.info, c.timer = nil, nil, nil
}

// PrepareSemanticSearch reads the selected generation into the same bounded
// cache used by a query. During migration the published FP32 vectors remain searchable.
func (s *Service) PrepareSemanticSearch(ctx context.Context, prepareText func(context.Context, string, string)) {
	if s == nil || !s.catalogStoreEnabled() {
		return
	}
	selection := s.semanticSearchProfileSelection(ctx, AssetSearchOptions{})
	if !selection.published || ctx.Err() != nil {
		return
	}
	profile := selection.profile
	var text sync.WaitGroup
	text.Go(func() { prepareText(ctx, profile.ModelID(), profile.VectorSpaceID()) })
	defer text.Wait()
	for _, key := range s.semanticSearchCorpusSourceKeys(ctx, profile) {
		m, err := readSemanticBinaryActiveManifest(s.catalog.semanticBinaryActiveManifestPath(key, profile))
		if err != nil || ctx.Err() != nil {
			continue
		}
		if validateSemanticBinaryIndexHeaderIdentity(m.Header, key, profile) != nil {
			continue
		}
		f := s.catalog.openCompactFile(ctx, s.catalog.semanticBinaryIndexPath(key, profile, m.Header.AssetGeneration), m)
		if f != nil {
			backing, err := s.catalog.compactCache.reader(ctx, f, true)
			f.Close()
			if err == nil && backing != f {
				return
			}
		}
	}
}

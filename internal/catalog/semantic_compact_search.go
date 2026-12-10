package catalog

import (
	"context"
	"encoding/binary"
	"io"
	"math"
	"slices"
	"sort"
)

type compactIndexReadError struct {
	reader *semanticBinaryIndexReader
	err    error
}

func (e *compactIndexReadError) Error() string {
	return "read compact semantic index: " + e.err.Error()
}
func (e *compactIndexReadError) Unwrap() error { return e.err }

type compactHit struct {
	ordinal           uint32
	score, errorBound float32
}

type compactRanking struct {
	reader *semanticBinaryIndexReader
	query  []float32
	hits   []compactHit
	exact  map[uint32]semanticScoredAsset
}

func (r *semanticBinaryIndexReader) compactScores(ctx context.Context, query []float32, eligible map[uint32]bool) ([]compactHit, error) {
	h := r.header
	dim := h.EmbeddingDim
	if len(query) != dim {
		return nil, errSemanticBinaryIndexUnavailable
	}
	count := h.NodeCount
	if eligible != nil {
		count = len(eligible)
	}
	hits := make([]compactHit, 0, count)
	if eligible != nil && count <= semanticDiversityMinCandidates {
		// The entire eligible set fits in the first reranking window.
		for ord := range eligible {
			hits = append(hits, compactHit{ordinal: ord, errorBound: float32(math.Inf(1))})
		}
		return hits, nil
	}
	var source io.ReaderAt
	if r.compact != nil {
		var err error
		source, err = r.compactCache.reader(ctx, r.compact, eligible == nil || count > semanticSearchVisitBudget)
		if err != nil {
			return nil, &compactIndexReadError{r, err}
		}
	}
	if eligible != nil && count <= semanticSearchVisitBudget && (r.compact == nil || source == r.compact) {
		ordinals := make([]uint32, 0, count)
		for ord := range eligible {
			ordinals = append(ordinals, ord)
		}
		slices.Sort(ordinals)
		// Nearby rows can be scored exactly without reading a whole compact
		// index. For scattered rows a cold sidecar streams only touched blocks.
		if r.compact == nil || compactFP32ReadsAreLocal(ordinals, h.VectorStride) {
			rank := compactRanking{reader: r, query: query, exact: make(map[uint32]semanticScoredAsset, count)}
			if err := rank.readScores(ctx, ordinals, false); err != nil {
				return nil, err
			}
			for _, ord := range ordinals {
				hits = append(hits, compactHit{ordinal: ord, score: rank.exact[ord].Similarity})
			}
			return hits, nil
		}
	}
	if r.compact == nil {
		// The published FP32 file defines the same ordering before a sidecar is
		// ready. Read sequentially without retaining the full vector matrix.
		rowsPerRead := min(compactBlockRows, h.NodeCount)
		block := make([]byte, rowsPerRead*h.VectorStride)
		vector := make([]float32, dim)
		for first := 0; first < h.NodeCount; first += rowsPerRead {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			rows := min(rowsPerRead, h.NodeCount-first)
			if _, err := r.file.ReadAt(block[:rows*h.VectorStride], h.VectorOffset+int64(first)*int64(h.VectorStride)); err != nil {
				return nil, err
			}
			for i := range rows {
				ord := uint32(first + i)
				if eligible != nil && !eligible[ord] {
					continue
				}
				row := block[i*h.VectorStride:]
				for j := range vector {
					vector[j] = compactFloat(row[j*4:])
				}
				hits = append(hits, compactHit{ordinal: ord, score: semanticDot(query, vector)})
			}
		}
		return hits, nil
	}
	weights := make([]float32, dim)
	block := make([]byte, 8*dim+min(compactBlockRows, h.NodeCount)*(dim+4))
	var queryNorm float64
	for _, v := range query {
		queryNorm += float64(v) * float64(v)
	}
	queryNorm = math.Sqrt(queryNorm)
	offset := int64(compactPrefix)
	for first := 0; first < h.NodeCount; first += compactBlockRows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rows := min(compactBlockRows, h.NodeCount-first)
		raw := block[:(8+rows)*dim+4*rows]
		pos := offset
		offset += int64(len(raw))
		if eligible != nil {
			present := false
			for i := range rows {
				if eligible[uint32(first+i)] {
					present = true
					break
				}
			}
			if !present {
				continue
			}
		}
		if _, err := source.ReadAt(raw, pos); err != nil {
			return nil, &compactIndexReadError{r, err}
		}
		var bias, quantError, magnitude float64
		for j, q := range query {
			low, step := compactFloat(raw[j*4:]), compactFloat(raw[(dim+j)*4:])
			weights[j] = q * step
			bias += float64(q) * float64(low)
			quantError += math.Abs(float64(q) * float64(step))
			magnitude += math.Abs(float64(q)) * (math.Abs(float64(low)) + 255*float64(step))
		}
		// Half a quantization step per coordinate plus FP32 rounding of both
		// dot products. Later pages use the same bound as the first page.
		roundoff := (float64(dim)+4)*4*0x1p-23*magnitude + 0x1p-120
		residuals := raw[8*dim:][:4*rows]
		codes := raw[8*dim+4*rows:]
		for row := 0; row < rows; row++ {
			ord := uint32(first + row)
			if eligible != nil && !eligible[ord] {
				continue
			}
			v := codes[row*dim : (row+1)*dim]
			var a, b, c, d float32
			j := 0
			for ; j+3 < dim; j += 4 {
				a += float32(v[j]) * weights[j]
				b += float32(v[j+1]) * weights[j+1]
				c += float32(v[j+2]) * weights[j+2]
				d += float32(v[j+3]) * weights[j+3]
			}
			for ; j < dim; j++ {
				a += float32(v[j]) * weights[j]
			}
			bound := float32(min(0.501*quantError, float64(compactFloat(residuals[row*4:]))*queryNorm) + roundoff)
			hits = append(hits, compactHit{ordinal: ord, score: float32(bias + float64((a+b)+(c+d))), errorBound: bound})
		}
	}
	return hits, nil
}

const compactMaxReadGap = 64 << 10

// On the reference HDD, up to sixteen disjoint ranges totaling 32 MiB
// cost less to read than a full 265 MiB sidecar. Account for the gaps the
// FP32 reader coalesces, without counting adjacent buffer reads as seeks.
func compactFP32ReadsAreLocal(ordered []uint32, stride int) bool {
	const maxRanges = 16
	const maxBytes = 32 << 20
	ranges := 1
	size := int64(stride)
	for i := 1; i < len(ordered); i++ {
		gap := int64(ordered[i]-ordered[i-1]) * int64(stride)
		if gap > compactMaxReadGap {
			ranges++
			gap = int64(stride)
		}
		size += gap
		if ranges > maxRanges || size > maxBytes {
			return false
		}
	}
	return true
}

// Read the metadata section sequentially before scattered ID probes. Its
// lifetime is one request; larger sections retain the original per-ID reader.
func (r *semanticBinaryIndexReader) loadCompactMetadata(ctx context.Context) error {
	info, err := r.file.Stat()
	if err != nil {
		return err
	}
	size := info.Size() - r.header.StringOffset
	if size > 64<<20 || r.compactMetadata != nil {
		return nil
	}
	data := make([]byte, size)
	for pos := 0; pos < len(data); {
		if err := ctx.Err(); err != nil {
			return err
		}
		end := min(len(data), pos+(1<<20))
		if _, err := r.file.ReadAt(data[pos:end], r.header.StringOffset+int64(pos)); err != nil {
			return err
		}
		pos = end
	}
	r.compactMetadata = data
	return nil
}

// Broad gallery filters and published source membership meet in memory. The
// string section is written in ordinal order, so thousands of matching IDs can
// be resolved with a sequential pass and a single bounded read buffer.
func (r *semanticBinaryIndexReader) compactOrdinalsForIDs(ctx context.Context, ids map[string]struct{}) (map[uint32]bool, error) {
	ordinals := make(map[uint32]bool, min(len(ids), len(r.nodes)))
	err := r.visitCompactIDs(ctx, func(ord uint32, raw []byte) {
		if _, ok := ids[string(raw)]; ok {
			ordinals[ord] = true
		}
	})
	return ordinals, err
}

func (r *semanticBinaryIndexReader) visitCompactIDs(ctx context.Context, visit func(uint32, []byte)) error {
	buf := make([]byte, 1<<20)
	var start, end int64
	info, err := r.file.Stat()
	if err != nil {
		return err
	}
	for i, node := range r.nodes {
		if i%compactBlockRows == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		pos := node.StringOffset
		if node.StringLength < 16 || pos < 0 || pos > info.Size()-int64(node.StringLength) {
			return errSemanticBinaryIndexUnavailable
		}
		if pos < start || pos+int64(node.StringLength) > end {
			start = pos
			end = min(info.Size(), pos+int64(len(buf)))
			if _, err := r.file.ReadAt(buf[:end-start], pos); err != nil {
				return err
			}
		}
		raw := buf[pos-start : end-start]
		if len(raw) < 16 {
			return errSemanticBinaryIndexUnavailable
		}
		length := binary.LittleEndian.Uint32(raw)
		if length == 0 || length > node.StringLength-16 {
			return errSemanticBinaryIndexUnavailable
		}
		if int64(length)+16 > int64(len(raw)) {
			id, err := r.assetIDForOrdinal(ctx, uint32(i))
			if err != nil {
				return err
			}
			visit(uint32(i), []byte(id))
		} else {
			visit(uint32(i), raw[16:16+int(length)])
		}
	}
	return nil
}

func sortCompactHits(hits []compactHit) {
	slices.SortFunc(hits, func(a, b compactHit) int {
		if a.score > b.score {
			return -1
		}
		if a.score < b.score {
			return 1
		}
		if a.ordinal < b.ordinal {
			return -1
		}
		if a.ordinal > b.ordinal {
			return 1
		}
		return 0
	})
}

func (r *compactRanking) prefix(ctx context.Context, n int) ([]semanticScoredAsset, error) {
	ordinals, err := r.prefixOrdinals(ctx, n)
	if err != nil {
		return nil, err
	}
	missing := make([]uint32, 0)
	for _, ord := range ordinals {
		if r.exact[ord].Asset.Vector == nil {
			missing = append(missing, ord)
		}
	}
	if err := r.readScores(ctx, missing, true); err != nil {
		return nil, err
	}
	result := make([]semanticScoredAsset, 0, len(ordinals))
	for _, ord := range ordinals {
		result = append(result, r.exact[ord])
	}
	return result, nil
}

// Rank a stable, page-independent shortlist. An unread FP32 score cannot enter
// the returned prefix once its upper bound is below the kth known score.
func (r *compactRanking) prefixOrdinals(ctx context.Context, n int) ([]uint32, error) {
	n = min(n, len(r.hits), semanticSearchVisitBudget)
	if n == 0 {
		return nil, nil
	}
	if r.exact == nil {
		r.exact = make(map[uint32]semanticScoredAsset)
	}
	initial := make([]uint32, 0, n)
	for _, hit := range r.hits[:n] {
		if _, ok := r.exact[hit.ordinal]; !ok {
			initial = append(initial, hit.ordinal)
		}
	}
	if err := r.readScores(ctx, initial, true); err != nil {
		return nil, err
	}
	cutoff := r.exact[r.hits[0].ordinal].Similarity
	for _, hit := range r.hits[1:n] {
		cutoff = min(cutoff, r.exact[hit.ordinal].Similarity)
	}
	contenders := make([]uint32, 0, n)
	for _, hit := range r.hits[n:] {
		if hit.score+hit.errorBound >= cutoff {
			if _, ok := r.exact[hit.ordinal]; !ok {
				contenders = append(contenders, hit.ordinal)
			}
		}
	}
	if err := r.readScores(ctx, contenders, false); err != nil {
		return nil, err
	}
	// Metadata lives in a different section of the HDD file. Read each
	// section in ordinal order rather than seeking between them for each hit.
	ordinals := make([]uint32, 0, len(r.exact))
	for ord, hit := range r.exact {
		if hit.Similarity >= cutoff {
			ordinals = append(ordinals, ord)
		}
	}
	slices.Sort(ordinals)
	for _, ord := range ordinals {
		hit := r.exact[ord]
		if hit.Asset.ID == "" {
			asset, err := r.reader.metadataForOrdinal(ctx, ord)
			if err != nil {
				return nil, err
			}
			asset.Vector = hit.Asset.Vector
			hit.Asset = asset
			r.exact[ord] = hit
		}
	}
	sort.Slice(ordinals, func(i, j int) bool { return semanticScoredAssetBefore(r.exact[ordinals[i]], r.exact[ordinals[j]]) })
	return ordinals[:n], nil
}

// Keep vectors only for the bounded prefix used for diversity. A broad tie
// can require many precise scores without retaining the full FP32 matrix.
func (r *compactRanking) readScores(ctx context.Context, ordinals []uint32, keepVectors bool) error {
	if len(ordinals) == 0 {
		return nil
	}
	vector := make([]float32, r.reader.header.EmbeddingDim)
	slices.Sort(ordinals)
	stride := int64(r.reader.header.VectorStride)
	var raw []byte
	for len(ordinals) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		first := ordinals[0]
		end := 1
		for end < len(ordinals) && int64(ordinals[end]-ordinals[end-1])*stride <= compactMaxReadGap && int64(ordinals[end]-first+1)*stride <= 512<<10 {
			end++
		}
		size := int64(ordinals[end-1]-first+1) * stride
		if int64(cap(raw)) < size {
			raw = make([]byte, size)
		}
		if _, err := r.reader.file.ReadAt(raw[:size], r.reader.header.VectorOffset+int64(first)*stride); err != nil {
			return err
		}
		for _, ord := range ordinals[:end] {
			row := raw[int64(ord-first)*stride:]
			for j := range vector {
				vector[j] = compactFloat(row[j*4:])
			}
			hit := r.exact[ord]
			hit.Similarity = semanticDot(r.query, vector)
			if keepVectors {
				hit.Asset.Vector = slices.Clone(vector)
			}
			r.exact[ord] = hit
		}
		ordinals = ordinals[end:]
	}
	return nil
}

// Merge each source's exact prefix before applying the existing global
// diversity policy. Extra prefixes are requested only for hidden/duplicate rows.
func compactMergedPrefix(ctx context.Context, rankings []compactRanking, n int) ([]semanticScoredAsset, error) {
	var results []semanticScoredAsset
	for i := range rankings {
		chunk, err := rankings[i].prefix(ctx, n)
		if err != nil {
			return nil, err
		}
		results = append(results, chunk...)
	}
	sortSemanticScoredAssets(results)
	return results[:min(n, len(results))], nil
}

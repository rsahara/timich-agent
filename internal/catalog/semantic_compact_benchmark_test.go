package catalog

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// An optional published TIDX is opened read-only. All derived files stay in
// the benchmark's temporary directory. Only aggregate timings are reported.
func BenchmarkCompactSearch(b *testing.B) {
	ctx := context.Background()
	dir := b.TempDir()
	reader := &semanticBinaryIndexReader{}
	path := os.Getenv("TIMICH_COMPACT_BENCH_INDEX")
	var err error
	if path != "" {
		reader.file, err = os.Open(path)
		if err != nil {
			b.Fatal(err)
		}
		if err = reader.readHeaderAndNodes(ctx); err != nil {
			b.Fatal(err)
		}
	} else {
		reader = syntheticCompactBenchmarkIndex(b, dir)
	}
	reader.compact, err = os.Create(filepath.Join(dir, "compact.sq8"))
	if err != nil {
		b.Fatal(err)
	}
	defer reader.Close()
	if _, err = reader.compact.Write(make([]byte, compactPrefix)); err != nil {
		b.Fatal(err)
	}
	start := time.Now()
	if err = writeCompactBlocks(ctx, reader.compact, reader.file, reader.header, nil); err != nil {
		b.Fatal(err)
	}
	if _, err = reader.compact.Write(make([]byte, 32)); err != nil {
		b.Fatal(err)
	}
	if err = reader.compact.Sync(); err != nil {
		b.Fatal(err)
	}
	buildTime := time.Since(start)
	dim := reader.header.EmbeddingDim
	q := make([]float32, dim)
	for j := range dim {
		q[j] = float32(math.Cos(float64(j) * 1.42))
	}
	q = normalizeSemanticVector(q)
	reader.compactCache = &compactSearchCache{}
	defer reader.compactCache.close()
	var searchNanos, exactCount int64
	var durations []time.Duration
	for b.Loop() {
		i := len(durations)
		queryStart := time.Now()
		hits, err := reader.compactScores(ctx, q, nil)
		if err != nil {
			b.Fatal(err)
		}
		sortCompactHits(hits)
		rank := compactRanking{reader: reader, query: q, hits: hits[:min(len(hits), semanticSearchVisitBudget)]}
		top, err := rank.prefix(ctx, semanticDiversityMinCandidates)
		if err != nil {
			b.Fatal(err)
		}
		diversifySemanticCandidateSnapshot(top)
		exactCount += int64(len(rank.exact))
		elapsed := time.Since(queryStart)
		durations = append(durations, elapsed)
		if i == 0 {
			b.ReportMetric(float64(elapsed.Microseconds())/1000, "first-ms")
		}
		searchNanos += int64(elapsed)
	}
	slices.Sort(durations)
	b.ReportMetric(float64(durations[(95*len(durations)+99)/100-1].Microseconds())/1000, "p95-ms")
	b.ReportMetric(float64(searchNanos)/1e6/float64(b.N), "mean-ms")
	b.ReportMetric(float64(exactCount)/float64(b.N), "fp32-rows/op")
	b.ReportMetric(float64(buildTime.Milliseconds()), "derive-ms")
	b.ReportMetric(float64(reader.header.NodeCount), "rows")
}

func syntheticCompactBenchmarkIndex(b *testing.B, dir string) *semanticBinaryIndexReader {
	const rows, dim = 348990, 768
	f, err := os.Create(filepath.Join(dir, "vectors"))
	if err != nil {
		b.Fatal(err)
	}
	r := &semanticBinaryIndexReader{file: f, header: semanticBinaryIndexHeader{SourceKey: "synthetic", Precision: semanticSearchIndexPrecision, NodeCount: rows, EmbeddingDim: dim, VectorStride: dim * 4}, nodes: make([]semanticBinaryNodeRecord, rows)}
	writer := bufio.NewWriterSize(f, 1<<20)
	raw := make([]byte, dim*4)
	var seed uint32 = 7263
	for i := range rows {
		r.nodes[i].VectorOffset = int64(i * dim * 4)
		for j := range dim {
			seed ^= seed << 13
			seed ^= seed >> 17
			seed ^= seed << 5
			binary.LittleEndian.PutUint32(raw[j*4:], math.Float32bits(float32(int32(seed))*0x1p-35))
		}
		if _, err = writer.Write(raw); err != nil {
			b.Fatal(err)
		}
	}
	offset := int64(rows * dim * 4)
	for i := range rows {
		raw := encodeSemanticBinaryMetadata(semanticAsset{ID: fmt.Sprintf("%06d", i), MediaType: "image"})
		r.nodes[i].StringOffset = offset
		r.nodes[i].StringLength = uint32(len(raw))
		offset += int64(len(raw))
		if _, err = writer.Write(raw); err != nil {
			b.Fatal(err)
		}
	}
	if err = writer.Flush(); err != nil {
		b.Fatal(err)
	}
	return r
}

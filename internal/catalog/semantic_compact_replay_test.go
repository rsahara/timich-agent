package catalog

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The live database and generation file are opened read-only. The manifest,
// converted index and all temporary writes live under the benchmark directory.
func BenchmarkCompactCatalogSearch(b *testing.B) {
	index := os.Getenv("TIMICH_COMPACT_BENCH_INDEX")
	path := os.Getenv("TIMICH_COMPACT_BENCH_DB")
	if index == "" || path == "" {
		b.Skip("requires a local published index and read-only catalog")
	}
	port, err := strconv.ParseUint(os.Getenv("TIMICH_COMPACT_BENCH_MODEL_PORT"), 10, 16)
	if err != nil || port == 0 {
		b.Fatal("invalid local model port")
	}
	ctx := b.Context()
	db, err := openCatalogReadOnlyDB(ctx, path, catalogReadConns)
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	store := &CatalogStore{root: b.TempDir(), path: path, db: db, readDB: db}
	defer store.compactCache.close()
	h, err := readSemanticBinaryIndexHeader(index)
	if err != nil {
		b.Fatal(err)
	}
	profile := &compactBenchmarkProfile{semanticIndexFileProfile: semanticIndexFileProfile{h.ModelID, h.VectorSpaceID, h.EmbeddingDim}, url: fmt.Sprintf("http://127.0.0.1:%d/embed-text", port)}
	tmp := store.semanticBinaryIndexPath(h.SourceKey, profile, h.AssetGeneration)
	mPath := store.semanticBinaryActiveManifestPath(h.SourceKey, profile)
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(index), filepath.Base(mPath)))
	if err != nil {
		b.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(tmp), 0700); err != nil {
		b.Fatal(err)
	}
	if err := os.Symlink(index, tmp); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(mPath, raw, 0600); err != nil {
		b.Fatal(err)
	}
	manifest, err := readSemanticBinaryActiveManifest(mPath)
	if err != nil || manifest.Header != h {
		b.Fatal("invalid published manifest")
	}
	start := time.Now()
	if err := store.ensureCompactIndex(ctx, tmp, manifest); err != nil {
		b.Fatal(err)
	}
	build := time.Since(start)
	store.standaloneGalleryReadiness.Store(compactBenchmarkReadiness(b, db))
	reader, err := store.openSemanticBinaryIndexFileForGeneration(ctx, h.SourceKey, profile, h.AssetGeneration)
	if err != nil {
		b.Fatal(err)
	}
	if len(reader.nodes) == 0 {
		b.Fatal("empty index")
	}
	middle := time.Unix(0, reader.nodes[len(reader.nodes)/2].CapturedAtUnixNano).UTC()
	reader.Close()
	from, to := middle.Add(-12*time.Hour), middle.Add(12*time.Hour)
	date := &AssetSearchCapturedTime{From: &from, To: &to}
	type scenario struct {
		name, mode string
		filters    AssetSearchFilters
	}
	scenarios := []scenario{
		{"semantic", QueryModeSemantic, AssetSearchFilters{}},
		{"auto", QueryModeAuto, AssetSearchFilters{}},
		{"photo", QueryModeAuto, AssetSearchFilters{MediaTypes: []string{"image"}}},
		{"video", QueryModeAuto, AssetSearchFilters{MediaTypes: []string{"video"}}},
		{"date", QueryModeAuto, AssetSearchFilters{CapturedAt: date}},
		{"photo-date", QueryModeAuto, AssetSearchFilters{MediaTypes: []string{"image"}, CapturedAt: date}},
		{"video-date", QueryModeAuto, AssetSearchFilters{MediaTypes: []string{"video"}, CapturedAt: date}},
	}
	words := []string{"海辺を走る犬", "雪の山", "誕生日のケーキ", "夜の街", "窓辺の猫", "花火", "赤い自転車", "青空と飛行機", "雨の日", "公園のベンチ", "紅葉の森", "白い砂浜", "夕焼けの雲", "橋の下", "走っている馬", "水辺の鳥", "列車の窓", "街の明かり", "虹のある空", "広い草原"}
	service := &Service{catalog: store}
	var traces bytes.Buffer
	out := log.Writer()
	log.SetOutput(&traces)
	defer log.SetOutput(out)
	var durations []time.Duration
	maxima := make([]time.Duration, len(scenarios))
	for b.Loop() {
		i := len(durations)
		c := scenarios[i%len(scenarios)]
		req := AssetSearchRequest{Collection: AssetCollectionRequest{Kind: CollectionKindSearch, Query: &AssetSearchQuery{Mode: c.mode, Text: words[i%len(words)]}, Filters: c.filters}, Page: AssetSearchPageRequest{Size: 60}, SkipExactTotal: true}
		requestCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
		begin := time.Now()
		normalized, err := normalizeAssetSearchRequest(req)
		if err != nil {
			cancel()
			b.Fatal(err)
		}
		traces.Reset()
		page, err := service.searchCatalogSemanticAssets(requestCtx, normalized, profile, AssetSearchOptions{})
		elapsed := time.Since(begin)
		cancel()
		if err != nil {
			b.Fatalf("scenario=%s elapsed_ms=%d: %v", c.name, elapsed.Milliseconds(), err)
		}
		if !strings.Contains(traces.String(), "compact SQ8 status completed") || page.TotalAccuracy != TotalAccuracyEstimated {
			b.Fatalf("scenario=%s did not use the migrated index", c.name)
		}
		b.Logf("scenario=%s total_ms=%d embed_ms=%d items=%d", c.name, elapsed.Milliseconds(), profile.elapsed.Milliseconds(), len(page.Items))
		durations = append(durations, elapsed)
		maxima[i%len(scenarios)] = max(maxima[i%len(scenarios)], elapsed)
	}
	b.ReportMetric(float64(durations[0].Microseconds())/1000, "first-ms")
	slices.Sort(durations)
	b.ReportMetric(float64(durations[(95*len(durations)+99)/100-1].Microseconds())/1000, "p95-ms")
	for i, c := range scenarios {
		if maxima[i] > 0 {
			b.ReportMetric(float64(maxima[i].Microseconds())/1000, c.name+"-max-ms")
		}
	}
	b.ReportMetric(float64(build.Milliseconds()), "migrate-ms")
	b.ReportMetric(float64(compactSize(h))/(1<<20), "MiB")
	b.ReportMetric(float64(h.NodeCount), "rows")
}

func compactBenchmarkReadiness(b *testing.B, db *sql.DB) *catalogGalleryReadiness {
	b.Helper()
	r := &catalogGalleryReadiness{}
	var scope string
	err := db.QueryRow("SELECT scope_key FROM catalog_gallery_projection_state WHERE singleton_id=1").Scan(&scope)
	if errors.Is(err, sql.ErrNoRows) {
		if err = db.QueryRow("SELECT scope_key FROM catalog_gallery_timeline_state WHERE singleton_id=1").Scan(&scope); err != nil || !strings.HasPrefix(scope, "immich:") {
			b.Fatal("missing current gallery scope")
		}
		r.immichOnly = true
		r.immichSourceKeys = strings.Split(strings.TrimPrefix(scope, "immich:"), ",")
		return r
	}
	if err != nil {
		b.Fatal(err)
	}
	rows, err := db.Query("SELECT role,source_key FROM catalog_gallery_projection_sources")
	if err != nil {
		b.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var role, key string
		if err := rows.Scan(&role, &key); err != nil {
			b.Fatal(err)
		}
		switch role {
		case "local":
			r.localSourceKeys = append(r.localSourceKeys, key)
		case "immich":
			r.immichSourceKeys = append(r.immichSourceKeys, key)
		case "local_fallback":
			r.localImmichFallbackSourceKeys = append(r.localImmichFallbackSourceKeys, key)
		}
	}
	if err := rows.Err(); err != nil {
		b.Fatal(err)
	}
	if current, ok := catalogGalleryProjectionScopeKey(*r); !ok || current != scope {
		b.Fatal("gallery scope changed during setup")
	}
	return r
}

type compactBenchmarkProfile struct {
	semanticIndexFileProfile
	url     string
	elapsed time.Duration
}

func (p *compactBenchmarkProfile) EmbedText(ctx context.Context, term string) ([]float32, error) {
	begin := time.Now()
	defer func() { p.elapsed = time.Since(begin) }()
	payload, err := json.Marshal(map[string]string{"text": term})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("loopback encoder status %d", res.StatusCode)
	}
	var reply struct {
		ModelID, VectorSpaceID string
		Vector                 []float32
	}
	if err := json.NewDecoder(res.Body).Decode(&reply); err != nil {
		return nil, err
	}
	if reply.ModelID != p.ModelID() || reply.VectorSpaceID != p.VectorSpaceID() || len(reply.Vector) != p.EmbeddingDim() {
		return nil, errors.New("model and index differ")
	}
	return normalizeSemanticVector(reply.Vector), nil
}

func BenchmarkCatalogFilterFirstPage(b *testing.B) {
	path := os.Getenv("TIMICH_COMPACT_BENCH_DB")
	if path == "" {
		b.Skip("requires a local read-only catalog")
	}
	db, err := openCatalogReadOnlyDB(b.Context(), path, catalogReadConns)
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	store := &CatalogStore{path: path, db: db, readDB: db}
	ready := compactBenchmarkReadiness(b, db)
	store.standaloneGalleryReadiness.Store(ready)
	query := "SELECT captured_at FROM catalog_gallery_projection ORDER BY captured_at DESC,canonical_asset_id LIMIT 1"
	if ready.immichOnly {
		query = "SELECT captured_at FROM catalog_gallery_timeline WHERE generation=(SELECT generation FROM catalog_gallery_timeline_state WHERE singleton_id=1) ORDER BY global_position LIMIT 1"
	}
	var stamp string
	if err := db.QueryRow(query).Scan(&stamp); err != nil {
		b.Fatal(err)
	}
	last, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		b.Fatal(err)
	}
	from := last.Add(-24 * time.Hour)
	dates := &AssetSearchCapturedTime{From: &from}
	for _, c := range []struct {
		name    string
		filters AssetSearchFilters
	}{
		{"photo", AssetSearchFilters{MediaTypes: []string{"image"}}}, {"video", AssetSearchFilters{MediaTypes: []string{"video"}}}, {"date", AssetSearchFilters{CapturedAt: dates}}, {"photo-date", AssetSearchFilters{MediaTypes: []string{"image"}, CapturedAt: dates}}, {"video-date", AssetSearchFilters{MediaTypes: []string{"video"}, CapturedAt: dates}},
	} {
		b.Run(c.name, func(b *testing.B) {
			norm, err := normalizeAssetSearchRequest(AssetSearchRequest{Collection: AssetCollectionRequest{Kind: CollectionKindTimeline, Filters: c.filters}, Page: AssetSearchPageRequest{Size: 60}, SkipExactTotal: true})
			if err != nil {
				b.Fatal(err)
			}
			for b.Loop() {
				begin := time.Now()
				page, err := store.SearchCatalogAssets(b.Context(), norm)
				if err != nil {
					b.Fatal(err)
				}
				b.ReportMetric(float64(time.Since(begin).Microseconds())/1000, "first-page-ms")
				b.ReportMetric(float64(len(page.Items)), "items")
			}
		})
	}
}

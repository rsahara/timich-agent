package catalog

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

func migrateCompactForTest(t *testing.T, store *CatalogStore, path string, m semanticBinaryActiveManifest) {
	t.Helper()
	service := &Service{catalog: store}
	store.requestCompactMigration()
	if !service.MigrateCompactIndexes(context.Background(), nil) {
		t.Fatal("compact index migration did not complete")
	}
	f := store.openCompactFile(context.Background(), path, m)
	if f == nil {
		t.Fatal("compact index did not become available")
	}
	f.Close()
}

func TestCompactMigratesFP32AndRepairsDamage(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	store, err := LoadOrCreateCatalogStore(root)
	if err != nil {
		t.Fatal(err)
	}
	profile := testImageSemanticProfile{}
	const source = "1111111111111111"
	now := time.Now().UTC()
	seedAndWriteSemanticBinaryIndexForTest(t, store, ctx, source, profile, []semanticAsset{
		{ID: "a", SourceKey: source, MediaType: "image", CapturedAt: now, Vector: []float32{1, 0, 0, 0}},
		{ID: "b", SourceKey: source, MediaType: "video", CapturedAt: now, Vector: []float32{0, 1, 0, 0}},
	}, now, 3)
	path := store.semanticBinaryIndexPath(source, profile, 3)
	manifestPath := store.semanticBinaryActiveManifestPath(source, profile)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	published, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = LoadOrCreateCatalogStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	m, err := readSemanticBinaryActiveManifest(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	// The previous index is searchable before any migration work runs.
	reader, err := store.openSemanticBinaryIndexFileForGeneration(ctx, source, profile, 3)
	if err != nil {
		t.Fatal(err)
	}
	graph, err := reader.newSearchSession(ctx, []float32{1, 0, 0, 0})
	if err != nil {
		t.Fatal(err)
	}
	before, _, err := graph.advance(ctx, 2)
	reader.Close()
	if err != nil || len(before) != 2 {
		t.Fatalf("legacy search: %d, %v", len(before), err)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if err := store.ensureCompactIndex(stopped, path, m); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled migration: %v", err)
	}
	if _, err := os.Stat(path + ".sq8"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial sidecar: %v", err)
	}
	abandoned := path + ".sq8.interrupted.tmp"
	if err := os.WriteFile(abandoned, []byte("partial previous run"), 0600); err != nil {
		t.Fatal(err)
	}
	migrateCompactForTest(t, store, path, m)
	// Publication becomes readable immediately before the worker prunes staging.
	store.compactPublishMu.Lock()
	_, statErr := os.Stat(abandoned)
	store.compactPublishMu.Unlock()
	if !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("abandoned staging file survived migration: %v", statErr)
	}
	golden, err := os.ReadFile(path + ".sq8")
	if err != nil {
		t.Fatal(err)
	}
	// A fresh process without a writer can still validate and serve this file.
	silent, err := LoadOrCreateCatalogStore(root)
	if err != nil {
		t.Fatal(err)
	}
	f := silent.openCompactFile(ctx, path, m)
	if f == nil || silent.compactMigration.pending.Load() {
		t.Fatal("valid sidecar required migration after restart")
	}
	f.Close()
	if err := silent.Close(); err != nil {
		t.Fatal(err)
	}
	damaged := slices.Clone(golden)
	damaged[compactPrefix] ^= 0xff
	if err = os.WriteFile(path+".sq8", damaged, 0600); err != nil {
		t.Fatal(err)
	}
	// Simulate a new process so repair cannot rely on the writer's cache.
	store.forgetSemanticBinaryIntegrity(path + ".sq8")
	if f := store.openCompactFile(ctx, path, m); f != nil {
		f.Close()
		t.Fatal("accepted damaged sidecar")
	}
	migrateCompactForTest(t, store, path, m)
	repaired, err := os.ReadFile(path + ".sq8")
	if err != nil || !bytes.Equal(repaired, golden) {
		t.Fatalf("failed sidecar repair: %v", err)
	}
	for name, want := range map[string][]byte{path: original, manifestPath: published} {
		got, err := os.ReadFile(name)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("migration changed %s: %v", name, err)
		}
	}
}

func TestCompactMigrationWaitsForEachPublishedIndex(t *testing.T) {
	store, err := LoadOrCreateCatalogStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	profile := testImageSemanticProfile{}
	now := time.Now().UTC()
	for _, source := range []string{"1111111111111111", "2222222222222222"} {
		seedAndWriteSemanticBinaryIndexForTest(t, store, t.Context(), source, profile, []semanticAsset{
			{ID: "a", SourceKey: source, MediaType: "image", CapturedAt: now, Vector: []float32{1, 0, 0, 0}},
		}, now, 1)
	}
	service := &Service{catalog: store}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	admissions := 0
	completed := service.MigrateCompactIndexes(ctx, func(ctx context.Context) error {
		admissions++
		if admissions == 2 {
			cancel()
		}
		return ctx.Err()
	})
	if completed || admissions != 2 || !service.PendingCompactIndexMigration() {
		t.Fatalf("interrupted between generations: completed=%t admissions=%d pending=%t", completed, admissions, service.PendingCompactIndexMigration())
	}
	files, err := filepath.Glob(filepath.Join(store.root, semanticBinaryIndexDirName, "*.tidx.sq8"))
	if err != nil || len(files) != 1 {
		t.Fatalf("published %d compact indexes before cancellation, want one: %v", len(files), err)
	}
	if !service.MigrateCompactIndexes(t.Context(), nil) {
		t.Fatal("retry did not finish the remaining index")
	}
	files, err = filepath.Glob(filepath.Join(store.root, semanticBinaryIndexDirName, "*.tidx.sq8"))
	if err != nil || len(files) != 2 || service.PendingCompactIndexMigration() {
		t.Fatalf("after retry: published=%d pending=%t err=%v", len(files), service.PendingCompactIndexMigration(), err)
	}
}

func TestAutoMetadataPrioritySurvivesIndexPublication(t *testing.T) {
	const source = "1111111111111111"
	ctx := t.Context()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	profile := testImageSemanticProfile{}
	service := newCatalogSemanticSearchBinaryFixture(t, source, []semanticAsset{
		{SourceKey: source, ID: "filename-match", MediaType: "image", Filename: "beach.jpg", CapturedAt: now, Vector: []float32{1, 0, 0, 0}},
		{SourceKey: source, ID: "visual-match", MediaType: "image", Filename: "mountain.jpg", CapturedAt: now, Vector: []float32{0, 1, 0, 0}},
	}, now)
	store := service.catalog
	reader, _, err := store.openSemanticBinaryIndexFile(ctx, source, profile)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	request, err := normalizeAssetSearchRequest(AssetSearchRequest{
		Collection: AssetCollectionRequest{Kind: CollectionKindSearch, Query: &AssetSearchQuery{Mode: QueryModeAuto, Text: "beach"}},
		Page:       AssetSearchPageRequest{Size: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, published := range []bool{false, true} {
		if published {
			writeSemanticBinaryIndexWithBuilderForTest(t, store, ctx, source, profile, now.Add(time.Minute), reader.header.AssetGeneration+1)
		}
		page, _, err := service.resolveCatalogSemanticTraversalPage(ctx, request,
			[]catalogSemanticSourceTraversal{{reader: reader, query: []float32{0, 1, 0, 0}, sourceKey: source}}, nil, catalogSemanticMetadataPromotionBudget, false)
		if err != nil || len(page.Items) != 1 || page.Items[0].ID != "filename-match" {
			t.Fatalf("auto metadata priority after publication=%t: items=%v err=%v", published, page.Items, err)
		}
		// An incomplete first metadata pass also promotes matches from the ranked hits.
		resolver, err := store.newCatalogSemanticResultResolver(ctx)
		if err != nil {
			t.Fatal(err)
		}
		promoted, err := resolver.withCompactMembership(ctx, reader, func(tx *sql.Tx, current bool) (map[uint32]bool, error) {
			if current == published {
				t.Fatalf("opened index membership current=%t after publication=%t", current, published)
			}
			return compactPromoted(ctx, tx, current, request, reader, []compactHit{{ordinal: 0}, {ordinal: 1}})
		})
		resolver.Close()
		if err != nil || len(promoted) != 1 {
			t.Fatalf("promoted ordinals after publication=%t: %v, err=%v", published, promoted, err)
		}
		for ordinal := range promoted {
			if id, err := reader.assetIDForOrdinal(ctx, ordinal); err != nil || id != "filename-match" {
				t.Fatalf("promoted asset after publication=%t: %q, err=%v", published, id, err)
			}
		}
	}
}

func TestSparseSemanticFilterSurvivesPublishedGenerationChange(t *testing.T) {
	const source = "1111111111111111"
	ctx := t.Context()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	profile := testImageSemanticProfile{}
	assets := []semanticAsset{
		{SourceKey: source, ID: "first", MediaType: "image", Filename: "first.jpg", CapturedAt: now, Vector: []float32{0, 1, 0, 0}},
		{SourceKey: source, ID: "second", MediaType: "image", Filename: "second.jpg", CapturedAt: now, Vector: []float32{0, 0, 1, 0}},
		{SourceKey: source, ID: "earlier", MediaType: "image", Filename: "earlier.jpg", CapturedAt: now.Add(-time.Hour), Vector: []float32{0, 1, 0, 0}},
	}
	service := newCatalogSemanticSearchBinaryFixture(t, source, assets, now)
	store := service.catalog
	manifest, err := readSemanticBinaryActiveManifest(store.semanticBinaryActiveManifestPath(source, profile))
	if err != nil {
		t.Fatal(err)
	}
	migrateCompactForTest(t, store, store.semanticBinaryIndexPath(source, profile, manifest.Header.AssetGeneration), manifest)
	reader, _, err := store.openSemanticBinaryIndexFile(ctx, source, profile)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	writeSemanticBinaryIndexWithBuilderForTest(t, store, ctx, source, profile, now.Add(time.Minute), manifest.Header.AssetGeneration+1)
	request, err := normalizeAssetSearchRequest(AssetSearchRequest{
		Collection: AssetCollectionRequest{
			Kind: CollectionKindSearch, Query: &AssetSearchQuery{Mode: QueryModeSemantic, Text: "beach"},
			Filters: AssetSearchFilters{CapturedAt: &AssetSearchCapturedTime{From: &now}},
		},
		Page: AssetSearchPageRequest{Size: 10},
	})
	if err != nil {
		t.Fatal(err)
	}
	page, _, err := service.resolveCatalogSemanticTraversalPage(ctx, request,
		[]catalogSemanticSourceTraversal{{reader: reader, query: []float32{0, 1, 0, 0}, sourceKey: source}}, nil, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.Items[0].ID != "first" || page.Items[1].ID != "second" {
		t.Fatalf("date-filtered results after index publication = %v, want first and second", page.Items)
	}
}

func TestCompactRankingFiltersAndPageWindows(t *testing.T) {
	const source = "1111111111111111"
	now := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	profile := testImageSemanticProfile{}
	ctx := context.Background()
	assets := make([]semanticAsset, compactFilterProbe+17)
	for i := range assets {
		id := fmt.Sprintf("asset-%04d", i)
		v := normalizeSemanticVector([]float32{float32(math.Sin(float64(i) * 0.31)), float32(math.Cos(float64(i) * 0.71)), 0.25, -0.5})
		assets[i] = semanticAsset{SourceKey: source, ID: id, MediaType: "image", Filename: id + ".jpg", CapturedAt: now.Add(time.Duration(i) * time.Minute), Vector: v}
	}
	service := newCatalogSemanticSearchBinaryFixture(t, source, assets, now)
	store := service.catalog
	m, err := readSemanticBinaryActiveManifest(store.semanticBinaryActiveManifestPath(source, profile))
	if err != nil {
		t.Fatal(err)
	}
	path := store.semanticBinaryIndexPath(source, profile, m.Header.AssetGeneration)
	migrateCompactForTest(t, store, path, m)
	query := []float32{0, 1, 0, 0}
	reader, _, err := store.openSemanticBinaryIndexFile(ctx, source, profile)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if reader.compact == nil {
		t.Fatal("expected migrated search path")
	}
	hits, err := reader.compactScores(ctx, query, nil)
	if err != nil {
		t.Fatal(err)
	}
	truth := make([]semanticScoredAsset, 0, len(hits))
	for _, hit := range hits {
		a, err := reader.assetForOrdinal(ctx, hit.ordinal)
		if err != nil {
			t.Fatal(err)
		}
		score := semanticDot(query, a.Vector)
		if math.Abs(float64(score-hit.score)) > float64(hit.errorBound) {
			t.Fatalf("FP32 score outside refinement bound at %d", hit.ordinal)
		}
		truth = append(truth, semanticScoredAsset{Asset: a, Similarity: score})
	}
	sortSemanticScoredAssets(truth)
	sortCompactHits(hits)
	rank := compactRanking{reader: reader, hits: hits, query: query}
	for _, n := range []int{64, 150, 61} {
		got, err := rank.prefix(ctx, n)
		if err != nil {
			t.Fatal(err)
		}
		for i, x := range got {
			if x.Asset.ID != truth[i].Asset.ID || x.Similarity != truth[i].Similarity {
				t.Fatalf("prefix %d differs at %d", n, i)
			}
		}
	}
	from := now.Add(510 * time.Minute)
	to := now.Add(519 * time.Minute)
	for _, filters := range []AssetSearchFilters{{}, {MediaTypes: []string{"image"}}, {MediaTypes: []string{"video"}}, {MediaTypes: []string{"image"}, CapturedAt: &AssetSearchCapturedTime{From: &from, To: &to}}} {
		eligible := make([]semanticScoredAsset, 0, len(truth))
		for _, x := range truth {
			if catalogAssetMatchesSearchFilters(Asset{Type: x.Asset.MediaType, CapturedAt: x.Asset.CapturedAt}, filters) {
				eligible = append(eligible, x)
			}
		}
		want := diversifySemanticCandidateSnapshot(eligible)
		for _, p := range []int{0, 1, 5} {
			req, err := normalizeAssetSearchRequest(AssetSearchRequest{Collection: AssetCollectionRequest{Kind: CollectionKindSearch, Query: &AssetSearchQuery{Text: "beach", Mode: QueryModeSemantic}, Filters: filters}, Page: AssetSearchPageRequest{Index: p, Size: 7}})
			if err != nil {
				t.Fatal(err)
			}
			got, err := service.searchCatalogSemanticAssets(ctx, req, profile, AssetSearchOptions{IncludeSemanticScores: true})
			if err != nil {
				t.Fatal(err)
			}
			expected := want[min(p*7, len(want)):min((p+1)*7, len(want))]
			if len(got.Items) != len(expected) || (got.NextPageIndex != nil) != ((p+1)*7 < len(want)) {
				t.Fatalf("filter %v page %d: got %d, want %d", filters, p, len(got.Items), len(expected))
			}
			for i, item := range got.Items {
				if item.ID != expected[i].Asset.ID {
					t.Fatalf("filter %v page %d rank %d: got %s want %s", filters, p, i, item.ID, expected[i].Asset.ID)
				}
			}
		}
	}
}

func TestFilteredSemanticPageBoundaries(t *testing.T) {
	const source = "1111111111111111"
	ctx := t.Context()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	profile := testImageSemanticProfile{}
	service := newCatalogSemanticSearchBinaryFixture(t, source, []semanticAsset{
		{SourceKey: source, ID: "photo", Filename: "photo.jpg", MediaType: "image", CapturedAt: now, Vector: []float32{0, 1, 0, 0}},
	}, now)
	for _, media := range []string{"image", "video"} {
		for index := range 2 {
			req, err := normalizeAssetSearchRequest(AssetSearchRequest{
				Collection: AssetCollectionRequest{
					Kind: CollectionKindSearch, Query: &AssetSearchQuery{Mode: QueryModeSemantic, Text: "beach"},
					Filters: AssetSearchFilters{MediaTypes: []string{media}},
				},
				Page: AssetSearchPageRequest{Index: index, Size: 2},
			})
			if err != nil {
				t.Fatal(err)
			}
			got, err := service.searchCatalogSemanticAssets(ctx, req, profile, AssetSearchOptions{})
			if err != nil {
				t.Fatal(err)
			}
			wantItems := 0
			if media == "image" && index == 0 {
				wantItems = 1
			}
			if got.Items == nil || len(got.Items) != wantItems || got.NextPageIndex != nil {
				t.Fatalf("media=%s page=%d: items=%v next=%v", media, index, got.Items, got.NextPageIndex)
			}
			if index == 0 && got.Boundary != nil || index > 0 && (got.Boundary == nil || got.Boundary.Kind != BoundaryPastEnd) {
				t.Fatalf("media=%s page=%d: unexpected boundary %v", media, index, got.Boundary)
			}
		}
	}
}

// A page first opened against the original index must continue at the
// identical offset after the same generation is migrated or repaired.
func TestSemanticPagesAcrossCompactMigration(t *testing.T) {
	const source = "1111111111111111"
	now := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	var assets []semanticAsset
	for i := range 156 {
		id := fmt.Sprintf("recent-%03d", i)
		assets = append(assets, semanticAsset{SourceKey: source, ID: id, MediaType: "image", Filename: id + ".jpg", CapturedAt: now.Add(time.Duration(i) * time.Minute), Vector: normalizeSemanticVector([]float32{1, float32(math.Sin(float64(i))), 0.2, -0.1})})
	}
	service := newCatalogSemanticSearchBinaryFixture(t, source, assets, now)
	profile := testImageSemanticProfile{}
	store := service.catalog
	m, err := readSemanticBinaryActiveManifest(store.semanticBinaryActiveManifestPath(source, profile))
	if err != nil {
		t.Fatal(err)
	}
	path := store.semanticBinaryIndexPath(source, profile, m.Header.AssetGeneration)
	fetch := func(page int) []string {
		t.Helper()
		n, err := normalizeAssetSearchRequest(AssetSearchRequest{Collection: AssetCollectionRequest{Kind: CollectionKindSearch, Query: &AssetSearchQuery{Text: "beach", Mode: QueryModeAuto}, Filters: AssetSearchFilters{MediaTypes: []string{"image"}, CapturedAt: &AssetSearchCapturedTime{From: &now}}}, Page: AssetSearchPageRequest{Index: page, Size: 60}})
		if err != nil {
			t.Fatal(err)
		}
		got, err := service.searchCatalogSemanticAssets(context.Background(), n, profile, AssetSearchOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, item := range got.Items {
			ids = append(ids, item.ID)
		}
		return ids
	}
	first, second := fetch(0), fetch(1)
	if len(first) != 60 || len(second) != 60 {
		t.Fatalf("unexpected page sizes %d, %d", len(first), len(second))
	}
	migrateCompactForTest(t, store, path, m)
	if !slices.Equal(second, fetch(1)) || !slices.Equal(first, fetch(0)) {
		t.Fatal("rank changed when compact file became available")
	}
	if err := os.Remove(path + ".sq8"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(second, fetch(1)) {
		t.Fatal("rank changed during compact repair")
	}
}

func TestCompactMetadataFP32ReadsOnlyMatchingOrdinals(t *testing.T) {
	const matches = compactFilterProbe + 1
	file, err := os.CreateTemp(t.TempDir(), "vectors")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	ordinals := make(map[uint32]bool, matches)
	for i := range matches {
		if err := writeSemanticBinaryVector(file, []float32{1, 0, 0, 0}, 4); err != nil {
			t.Fatal(err)
		}
		ordinals[uint32(i)] = true
	}
	// Any attempted read of the logical index beyond these eligible rows
	// reaches EOF, exposing even a single unnecessary full-index scan.
	r := &semanticBinaryIndexReader{file: file, header: semanticBinaryIndexHeader{NodeCount: 350000, EmbeddingDim: 4, VectorStride: semanticBinaryVectorStride(4)}}
	sidecar, err := os.CreateTemp(t.TempDir(), "compact")
	if err != nil {
		t.Fatal(err)
	}
	defer sidecar.Close()
	cache := &compactSearchCache{}
	defer cache.close()
	r.compactCache = cache
	for _, f := range []*os.File{nil, sidecar} {
		r.compact = f
		hits, err := r.compactScores(context.Background(), []float32{1, 0, 0, 0}, ordinals)
		if err != nil || len(hits) != matches {
			t.Fatalf("sparse scores: %d, %v", len(hits), err)
		}
		for _, h := range hits {
			if !ordinals[h.ordinal] || h.score != 1 || h.errorBound != 0 {
				t.Fatalf("invalid exact hit: %+v", h)
			}
		}
		if cache.info != nil {
			t.Fatal("sparse query preloaded sidecar")
		}
	}
}

func TestCompactDensePhotoPrefixUsesLiveMixedGallery(t *testing.T) {
	ctx := t.Context()
	store, err := LoadOrCreateCatalogStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ready := catalogGalleryReadiness{immichSourceKeys: []string{"source"}}
	scope, _ := catalogGalleryProjectionScopeKey(ready)
	store.standaloneGalleryReadiness.Store(&ready)
	if _, err = store.db.Exec("INSERT INTO catalog_gallery_projection_state VALUES(1,?,?)", scope, "now"); err != nil {
		t.Fatal(err)
	}
	file, err := os.CreateTemp(t.TempDir(), "metadata")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	const count = 300
	r := &semanticBinaryIndexReader{file: file, header: semanticBinaryIndexHeader{SourceKey: canonicalSemanticCorpusSourceKey, NodeCount: count}}
	hits := make([]compactHit, 0, count)
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var offset int64
	for i := range count {
		id := fmt.Sprint(i)
		raw := encodeSemanticBinaryMetadata(semanticAsset{ID: id, MediaType: "video"})
		if _, err = file.Write(raw); err != nil {
			t.Fatal(err)
		}
		r.nodes = append(r.nodes, semanticBinaryNodeRecord{StringOffset: offset, StringLength: uint32(len(raw))})
		offset += int64(len(raw))
		hit := compactHit{ordinal: uint32(i), score: 1 - float32(i)/count, errorBound: 0.001}
		if i == 238 {
			hit.errorBound = 0.8
		}
		hits = append(hits, hit)
		if i%13 == 0 {
			continue
		}
		kind := "image"
		if i%5 == 0 {
			kind = "video"
		}
		if _, err = tx.Exec("INSERT INTO catalog_gallery_projection(canonical_asset_id,source_key,upstream_asset_id,media_type,filename,captured_at) VALUES(?,?,?,?,?,?)", id, "source", id, kind, id, formatCatalogTime(time.Unix(int64(i), 0))); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	resolver, err := store.newCatalogSemanticResultResolver(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer resolver.Close()
	if resolver.projection != catalogSemanticResultProjectionMixed {
		t.Fatal("mixed gallery scope was not selected")
	}
	norm, err := normalizeAssetSearchRequest(AssetSearchRequest{Collection: AssetCollectionRequest{Kind: CollectionKindSearch, Query: &AssetSearchQuery{Mode: QueryModeSemantic, Text: "beach"}, Filters: AssetSearchFilters{MediaTypes: []string{"image"}}}, Page: AssetSearchPageRequest{Size: 60}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := resolver.compactFilteredPrefix(ctx, norm, r, hits, 80)
	if err != nil {
		t.Fatal(err)
	}
	if len(result) < 80 || result[len(result)-1].ordinal != 238 {
		t.Fatalf("unexamined upper bound or insufficient dense prefix: %d", len(result))
	}
	for _, hit := range result {
		if hit.ordinal%13 == 0 || hit.ordinal%5 == 0 {
			t.Fatalf("stale filter or hidden result at %d", hit.ordinal)
		}
	}
}

func TestCompactCacheSharesLoadsAndExpires(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "compact")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	want := bytes.Repeat([]byte{51}, 1<<18)
	if _, err = f.Write(want); err != nil {
		t.Fatal(err)
	}
	c := &compactSearchCache{}
	defer c.close()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			reader, err := c.reader(t.Context(), f, true)
			if err != nil {
				t.Error(err)
				return
			}
			var buf [16]byte
			if _, err = reader.ReadAt(buf[:], 100); err != nil || !bytes.Equal(buf[:], want[:16]) {
				t.Error("shared compact read failed")
			}
		})
	}
	wg.Wait()
	other, err := os.CreateTemp(t.TempDir(), "second-source")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	for range 2 {
		reader, err := c.reader(t.Context(), other, true)
		if err != nil || reader != other {
			t.Fatalf("additional source should stream across pages: %v", err)
		}
		reader, err = c.reader(t.Context(), f, false)
		if err != nil || reader == f {
			t.Fatalf("first source should stay cached across pages: %v", err)
		}
	}
	c.mu.Lock()
	if c.info == nil || len(c.data) != len(want) {
		c.mu.Unlock()
		t.Fatal("working set was not cached")
	}
	c.timer.Stop()
	c.expires = time.Now().Add(-time.Second)
	c.mu.Unlock()
	c.expire()
	if c.data != nil || c.info != nil || c.timer != nil {
		t.Fatal("idle cache retained the working set")
	}
}

package catalog

// This opt-in experiment uses the production canonical-corpus publication API.
// Resource accounting is Linux-only; ordinary test runs skip the experiment.
import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type publicationMeasurementConfig struct {
	Base           int      `json:"base"`
	Dimension      int      `json:"dimension"`
	Distribution   string   `json:"distribution"`
	Queries        int      `json:"queries"`
	Visits         int      `json:"visits"`
	ProbeMS        int      `json:"probe_ms"`
	Output         string   `json:"output"`
	Scenarios      []string `json:"scenarios"`
	PublishSeconds int      `json:"publish_seconds"`
}

type publicationMeasurementProfile struct {
	testImageSemanticProfile
	dimension int
}

func (p publicationMeasurementProfile) ModelID() string { return "measurement-synthetic-v1" }
func (p publicationMeasurementProfile) VectorSpaceID() string {
	return fmt.Sprintf("measurement-synthetic-v1/d%d", p.dimension)
}
func (p publicationMeasurementProfile) EmbeddingDim() int { return p.dimension }
func (p publicationMeasurementProfile) ModelPackStatus() *SemanticModelPackStatus {
	return &SemanticModelPackStatus{ID: p.ModelID(), Name: "Synthetic publication measurement",
		Status: "installed", Source: "test", InputKind: semanticInputKindImage, Installed: true}
}

type publicationMeasurementCase struct {
	Name   string `json:"name"`
	Add    int    `json:"add"`
	Delete int    `json:"delete"`
}

// A fixed, per-vector PRNG makes vectors independent of fixture size and batching.
// Clustered vectors share one of 32 random centers plus independent noise.
func publicationMeasurementVector(index, dimension int, distribution string) []float32 {
	state := uint64(index) + 0x243f6a8885a308d3
	center := uint64(index%32) + 0x13198a2e03707344
	next := func(state *uint64) float32 {
		*state += 0x9e3779b97f4a7c15
		x := *state
		x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
		x = (x ^ (x >> 27)) * 0x94d049bb133111eb
		x ^= x >> 31
		return float32(x>>40)/float32(1<<23) - 1
	}
	vector := make([]float32, dimension)
	for i := range vector {
		vector[i] = next(&state)
		if distribution == "clustered" {
			vector[i] = next(&center) + 0.35*vector[i]
		}
	}
	return normalizeSemanticVector(vector)
}

func publicationMeasurementID(index int) string { return fmt.Sprintf("measure-%09d", index) }

func publicationMeasurementCopy(t *testing.T, destination, source string) {
	t.Helper()
	input, err := os.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	output, err := os.Create(destination)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(output, input)
	closeErr := output.Close()
	if copyErr != nil || closeErr != nil {
		t.Fatalf("copy baseline: %v / %v", copyErr, closeErr)
	}
}

type publicationMeasurementLog struct {
	mu       sync.Mutex
	output   io.Writer
	encoder  *json.Encoder
	scenario string
	seconds  map[string]float64
	counters map[string]int64
	err      error
}

func (l *publicationMeasurementLog) emit(value any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.encoder.Encode(value); err != nil && l.err == nil {
		l.err = err
	}
}

func (l *publicationMeasurementLog) Write(raw []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	line := string(raw)
	if strings.Contains(line, "semantic hnsw") && strings.Contains(line, " completed ") {
		phase := map[string]any{"event": "phase", "scenario": l.scenario}
		for _, field := range strings.Fields(line) {
			key, value, ok := strings.Cut(field, "=")
			if !ok {
				continue
			}
			if strings.HasSuffix(key, "_elapsed") {
				if elapsed, err := time.ParseDuration(value); err == nil {
					l.seconds[key] = elapsed.Seconds()
					phase[key] = elapsed.Seconds()
				}
			} else if strings.HasPrefix(key, "vector_") || key == "nodes" || key == "resume_ordinal" {
				if count, err := strconv.ParseInt(value, 10, 64); err == nil {
					l.counters[key] = count
				}
			}
		}
		if err := l.encoder.Encode(phase); err != nil && l.err == nil {
			l.err = err
		}
	}
	return l.output.Write(raw)
}

type publicationMeasurementResources struct {
	CPUSeconds float64
	PeakRSSKiB int64
	IO         map[string]int64
}

func publicationMeasurementReadResources(t *testing.T) publicationMeasurementResources {
	t.Helper()
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		t.Fatal(err)
	}
	result := publicationMeasurementResources{
		CPUSeconds: float64(usage.Utime.Sec+usage.Stime.Sec) + float64(usage.Utime.Usec+usage.Stime.Usec)/1e6,
		PeakRSSKiB: usage.Maxrss,
		IO:         make(map[string]int64),
	}
	raw, err := os.ReadFile("/proc/self/io")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 {
			result.IO[strings.TrimSuffix(fields[0], ":")], err = strconv.ParseInt(fields[1], 10, 64)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	return result
}

func publicationMeasurementSeed(t *testing.T, store *CatalogStore, cfg publicationMeasurementConfig, profile publicationMeasurementProfile) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	nowText := formatCatalogTime(now)
	// At most 512 vectors are resident during fixture generation, including 300k runs.
	for start := 0; start < cfg.Base; start += 512 {
		func() {
			tx, err := store.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			canonical, err := tx.PrepareContext(ctx, `INSERT INTO catalog_canonical_assets
			(canonical_asset_id, media_type, filename, captured_at, visibility_status,
			primary_source_key, primary_upstream_asset_id, first_seen_at, updated_at)
			VALUES (?, 'image', ?, ?, 'active', '1111111111111111', ?, ?, ?)`)
			if err != nil {
				t.Fatal(err)
			}
			source, err := tx.PrepareContext(ctx, `INSERT INTO catalog_assets
			(source_key, datasource_kind, upstream_asset_id, canonical_asset_id, media_type,
			filename, captured_at, visibility_status, first_seen_at, updated_at)
			VALUES ('1111111111111111', 'immich', ?, ?, 'image', ?, ?, 'active', ?, ?)`)
			if err != nil {
				t.Fatal(err)
			}
			inputs, err := tx.PrepareContext(ctx, `INSERT INTO canonical_semantic_vector_inputs
			(canonical_asset_id, model_id, representative_source_key, representative_upstream_asset_id,
			embedding_input, input_fingerprint, rendition_sha256, preprocessing_version, refresh_required, updated_at)
			VALUES (?, ?, '1111111111111111', ?, 'immich_preview', 'synthetic-v1', '', ?, 0, ?)`)
			if err != nil {
				t.Fatal(err)
			}
			assets := make([]semanticAsset, 0, min(512, cfg.Base-start))
			for i := start; i < min(start+512, cfg.Base); i++ {
				id := publicationMeasurementID(i)
				// New additions sort ahead of all base assets, shifting existing ordinals.
				captured := formatCatalogTime(now.Add(time.Duration(i) * time.Second))
				for _, operation := range []struct {
					statement *sql.Stmt
					args      []any
				}{
					{canonical, []any{id, id + ".jpg", captured, id, nowText, nowText}},
					{source, []any{id, id, id + ".jpg", captured, nowText, nowText}},
					{inputs, []any{id, profile.ModelID(), id, canonicalSemanticPreprocessingVersion, nowText}},
				} {
					if _, err := operation.statement.ExecContext(ctx, operation.args...); err != nil {
						t.Fatal(err)
					}
				}
				assets = append(assets, semanticAsset{ID: id, Vector: publicationMeasurementVector(i, cfg.Dimension, cfg.Distribution), VectorInput: "immich_preview"})
			}
			canonical.Close()
			source.Close()
			inputs.Close()
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := store.upsertSemanticVectors(ctx, canonicalSemanticCorpusSourceKey, profile, assets, now); err != nil {
				t.Fatal(err)
			}
		}()
	}
}

func publicationMeasurementSearch(ctx context.Context, reader *semanticBinaryIndexReader, query []float32, visits int) ([]semanticScoredAsset, error) {
	session, err := reader.newSearchSession(ctx, query)
	if err != nil {
		return nil, err
	}
	results, _, err := session.advance(ctx, visits)
	sort.Slice(results, func(i, j int) bool {
		if results[i].Similarity == results[j].Similarity {
			return results[i].Asset.ID < results[j].Asset.ID
		}
		return results[i].Similarity > results[j].Similarity
	})
	return results[:min(10, len(results))], err
}

func publicationMeasurementQuality(t *testing.T, reader *semanticBinaryIndexReader, cfg publicationMeasurementConfig, expected map[string]bool) map[string]any {
	t.Helper()
	ctx := context.Background()
	// Validate exact membership independently of ANN traversal.
	if len(reader.nodes) != len(expected) {
		t.Fatalf("nodes=%d expected=%d", len(reader.nodes), len(expected))
	}
	seen := make(map[string]bool, len(expected))
	for ordinal := range reader.nodes {
		id, err := reader.assetIDForOrdinal(ctx, uint32(ordinal))
		if err != nil || !expected[id] || seen[id] {
			t.Fatalf("invalid or duplicate published member %q: %v", id, err)
		}
		seen[id] = true
	}
	latencies := make([]float64, 0, cfg.Queries)
	recall := 0.0
	for q := 0; q < cfg.Queries; q++ {
		query := publicationMeasurementVector(1_000_000+q, cfg.Dimension, cfg.Distribution)
		// Exhaustive scalar scoring does not use HNSW traversal or SIMD dispatch.
		exact := make([]semanticScoredAsset, 0, len(reader.nodes))
		for ordinal := range reader.nodes {
			vector, err := reader.vectorForOrdinal(ctx, uint32(ordinal))
			if err != nil {
				t.Fatal(err)
			}
			var score float32
			for i := range query {
				score += vector[i] * query[i]
			}
			id, err := reader.assetIDForOrdinal(ctx, uint32(ordinal))
			if err != nil {
				t.Fatal(err)
			}
			exact = append(exact, semanticScoredAsset{Asset: semanticAsset{ID: id}, Similarity: score})
		}
		sort.Slice(exact, func(i, j int) bool {
			if exact[i].Similarity == exact[j].Similarity {
				return exact[i].Asset.ID < exact[j].Asset.ID
			}
			return exact[i].Similarity > exact[j].Similarity
		})
		top := make(map[string]bool)
		for _, result := range exact[:min(10, len(exact))] {
			top[result.Asset.ID] = true
		}
		started := time.Now()
		approximate, err := publicationMeasurementSearch(ctx, reader, query, cfg.Visits)
		latencies = append(latencies, time.Since(started).Seconds())
		if err != nil || len(approximate) != len(top) {
			t.Fatalf("ANN returned %d results: %v", len(approximate), err)
		}
		hits := 0
		for _, result := range approximate {
			if top[result.Asset.ID] {
				hits++
			}
		}
		if cfg.Visits >= len(exact) && hits != len(top) {
			t.Fatal("exhausted ANN traversal disagrees with exhaustive top-k")
		}
		recall += float64(hits) / float64(len(top))
	}
	return map[string]any{"recall_at_10": recall / float64(cfg.Queries), "queries": cfg.Queries,
		"visits": cfg.Visits, "search_seconds": latencies, "membership_exact": true}
}

func TestSemanticIndexPublicationMeasurement(t *testing.T) {
	raw := os.Getenv("TIMICH_SEMANTIC_MEASUREMENT")
	if raw == "" {
		t.Skip("opt-in: use tools/benchmarks/semantic_publication.py")
	}
	var cfg publicationMeasurementConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	runSemanticPublicationMeasurement(t, cfg)
}

func runSemanticPublicationMeasurement(t *testing.T, cfg publicationMeasurementConfig) {
	t.Helper()
	if cfg.Base < 10 || cfg.Base > 300_000 || cfg.Dimension < 4 || cfg.Dimension > 4096 || cfg.Queries < 1 || cfg.Queries > 64 || cfg.Visits < 10 || cfg.ProbeMS < 100 || cfg.PublishSeconds < 1 || (cfg.Distribution != "uniform" && cfg.Distribution != "clustered") {
		t.Fatal("invalid measurement configuration")
	}
	output, err := os.OpenFile(cfg.Output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	capture := &publicationMeasurementLog{output: log.Writer(), encoder: json.NewEncoder(output)}
	log.SetOutput(capture)
	defer log.SetOutput(capture.output)
	capture.emit(map[string]any{"event": "configuration", "config": cfg, "go": runtime.Version(),
		"arch": runtime.GOARCH, "gomaxprocs": runtime.GOMAXPROCS(0), "dot_backend": semanticDotBackend(cfg.Dimension)})
	store, err := LoadOrCreateCatalogStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	profile := publicationMeasurementProfile{dimension: cfg.Dimension}
	// Seed the maximum addition once; visibility selects independent N+delta cases.
	maxAdd := max(1, cfg.Base/100)
	seedConfig := cfg
	seedConfig.Base += maxAdd
	publicationMeasurementSeed(t, store, seedConfig, profile)
	capture.emit(map[string]any{"event": "fixture_ready"})
	ctx := context.Background()
	status := CatalogSemanticStatus{ModelID: profile.ModelID(), VectorSpaceID: profile.VectorSpaceID(),
		EmbeddingDim: cfg.Dimension, IndexedGeneration: -1, Status: semanticBackfillStatusIndexing}
	if err := store.upsertSemanticState(ctx, canonicalSemanticCorpusSourceKey, status, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	cases := []publicationMeasurementCase{{Name: "initial"}, {Name: "add_one", Add: 1},
		{Name: "add_0.1pct", Add: max(1, cfg.Base/1000)}, {Name: "add_1pct", Add: maxAdd},
		{Name: "delete_1pct", Delete: maxAdd}}
	baselineFile := filepath.Join(t.TempDir(), "baseline.tidx")
	var baselineManifest semanticBinaryActiveManifest
	var baselineState CatalogSemanticStatus
	for index, scenario := range cases {
		if index > 0 && len(cfg.Scenarios) > 0 {
			selected := false
			for _, name := range cfg.Scenarios {
				selected = selected || name == scenario.Name
			}
			if !selected {
				continue
			}
		}
		capture.mu.Lock()
		capture.scenario, capture.seconds, capture.counters = scenario.Name, make(map[string]float64), make(map[string]int64)
		capture.mu.Unlock()
		capture.emit(map[string]any{"event": "scenario_started", "scenario": scenario})
		if index > 0 {
			// Restore the same published N-node baseline before every mutation. The
			// production cleanup removes older generations, so retain a separate copy.
			publicationMeasurementCopy(t, store.semanticBinaryIndexPath(canonicalSemanticCorpusSourceKey, profile, 1), baselineFile)
			if err := store.activateSemanticBinaryManifest(ctx, canonicalSemanticCorpusSourceKey, profile, baselineManifest); err != nil {
				t.Fatal(err)
			}
			if err := store.upsertSemanticState(ctx, canonicalSemanticCorpusSourceKey, baselineState, time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
		}
		func() {
			tx, err := store.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			// Every case uses the same original base corpus, not cumulative additions.
			for _, table := range []string{"catalog_canonical_assets", "catalog_assets"} {
				idColumn := "canonical_asset_id"
				if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET visibility_status = CASE WHEN `+idColumn+` >= ? AND `+idColumn+` < ? THEN 'active' ELSE 'missing' END`,
					publicationMeasurementID(scenario.Delete), publicationMeasurementID(cfg.Base+scenario.Add)); err != nil {
					t.Fatal(err)
				}
			}
			// Visibility triggers request fresh embeddings for reactivated sources.
			// The fixture represents already completed embeddings for this exact input;
			// acknowledge their ledger after changing visibility, before publication.
			if _, err := tx.ExecContext(ctx, `UPDATE canonical_semantic_vector_inputs SET refresh_required = 0`); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE semantic_state SET asset_generation = ? WHERE source_key = ? AND model_id = ?`, index+1, canonicalSemanticCorpusSourceKey, profile.ModelID()); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
		}()
		if err := store.enqueueSemanticIndexJob(ctx, canonicalSemanticCorpusSourceKey, profile, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		var oldReader *semanticBinaryIndexReader
		baseline := []float64{}
		query := publicationMeasurementVector(1_000_000, cfg.Dimension, cfg.Distribution)
		if index > 0 {
			oldReader, _, err = store.openSemanticBinaryIndexFile(ctx, canonicalSemanticCorpusSourceKey, profile)
			if err != nil {
				t.Fatal(err)
			}
			if oldReader.header.AssetGeneration != 1 || len(oldReader.nodes) != cfg.Base {
				t.Fatal("mutation did not start from the original published baseline")
			}
			for q := 0; q < 5; q++ {
				started := time.Now()
				if _, err := publicationMeasurementSearch(ctx, oldReader, query, cfg.Visits); err != nil {
					t.Fatal(err)
				}
				baseline = append(baseline, time.Since(started).Seconds())
			}
		}
		probeCtx, cancel := context.WithCancel(ctx)
		var probes []float64
		var probeError error
		done := make(chan struct{})
		go func() {
			defer close(done)
			if oldReader == nil {
				return
			}
			ticker := time.NewTicker(time.Duration(cfg.ProbeMS) * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-probeCtx.Done():
					return
				case <-ticker.C:
					started := time.Now()
					results, err := publicationMeasurementSearch(probeCtx, oldReader, query, cfg.Visits)
					if probeCtx.Err() != nil {
						return
					}
					if err != nil || len(results) != 10 {
						probeError = fmt.Errorf("old snapshot returned %d results: %v", len(results), err)
						return
					}
					probes = append(probes, time.Since(started).Seconds())
				}
			}
		}()
		before := publicationMeasurementReadResources(t)
		started := time.Now()
		publishCtx, cancelPublish := context.WithTimeout(ctx, time.Duration(cfg.PublishSeconds)*time.Second)
		var published SemanticIndexPublishResult
		var publishErr error
		pprof.Do(publishCtx, pprof.Labels("measurement_phase", "publication", "scenario", scenario.Name), func(ctx context.Context) {
			published, publishErr = store.PublishNextSemanticIndexJob(ctx, []string{canonicalSemanticCorpusSourceKey}, profile, time.Now().UTC())
		})
		cancelPublish()
		wall := time.Since(started).Seconds()
		cancel()
		<-done
		after := publicationMeasurementReadResources(t)
		if oldReader != nil {
			oldReader.Close()
		}
		ioDelta := make(map[string]int64)
		for name, value := range after.IO {
			ioDelta[name] = value - before.IO[name]
		}
		capture.emit(map[string]any{"event": "publication", "scenario": scenario, "nodes": published.IndexedVectorCount,
			"completed": published.Published, "error": fmt.Sprint(publishErr),
			"backfill_status": published.Status.Status, "completed_vectors": published.Status.CompletedVectorCount,
			"eligible_vectors": published.Status.EligibleAssetCount, "remaining_vectors": published.Status.RemainingVectorCount,
			"wall_seconds": wall, "cpu_seconds": after.CPUSeconds - before.CPUSeconds, "process_peak_rss_kib": after.PeakRSSKiB,
			"io_delta": ioDelta, "phase_seconds": capture.seconds, "builder_metrics": capture.counters,
			"baseline_search_seconds": baseline, "during_publication_search_seconds": probes})
		if publishErr != nil || !published.Published || probeError != nil {
			paths, _ := filepath.Glob(filepath.Join(store.root, semanticBinaryIndexDirName, "*.build.db"))
			for _, path := range paths {
				db, err := sql.Open("sqlite", path)
				if err != nil {
					capture.emit(map[string]any{"event": "interrupted_checkpoint_unavailable", "error": err.Error()})
					continue
				}
				db.SetMaxOpenConns(1)
				// Cancellation can leave database/sql's rollback finishing on another
				// goroutine. Wait briefly, without masking the original publish error.
				readCtx, cancelRead := context.WithTimeout(context.Background(), 5*time.Second)
				_, err = db.ExecContext(readCtx, `PRAGMA busy_timeout = 5000`)
				checkpoint := map[string]string{}
				var rows *sql.Rows
				if err == nil {
					rows, err = db.QueryContext(readCtx, `SELECT key, value FROM build_meta WHERE key IN ('node_count', 'next_ordinal', 'chain_next_ordinal', 'phase')`)
				}
				if err != nil {
					cancelRead()
					db.Close()
					capture.emit(map[string]any{"event": "interrupted_checkpoint_unavailable", "error": err.Error()})
					continue
				}
				for rows.Next() {
					var key, value string
					if err = rows.Scan(&key, &value); err != nil {
						break
					}
					checkpoint[key] = value
				}
				if err == nil {
					err = rows.Err()
				}
				rows.Close()
				cancelRead()
				db.Close()
				if err != nil {
					capture.emit(map[string]any{"event": "interrupted_checkpoint_unavailable", "error": err.Error()})
					continue
				}
				capture.emit(map[string]any{"event": "interrupted_checkpoint", "scenario": scenario.Name, "checkpoint": checkpoint})
			}
			t.Fatalf("publication=%+v err=%v probe=%v", published, publishErr, probeError)
		}
		if published.IndexedVectorCount != cfg.Base+scenario.Add-scenario.Delete || published.Status.Status != semanticBackfillStatusReady || published.Status.PendingIndexJobCount != 0 {
			t.Fatalf("unexpected completed publication: %+v", published)
		}
		phaseTotal := 0.0
		for _, phase := range []string{"prepare_elapsed", "build_elapsed", "binary_elapsed", "manifest_elapsed", "membership_elapsed", "status_elapsed", "finalize_elapsed", "activate_elapsed", "cleanup_elapsed", "total_elapsed"} {
			if _, ok := capture.seconds[phase]; !ok {
				t.Fatalf("missing phase measurement %s", phase)
			}
			if phase != "total_elapsed" {
				phaseTotal += capture.seconds[phase]
			}
		}
		if phaseTotal > capture.seconds["total_elapsed"] || capture.seconds["total_elapsed"] > wall {
			t.Fatal("phase timers exceed total publication time")
		}
		if capture.counters["resume_ordinal"] != 0 {
			t.Fatal("new generation unexpectedly resumed a previous graph")
		}
		reader, _, err := store.openSemanticBinaryIndexFile(ctx, canonicalSemanticCorpusSourceKey, profile)
		if err != nil {
			t.Fatal(err)
		}
		if index == 0 {
			publicationMeasurementCopy(t, baselineFile, store.semanticBinaryIndexPath(canonicalSemanticCorpusSourceKey, profile, 1))
			baselineManifest, err = readSemanticBinaryActiveManifest(store.semanticBinaryActiveManifestPath(canonicalSemanticCorpusSourceKey, profile))
			if err != nil {
				t.Fatal(err)
			}
			baselineState, err = store.semanticStatus(ctx, canonicalSemanticCorpusSourceKey, profile)
			if err != nil {
				t.Fatal(err)
			}
		}
		expected := make(map[string]bool)
		for i := scenario.Delete; i < cfg.Base+scenario.Add; i++ {
			expected[publicationMeasurementID(i)] = true
		}
		quality := publicationMeasurementQuality(t, reader, cfg, expected)
		reader.Close()
		capture.emit(map[string]any{"event": "validation", "scenario": scenario.Name, "quality": quality})
	}
	if capture.err != nil {
		t.Fatal(capture.err)
	}
}

// Guard fixture membership, phase-log extraction, and exact-vs-ANN validation.
func TestSemanticPublicationMeasurementSmoke(t *testing.T) {
	for _, distribution := range []string{"uniform", "clustered"} {
		t.Run(distribution, func(t *testing.T) {
			runSemanticPublicationMeasurement(t, publicationMeasurementConfig{Base: 32, Dimension: 16,
				Distribution: distribution, Queries: 2, Visits: semanticSearchVisitBudget, ProbeMS: 100,
				PublishSeconds: 30, Output: filepath.Join(t.TempDir(), "measurements.jsonl")})
		})
	}
}

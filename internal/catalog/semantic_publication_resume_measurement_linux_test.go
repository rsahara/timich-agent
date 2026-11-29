package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"
)

const (
	publicationResumePhaseEnv = "TIMICH_MEASUREMENT_RESUME_PHASE"
	publicationResumeRootEnv  = "TIMICH_MEASUREMENT_RESUME_ROOT"
	publicationResumeNextEnv  = "TIMICH_MEASUREMENT_RESUME_NEXT"
)

type publicationResumeConfig struct {
	publicationMeasurementConfig
	InterruptAfterNodes int `json:"interrupt_after_nodes"`
}

func TestSemanticIndexPublicationResumeMeasurement(t *testing.T) {
	raw := os.Getenv("TIMICH_SEMANTIC_MEASUREMENT")
	if raw == "" {
		t.Skip("opt-in: semantic_publication.py --resume-after-nodes")
	}
	var cfg publicationResumeConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	if phase := os.Getenv(publicationResumePhaseEnv); phase != "" {
		runPublicationResumeWorker(t, cfg, phase)
		return
	}
	runPublicationResumeMeasurement(t, cfg)
}

// This reader never creates a builder or changes its checkpoint. WAL readers can
// observe committed chunks while the worker owns the only writable connection.
func readPublicationResumeCheckpoint(ctx context.Context, path string) (map[string]string, error) {
	uri := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT key, value FROM build_meta`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := make(map[string]string)
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		values[key] = value
	}
	return values, rows.Err()
}

func runPublicationResumeMeasurement(t *testing.T, cfg publicationResumeConfig) {
	t.Helper()
	if cfg.Base < 384 || cfg.Base > 300_000 || cfg.Dimension < 4 || cfg.Dimension > 4096 ||
		cfg.InterruptAfterNodes < semanticIndexBuilderTransactionSize || cfg.InterruptAfterNodes%semanticIndexBuilderTransactionSize != 0 ||
		cfg.Base <= cfg.InterruptAfterNodes+semanticIndexBuilderTransactionSize || cfg.PublishSeconds < 1 ||
		cfg.Queries < 1 || cfg.Queries > 64 || cfg.Visits < 10 || (cfg.Distribution != "uniform" && cfg.Distribution != "clustered") {
		t.Fatal("invalid resume measurement configuration")
	}
	output, err := os.OpenFile(cfg.Output, os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	encoder := json.NewEncoder(output)
	emit := func(value any) {
		t.Helper()
		if err := encoder.Encode(value); err != nil {
			t.Fatal(err)
		}
	}
	emit(map[string]any{"event": "resume_configuration", "config": cfg, "method": "SIGTERM cancellation, close, fresh worker",
		"go": runtime.Version(), "arch": runtime.GOARCH, "gomaxprocs": runtime.GOMAXPROCS(0), "dot_backend": semanticDotBackend(cfg.Dimension)})
	root := t.TempDir()
	store, err := LoadOrCreateCatalogStore(root)
	if err != nil {
		t.Fatal(err)
	}
	profile := publicationMeasurementProfile{dimension: cfg.Dimension}
	publicationMeasurementSeed(t, store, cfg.publicationMeasurementConfig, profile)
	status := CatalogSemanticStatus{ModelID: profile.ModelID(), VectorSpaceID: profile.VectorSpaceID(),
		EmbeddingDim: cfg.Dimension, AssetGeneration: 1, IndexedGeneration: -1, Status: semanticBackfillStatusIndexing}
	if err := store.upsertSemanticState(context.Background(), canonicalSemanticCorpusSourceKey, status, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	// Fix the synthetic generation explicitly; ordinary state upserts preserve
	// the current generation when a row already exists.
	if _, err := store.db.ExecContext(context.Background(), `UPDATE semantic_state SET asset_generation = 1
		WHERE source_key = ? AND model_id = ?`, canonicalSemanticCorpusSourceKey, profile.ModelID()); err != nil {
		t.Fatal(err)
	}
	if err := store.enqueueSemanticIndexJob(context.Background(), canonicalSemanticCorpusSourceKey, profile, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.root, semanticBinaryIndexDirName, store.semanticBinaryIndexBaseName(canonicalSemanticCorpusSourceKey, profile)+".g1.build.db")
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	// The helper may only open the disposable catalog created by this parent.
	if err := os.WriteFile(filepath.Join(root, "publication-measurement-owned"), []byte(cfg.Output), 0o600); err != nil {
		t.Fatal(err)
	}
	rawConfig, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	startWorker := func(phase string, next int) (*exec.Cmd, <-chan error) {
		command := exec.Command(os.Args[0], "-test.run=^TestSemanticIndexPublicationResumeMeasurement$", "-test.v", "-test.timeout=0")
		command.Env = append(os.Environ(), "TIMICH_SEMANTIC_MEASUREMENT="+string(rawConfig),
			publicationResumePhaseEnv+"="+phase, publicationResumeRootEnv+"="+root, publicationResumeNextEnv+"="+strconv.Itoa(next))
		command.Stdout, command.Stderr = os.Stdout, os.Stderr
		if err := command.Start(); err != nil {
			t.Fatal(err)
		}
		completed := make(chan error, 1)
		finished := make(chan struct{})
		go func() {
			completed <- command.Wait()
			close(finished)
		}()
		t.Cleanup(func() {
			_ = command.Process.Kill()
			<-finished
		})
		return command, completed
	}
	workersStarted := time.Now()
	worker, completed := startWorker("interrupt", 0)
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	limit := time.NewTimer(time.Duration(cfg.PublishSeconds) * time.Second)
	defer limit.Stop()
	var observed map[string]string
	var signaledAt time.Time
watch:
	for {
		select {
		case err := <-completed:
			t.Fatalf("worker exited before interruption: %v", err)
		case <-limit.C:
			t.Fatal("worker did not reach interruption checkpoint within budget")
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			values, err := readPublicationResumeCheckpoint(ctx, path)
			cancel()
			if err != nil {
				continue // File/schema may not yet exist during preparation.
			}
			next, _ := strconv.Atoi(values["next_ordinal"])
			if next >= cfg.InterruptAfterNodes {
				observed = values
				signaledAt = time.Now()
				if err := worker.Process.Signal(syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
				break watch
			}
		}
	}
	select {
	case err := <-completed:
		if err != nil {
			t.Fatalf("interrupted worker: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("worker did not stop after SIGTERM")
	}
	stopSeconds := time.Since(signaledAt).Seconds()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	checkpoint, err := readPublicationResumeCheckpoint(ctx, path)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	next, err := strconv.Atoi(checkpoint["next_ordinal"])
	if err != nil || next < cfg.InterruptAfterNodes || next >= cfg.Base || next%semanticIndexBuilderTransactionSize != 0 || checkpoint["phase"] != "building" {
		t.Fatalf("invalid interrupted checkpoint: %v / %v", checkpoint, err)
	}
	emit(map[string]any{"event": "resume_checkpoint", "observed": observed, "persisted": checkpoint, "next_ordinal": next,
		"signal_to_exit_seconds": stopSeconds})
	_, completed = startWorker("resume", next)
	select {
	case err := <-completed:
		if err != nil {
			t.Fatalf("resumed worker: %v", err)
		}
	case <-time.After(time.Duration(cfg.PublishSeconds+15) * time.Second):
		t.Fatal("resumed worker exceeded budget")
	}
	emit(map[string]any{"event": "resume_complete", "wall_including_validation_seconds": time.Since(workersStarted).Seconds()})
}

func runPublicationResumeWorker(t *testing.T, cfg publicationResumeConfig, phase string) {
	t.Helper()
	root := os.Getenv(publicationResumeRootEnv)
	marker, err := os.ReadFile(filepath.Join(root, "publication-measurement-owned"))
	if err != nil || string(marker) != cfg.Output || (phase != "interrupt" && phase != "resume") {
		t.Fatal("worker catalog is not owned by this measurement")
	}
	output, err := os.OpenFile(cfg.Output, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	capture := &publicationMeasurementLog{output: log.Writer(), encoder: json.NewEncoder(output),
		scenario: phase, seconds: make(map[string]float64), counters: make(map[string]int64)}
	log.SetOutput(capture)
	defer log.SetOutput(capture.output)
	store, err := LoadOrCreateCatalogStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	profile := publicationMeasurementProfile{dimension: cfg.Dimension}
	signalCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, time.Duration(cfg.PublishSeconds)*time.Second)
	defer cancel()
	before := publicationMeasurementReadResources(t)
	started := time.Now()
	published, publishErr := store.PublishNextSemanticIndexJob(ctx, []string{canonicalSemanticCorpusSourceKey}, profile, time.Now().UTC())
	wall := time.Since(started).Seconds()
	after := publicationMeasurementReadResources(t)
	ioDelta := make(map[string]int64)
	for key, value := range after.IO {
		ioDelta[key] = value - before.IO[key]
	}
	capture.emit(map[string]any{"event": "resume_publication", "phase": phase, "pid": os.Getpid(), "completed": published.Published,
		"error": fmt.Sprint(publishErr), "wall_seconds": wall, "cpu_seconds": after.CPUSeconds - before.CPUSeconds,
		"process_peak_rss_kib": after.PeakRSSKiB, "io_delta": ioDelta, "phase_seconds": capture.seconds, "builder_metrics": capture.counters,
		"nodes": published.IndexedVectorCount, "backfill_status": published.Status.Status,
		"eligible_vectors": published.Status.EligibleAssetCount, "completed_vectors": published.Status.CompletedVectorCount,
		"remaining_vectors": published.Status.RemainingVectorCount})
	var jobStatus string
	var attempts int
	if err := store.db.QueryRowContext(context.Background(), `SELECT status, attempts FROM semantic_index_jobs`).Scan(&jobStatus, &attempts); err != nil {
		t.Fatal(err)
	}
	capture.emit(map[string]any{"event": "resume_job", "phase": phase, "status": jobStatus, "attempts": attempts})
	if phase == "resume" && publishErr != nil {
		path := filepath.Join(store.root, semanticBinaryIndexDirName, store.semanticBinaryIndexBaseName(canonicalSemanticCorpusSourceKey, profile)+".g1.build.db")
		readCtx, cancelRead := context.WithTimeout(context.Background(), 5*time.Second)
		checkpoint, readErr := readPublicationResumeCheckpoint(readCtx, path)
		cancelRead()
		capture.emit(map[string]any{"event": "resume_incomplete_checkpoint", "checkpoint": checkpoint, "read_error": fmt.Sprint(readErr)})
	}
	if phase == "interrupt" {
		if !errors.Is(publishErr, context.Canceled) || published.Published || jobStatus != semanticIndexJobStatusQueued || attempts != 0 {
			t.Fatalf("unexpected cancellation result: %+v / %v / %s / %d", published, publishErr, jobStatus, attempts)
		}
	} else {
		if publishErr != nil || !published.Published || published.IndexedVectorCount != cfg.Base || published.Status.Status != semanticBackfillStatusReady ||
			published.Status.CompletedVectorCount != cfg.Base || published.Status.EligibleAssetCount != cfg.Base || published.Status.RemainingVectorCount != 0 ||
			published.Status.PendingIndexJobCount != 0 || jobStatus != semanticIndexJobStatusCompleted || attempts != 1 {
			t.Fatalf("unexpected resume result: %+v / %v / %s / %d", published, publishErr, jobStatus, attempts)
		}
		expectedNext, err := strconv.ParseInt(os.Getenv(publicationResumeNextEnv), 10, 64)
		if err != nil || expectedNext <= 0 || capture.counters["resume_ordinal"] != expectedNext {
			t.Fatalf("resume ordinal=%d expected=%d error=%v", capture.counters["resume_ordinal"], expectedNext, err)
		}
		reader, _, err := store.openSemanticBinaryIndexFile(context.Background(), canonicalSemanticCorpusSourceKey, profile)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		expected := make(map[string]bool, cfg.Base)
		for index := 0; index < cfg.Base; index++ {
			expected[publicationMeasurementID(index)] = true
		}
		quality := publicationMeasurementQuality(t, reader, cfg.publicationMeasurementConfig, expected)
		capture.emit(map[string]any{"event": "resume_validation", "quality": quality, "expected_resume_ordinal": expectedNext})
	}
	if capture.err != nil {
		t.Fatal(capture.err)
	}
}

func TestSemanticPublicationResumeMeasurementSmoke(t *testing.T) {
	runPublicationResumeMeasurement(t, publicationResumeConfig{
		publicationMeasurementConfig: publicationMeasurementConfig{Base: 384, Dimension: 16, Distribution: "clustered",
			Queries: 2, Visits: 4096, PublishSeconds: 120, Output: filepath.Join(t.TempDir(), "resume.jsonl")},
		InterruptAfterNodes: 128,
	})
}

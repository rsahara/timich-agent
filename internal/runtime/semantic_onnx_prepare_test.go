package runtime

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/rsahara/timich-agent/internal/catalog"
)

func TestSemanticPrepareSelectsOnlyRunningTextRuntime(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.URL.Path != "/prepare-text" || string(body) != "{}" {
			t.Errorf("unexpected prepare request %s %s", r.Method, r.URL.Path)
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	key := semanticONNXRuntimeKey(catalog.SemanticModelRuntimeLayout{ModelID: "a", VectorSpaceID: "b"})
	p := &managedSemanticONNXRuntimeProcess{status: semanticONNXRuntimeStatusRunning, serverURL: server.URL}
	m := &semanticONNXRuntimeManager{processes: map[string]*managedSemanticONNXRuntimeProcess{key: p}}
	m.prepareText(context.Background(), "other", "b")
	m.prepareText(context.Background(), "a", "other")
	m.prepareText(context.Background(), "a", "b")
	m.prepareText(context.Background(), "a", "b")
	p.status = "stopped"
	m.prepareText(context.Background(), "a", "b")
	if calls.Load() != 2 {
		t.Fatalf("got %d text preparations", calls.Load())
	}
}

func TestSemanticPreparationCoalescesWithoutHoldingRequest(t *testing.T) {
	a := newTestAgentRuntime(t, BuildInfo{}, nil)
	// Hold the catalog lookup so preparation cannot finish between requests.
	a.mu.Lock()
	for range 4 {
		a.PrepareSemanticSearch()
	}
	pending := a.background.Pending()
	a.background.CloseAdmission()
	a.mu.Unlock()
	if pending != 1 {
		t.Fatalf("concurrent search opens registered %d jobs, want 1", pending)
	}
	if err := a.background.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
}

package catalog

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestForegroundReadPoolRemainsAvailableWhenBackgroundPoolIsBusy(t *testing.T) {
	store, err := LoadOrCreateCatalogStore(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateCatalogStore() error = %v", err)
	}
	defer store.Close()

	backgroundConn, err := store.backgroundReadDB.Conn(context.Background())
	if err != nil {
		t.Fatalf("backgroundReadDB.Conn() error = %v", err)
	}
	defer backgroundConn.Close()

	foregroundCtx, cancelForeground := context.WithTimeout(context.Background(), time.Second)
	defer cancelForeground()
	normalized, err := normalizeAssetSearchRequest(AssetSearchRequest{
		Collection: AssetCollectionRequest{Kind: CollectionKindTimeline},
		Page:       AssetSearchPageRequest{Index: 0, Size: 60},
	})
	if err != nil {
		t.Fatalf("normalizeAssetSearchRequest() error = %v", err)
	}
	if _, err := store.SearchCatalogAssets(foregroundCtx, normalized); err != nil {
		t.Fatalf("SearchCatalogAssets() error while background pool is occupied = %v", err)
	}

	backgroundCtx, cancelBackground := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancelBackground()
	_, err = store.SemanticBackfillStatus(backgroundCtx, "source-a", SemanticModelProfileStatus{
		ModelID:       "model-a",
		VectorSpaceID: "model-a/d4",
		EmbeddingDim:  4,
		InputKind:     semanticInputKindImage,
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("SemanticBackfillStatus() error = %v, want background pool deadline", err)
	}
}

func TestGalleryReadsDuringConcurrentSemanticSnapshots(t *testing.T) {
	store, err := LoadOrCreateCatalogStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ready := catalogGalleryReadiness{localSourceKeys: []string{"local"}, immichSourceKeys: []string{"immich"}}
	scope, ok := catalogGalleryProjectionScopeKey(ready)
	if !ok {
		t.Fatal("expected mixed scope")
	}
	store.standaloneGalleryReadiness.Store(&ready)
	if _, err := store.db.Exec("INSERT INTO catalog_gallery_projection_state VALUES(1,?,?)", scope, "now"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var snapshots []*catalogSemanticResultResolver
	for range catalogReadConns {
		r, err := store.newCatalogSemanticResultResolver(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if r.tx == nil {
			t.Fatal("expected mixed projection snapshot")
		}
		snapshots = append(snapshots, r)
	}
	if store.queryDB().Stats().InUse != 0 {
		t.Fatal("semantic searches occupied the gallery pool")
	}
	n, err := normalizeAssetSearchRequest(AssetSearchRequest{Collection: AssetCollectionRequest{Kind: CollectionKindTimeline}, Page: AssetSearchPageRequest{Size: 60}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SearchCatalogAssets(ctx, n); err != nil {
		t.Fatal(err)
	}
	for _, r := range snapshots {
		r.Close()
	}
	if store.semanticReadDB.Stats().OpenConnections != 0 {
		t.Fatal("idle semantic connections retained")
	}
}

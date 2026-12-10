package catalog

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"
)

func TestCatalogSearchLookaheadPreservesFilteredPages(t *testing.T) {
	const sourceKey = "1111111111111111"
	today := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	ages := []int{1, 2, 3, 7, 8, 29, 30, 31, 183, 184, 185, 364, 365, 366}
	assets := make([]ImmichMirrorAsset, 0, len(ages)*2)
	for _, age := range ages {
		for _, mediaType := range []string{"image", "video"} {
			id := fmt.Sprintf("%03d-%s", age, mediaType)
			assets = append(assets, ImmichMirrorAsset{
				UpstreamAssetID: id,
				MediaType:       mediaType,
				Filename:        "holiday-" + id,
				CapturedAt:      today.AddDate(0, 0, -age),
			})
		}
	}
	for _, datasource := range []struct {
		name      string
		readiness catalogGalleryReadiness
	}{
		{"indexed Immich", catalogGalleryReadiness{immichSourceKeys: []string{sourceKey}, immichOnly: true}},
		{"mixed projection", catalogGalleryReadiness{immichSourceKeys: []string{sourceKey}, localSourceKeys: []string{"2222222222222222"}}},
	} {
		t.Run(datasource.name, func(t *testing.T) {
			store, err := LoadOrCreateCatalogStore(t.TempDir())
			if err != nil {
				t.Fatalf("open catalog: %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })
			store.setStandaloneGalleryReadiness(datasource.readiness)
			if _, err := store.ReplaceFull(t.Context(), sourceKey, assets, 0, today); err != nil {
				t.Fatalf("seed catalog: %v", err)
			}

			for _, mediaType := range []string{"", "image", "video"} {
				for _, dateFilter := range []struct {
					name string
					from time.Time
				}{
					{name: "all dates"},
					{"7 days", today.AddDate(0, 0, -7)},
					{"30 days", today.AddDate(0, 0, -30)},
					{"6 months", today.AddDate(0, -6, 0)},
					{"1 year", today.AddDate(-1, 0, 0)},
				} {
					filters := AssetSearchFilters{}
					if mediaType != "" {
						filters.MediaTypes = []string{mediaType}
					}
					if !dateFilter.from.IsZero() {
						filters.CapturedAt = &AssetSearchCapturedTime{From: &dateFilter.from}
					}
					testName := mediaType + "/" + dateFilter.name
					if mediaType != "" || filters.CapturedAt != nil {
						t.Run("timeline/"+testName, func(t *testing.T) {
							assertCatalogLookaheadPages(t, store, AssetCollectionRequest{
								Kind: CollectionKindTimeline, Filters: filters,
							})
						})
					}
					t.Run("filename/"+testName, func(t *testing.T) {
						assertCatalogLookaheadPages(t, store, AssetCollectionRequest{
							Kind: CollectionKindSearch, Filters: filters,
							Query: &AssetSearchQuery{Mode: QueryModeFilename, Text: "holiday"},
						})
					})
				}
			}
		})
	}
}

func assertCatalogLookaheadPages(t *testing.T, store *CatalogStore, collection AssetCollectionRequest) {
	t.Helper()
	const pageSize = 3
	request := AssetSearchRequest{Collection: collection, Page: AssetSearchPageRequest{Size: pageSize}}
	search := func() AssetSearchPage {
		t.Helper()
		normalized, err := normalizeAssetSearchRequest(request)
		if err != nil {
			t.Fatalf("normalize search: %v", err)
		}
		page, err := store.SearchCatalogAssets(t.Context(), normalized)
		if err != nil {
			t.Fatalf("search: %v", err)
		}
		return page
	}
	first := search()
	if first.Total <= pageSize || first.TotalAccuracy != TotalAccuracyExact {
		t.Fatalf("default total = %d (%s), want an exact total greater than %d", first.Total, first.TotalAccuracy, pageSize)
	}
	for _, index := range []int{0, (first.Total - 1) / pageSize, (first.Total-1)/pageSize + 1} {
		request.Page.Index = index
		request.SkipExactTotal = false
		exact := search()
		request.SkipExactTotal = true
		page := search()
		if page.CollectionKey != exact.CollectionKey ||
			!reflect.DeepEqual(page.Items, exact.Items) ||
			!reflect.DeepEqual(page.NextPageIndex, exact.NextPageIndex) ||
			!reflect.DeepEqual(page.Boundary, exact.Boundary) {
			t.Fatalf("page %d differs: lookahead=%+v exact=%+v", index, page, exact)
		}
		if index == 0 && (page.TotalAccuracy != TotalAccuracyLowerBound || page.Total != pageSize+1) {
			t.Fatalf("first page total = %d (%s), want lower bound %d", page.Total, page.TotalAccuracy, pageSize+1)
		}
		if index == (first.Total-1)/pageSize && (page.Total != first.Total || page.TotalAccuracy != TotalAccuracyExact) {
			t.Fatalf("last page total = %d (%s), want exact %d", page.Total, page.TotalAccuracy, first.Total)
		}
	}
}

type loadFailureSearchProfile struct{ testImageSemanticProfile }

func (loadFailureSearchProfile) EmbedText(context.Context, string) ([]float32, error) {
	return nil, ErrSemanticRuntimeUnavailable
}

func TestSearchOnFirstModelLoadFailure(t *testing.T) {
	const source = "1111111111111111"
	store, err := LoadOrCreateCatalogStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.setStandaloneGalleryReadiness(catalogGalleryReadiness{immichSourceKeys: []string{source}, immichOnly: true})
	now := time.Now().UTC()
	asset := ImmichMirrorAsset{UpstreamAssetID: "match", MediaType: "image", Filename: "holiday.jpg", CapturedAt: now}
	if _, err := store.ReplaceFull(t.Context(), source, []ImmichMirrorAsset{asset}, 0, now); err != nil {
		t.Fatal(err)
	}
	service := Service{catalog: store}
	for _, mode := range []string{QueryModeAuto, QueryModeSemantic} {
		request, err := normalizeAssetSearchRequest(AssetSearchRequest{
			Collection: AssetCollectionRequest{Kind: CollectionKindSearch, Query: &AssetSearchQuery{Text: "holiday", Mode: mode}},
			Page:       AssetSearchPageRequest{Size: 5},
		})
		if err != nil {
			t.Fatal(err)
		}
		page, err := service.searchCatalogSemanticAssets(t.Context(), request, loadFailureSearchProfile{}, AssetSearchOptions{})
		if err != nil || page.Resolved.Semantic == nil || page.Resolved.Semantic.Eligible {
			t.Fatalf("expected unavailable model for %s: %#v, %v", mode, page, err)
		}
		if mode == QueryModeAuto && (page.Resolved.QueryMode != QueryModeFilename || len(page.Items) != 1 || page.Items[0].ID != "match") {
			t.Fatalf("missing first-query filename fallback: %#v", page)
		}
		if mode == QueryModeSemantic && (page.Resolved.QueryMode != QueryModeSemantic || len(page.Items) != 0) {
			t.Fatalf("unexpected explicit semantic results: %#v", page)
		}
	}
}

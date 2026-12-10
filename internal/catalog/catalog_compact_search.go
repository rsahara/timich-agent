package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const compactFilterProbe = 512

func binaryRankingAvailable(traversals []catalogSemanticSourceTraversal, requireCompact bool) bool {
	found := false
	for _, t := range traversals {
		if t.reader == nil && t.traversal != nil && t.traversal.Done() {
			continue
		}
		if t.reader == nil || (requireCompact && t.reader.compact == nil) {
			return false
		}
		found = true
	}
	return found
}

// Use the same live projection as the result resolver. In particular, a change
// of date or primary datasource must not exclude an asset using stale metadata.
func (r *catalogSemanticResultResolver) compactVisibleSQL(normalized normalizedAssetSearch) (string, []any) {
	f := normalized.Request.Collection.Filters
	var visible string
	var args []any
	if r.projection == catalogSemanticResultProjectionMixed {
		where, a := galleryProjectionFilterWhere(f.MediaTypes, f.CapturedAt)
		visible = "SELECT canonical_asset_id FROM catalog_gallery_projection " + where
		args = a
	} else if r.tx != nil {
		where, a := galleryTimelineFilterWhere(r.generation, f.MediaTypes, f.CapturedAt)
		visible = "SELECT canonical_asset_id FROM catalog_gallery_timeline " + where
		args = a
	} else {
		where, a := catalogSemanticMetadataFilterWhere(normalized, "c")
		ready, ra := catalogGalleryReadinessClause(func(k string) string { return "c." + k }, r.readiness)
		if ready != "" {
			where += " AND " + ready
		}
		visible = "SELECT c.canonical_asset_id FROM catalog_canonical_assets c " + where
		args = append(a, ra...)
	}
	return visible, args
}

func (r *catalogSemanticResultResolver) compactEligible(ctx context.Context, normalized normalizedAssetSearch, reader *semanticBinaryIndexReader) (map[uint32]bool, error) {
	h := reader.header
	db := r.queryer()
	visible, args := r.compactVisibleSQL(normalized)
	// Stream the existing media/date index. Joining thousands of score-ranked
	// ordinals back to individual gallery pages causes random HDD I/O.
	if h.SourceKey != canonicalSemanticCorpusSourceKey {
		visible = "WITH visible AS (" + visible + ") SELECT a.upstream_asset_id FROM visible v JOIN catalog_assets a ON a.canonical_asset_id=v.canonical_asset_id WHERE a.source_key=?"
		args = append(args, h.SourceKey)
	}
	rows, err := db.QueryContext(ctx, visible, args...)
	if err != nil {
		return nil, fmt.Errorf("query eligible semantic IDs: %w", err)
	}
	defer rows.Close()
	var small []string
	var many map[string]struct{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if many == nil && len(small) < compactFilterProbe {
			small = append(small, id)
			continue
		}
		if many == nil {
			many = make(map[string]struct{}, len(small)*2)
			for _, id := range small {
				many[id] = struct{}{}
			}
		}
		many[id] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("stream eligible gallery IDs: %w", err)
	}
	if many != nil {
		return reader.compactOrdinalsForIDs(ctx, many)
	}
	if len(small) == 0 {
		return map[uint32]bool{}, nil
	}
	// Check the identity in the same SQLite statement as the ordinal lookup.
	// Publication can retire or replace membership after this reader opened.
	args = []any{h.SourceKey, h.ModelID, h.VectorSpaceID, h.AssetGeneration, reader.fileSHA256}
	for _, id := range small {
		args = append(args, id)
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(small)), ",")
	rows, err = db.QueryContext(ctx, `WITH published AS (
		SELECT source_key, model_id, vector_space_id, asset_generation FROM semantic_index_membership_state
		WHERE source_key=? AND model_id=? AND vector_space_id=? AND asset_generation=? AND binary_sha256=?
	) SELECT ordinal FROM published JOIN semantic_index_membership
		USING (source_key, model_id, vector_space_id, asset_generation)
		WHERE upstream_asset_id IN (`+marks+`)
		UNION ALL SELECT -1 WHERE NOT EXISTS (SELECT 1 FROM published)`, args...)
	if err != nil {
		return nil, err
	}
	ordinals, err := compactReadOrdinals(rows, h.NodeCount)
	rows.Close()
	if !errors.Is(err, errSemanticBinaryIndexUnavailable) {
		return ordinals, err
	}
	ids := make(map[string]struct{}, len(small))
	for _, id := range small {
		ids[id] = struct{}{}
	}
	return reader.compactOrdinalsForIDs(ctx, ids)
}

func (reader *semanticBinaryIndexReader) compactHitIDArgs(ctx context.Context, hits []compactHit) (string, []any, error) {
	args := make([]any, 0, 2*len(hits))
	for _, hit := range hits {
		id, err := reader.assetIDForOrdinal(ctx, hit.ordinal)
		if err != nil {
			return "", nil, err
		}
		args = append(args, hit.ordinal, id)
	}
	return strings.TrimSuffix(strings.Repeat("(?,?),", len(hits)), ","), args, nil
}

func compactReadOrdinals(rows *sql.Rows, count int) (map[uint32]bool, error) {
	ords := map[uint32]bool{}
	for rows.Next() {
		var ord int
		if err := rows.Scan(&ord); err != nil {
			return nil, err
		}
		if ord < 0 || ord >= count {
			return nil, errSemanticBinaryIndexUnavailable
		}
		ords[uint32(ord)] = true
	}
	return ords, rows.Err()
}

func (r *catalogSemanticResultResolver) compactShortlist(ctx context.Context, normalized normalizedAssetSearch, reader *semanticBinaryIndexReader, query []float32, prefix int) ([]compactHit, error) {
	filters := normalized.Request.Collection.Filters
	// A photo-only first page often needs only a hundred membership checks,
	// even when several hundred thousand photos satisfy the filter.
	if prefix > 0 && len(filters.MediaTypes) == 1 && filters.MediaTypes[0] == "image" && filters.CapturedAt == nil {
		all, err := reader.compactScores(ctx, query, nil)
		if err != nil {
			return nil, err
		}
		sortCompactHits(all)
		return r.compactFilteredPrefix(ctx, normalized, reader, all, prefix)
	}
	var eligible map[uint32]bool
	var err error
	if len(filters.MediaTypes) > 0 || filters.CapturedAt != nil {
		eligible, err = r.compactEligible(ctx, normalized, reader)
		if err != nil {
			return nil, fmt.Errorf("resolve semantic filter from %s: %w", r.projection, err)
		}
	}
	hits, err := reader.compactScores(ctx, query, eligible)
	if err != nil {
		return nil, fmt.Errorf("score compact search candidates: %w", err)
	}
	sortCompactHits(hits)
	return hits, nil
}

// A live, single canonical projection has exactly one row per visible ID.
// Once N eligible candidates are known, upper error bounds prove how far a
// later candidate could enter their exact prefix. Never cross the normal cap.
func (r *catalogSemanticResultResolver) compactFilteredPrefix(ctx context.Context, normalized normalizedAssetSearch, reader *semanticBinaryIndexReader, all []compactHit, n int) ([]compactHit, error) {
	if err := reader.loadCompactMetadata(ctx); err != nil {
		return nil, err
	}
	visible, filters := r.compactVisibleSQL(normalized)
	end := min(len(all), 2*n)
	selected := make([]compactHit, 0, end)
	for pos := 0; pos < end; {
		next := min(end, pos+compactFilterProbe)
		batch := all[pos:next]
		marks, args, err := reader.compactHitIDArgs(ctx, batch)
		if err != nil {
			return nil, err
		}
		rows, err := r.tx.QueryContext(ctx, "WITH requested(ord,id) AS (VALUES "+marks+"), visible AS ("+visible+") SELECT requested.ord FROM requested CROSS JOIN visible ON visible.canonical_asset_id=requested.id", append(args, filters...)...)
		if err != nil {
			return nil, err
		}
		allowed, err := compactReadOrdinals(rows, reader.header.NodeCount)
		rows.Close()
		if err != nil {
			return nil, err
		}
		for _, hit := range batch {
			if allowed[hit.ordinal] {
				selected = append(selected, hit)
			}
		}
		pos = next
		if pos != end || end == len(all) {
			continue
		}
		if len(selected) < n {
			// Photos are sparse in this library. Intersect the whole ordered
			// index in one sequential pass instead of probing more random IDs.
			eligible, err := r.compactEligible(ctx, normalized, reader)
			if err != nil {
				return nil, err
			}
			selected = selected[:0]
			for _, hit := range all {
				if eligible[hit.ordinal] {
					selected = append(selected, hit)
				}
			}
			return selected, nil
		}
		lower := selected[0].score - selected[0].errorBound
		for _, hit := range selected[1:n] {
			lower = min(lower, hit.score-hit.errorBound)
		}
		// Scales vary between blocks. Inspect the bounds of the full tail.
		for i := end; i < len(all); i++ {
			if all[i].score+all[i].errorBound >= lower {
				end = i + 1
			}
		}
	}
	return selected, nil
}

// Promote only hits from the opened file, even when its SQLite membership
// has been retired between discovery and this bounded second pass.
func compactPromoted(ctx context.Context, tx *sql.Tx, published bool, normalized normalizedAssetSearch, reader *semanticBinaryIndexReader, hits []compactHit) (map[uint32]bool, error) {
	out := map[uint32]bool{}
	if len(hits) == 0 {
		return out, nil
	}
	if !published {
		if err := reader.loadCompactMetadata(ctx); err != nil {
			return nil, err
		}
	}
	join := "catalog_canonical_assets a ON a.canonical_asset_id=requested.id"
	where, filters := catalogSemanticMetadataWhere(normalized, normalized.Request.Collection.Query.Text, "a")
	if reader.header.SourceKey != canonicalSemanticCorpusSourceKey {
		join = "catalog_assets a ON a.upstream_asset_id=requested.id"
		where += " AND a.source_key=?"
		filters = append(filters, reader.header.SourceKey)
	}
	for i := 0; i < len(hits); i += compactFilterProbe {
		batch := hits[i:min(i+compactFilterProbe, len(hits))]
		var candidates string
		var args []any
		if published {
			h := reader.header
			args = []any{h.SourceKey, h.ModelID, h.VectorSpaceID, h.AssetGeneration}
			for _, hit := range batch {
				args = append(args, hit.ordinal)
			}
			marks := strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")
			candidates = "SELECT ordinal,upstream_asset_id FROM semantic_index_membership WHERE source_key=? AND model_id=? AND vector_space_id=? AND asset_generation=? AND ordinal IN (" + marks + ")"
		} else {
			marks, ids, err := reader.compactHitIDArgs(ctx, batch)
			if err != nil {
				return nil, err
			}
			candidates, args = "VALUES "+marks, ids
		}
		rows, err := tx.QueryContext(ctx, "WITH requested(ord,id) AS ("+candidates+") SELECT requested.ord FROM requested CROSS JOIN "+join+" "+where, append(args, filters...)...)
		if err != nil {
			return nil, err
		}
		found, err := compactReadOrdinals(rows, reader.header.NodeCount)
		rows.Close()
		if err != nil {
			return nil, err
		}
		for ord := range found {
			out[ord] = true
		}
	}
	return out, nil
}

func (s *Service) resolveCompactPage(ctx context.Context, a *catalogSemanticResultAccumulator, traversals []catalogSemanticSourceTraversal, budget time.Duration, stats catalogSemanticTraversalStats) (catalogSemanticResolvedPage, catalogSemanticTraversalStats, error) {
	if budget > 0 {
		started := time.Now()
		// The metadata deadline limits SQL discovery. Once membership is known,
		// preserve it while scoring with the request context on either index.
		members, timedOut, err := catalogSemanticMetadataOperationWithinBudget(ctx, catalogSemanticMetadataCandidateBudget, func(c context.Context) ([]map[uint32]bool, error) {
			sets := make([]map[uint32]bool, len(traversals))
			for i, t := range traversals {
				if t.reader == nil {
					continue
				}
				ordinals, err := a.resolver.withCompactMembership(c, t.reader, func(tx *sql.Tx, published bool) (map[uint32]bool, error) {
					return compactMetadataOrdinals(c, tx, published, a.normalized, t.reader)
				})
				if err != nil {
					return nil, err
				}
				sets[i] = ordinals
			}
			return sets, nil
		})
		stats.MetadataDiscoveryTimedOut = timedOut
		if err != nil {
			return catalogSemanticResolvedPage{}, stats, err
		}
		var metadata []compactRanking
		for i, ordinals := range members {
			if len(ordinals) == 0 {
				continue
			}
			t := traversals[i]
			hits, err := t.reader.compactScores(ctx, t.query, ordinals)
			if err != nil {
				return catalogSemanticResolvedPage{}, stats, err
			}
			sortCompactHits(hits)
			metadata = append(metadata, compactRanking{reader: t.reader, query: t.query, hits: hits})
		}
		stats.MetadataDiscoveryElapsed = time.Since(started)
		// FTS5 trigram matches the same three substring fields used for
		// promotion. Favorites are included in the same query. Once every
		// matching member was returned, a second metadata pass adds nothing.
		complete := !timedOut
		for _, rank := range metadata {
			stats.MetadataCandidates += len(rank.hits)
			if len(rank.hits) == semanticSearchVisitBudget {
				complete = false
			}
		}
		if complete {
			budget = 0
		}
		if err := addCompactPrefixes(ctx, a, metadata, nil, stats.MetadataCandidates, &stats); err != nil {
			return catalogSemanticResolvedPage{}, stats, err
		}
		if !a.NeedsMore() {
			return a.Page(), stats, nil
		}
	}
	var normal, preferred []compactRanking
	total := 0
	for _, t := range traversals {
		if t.reader == nil {
			continue
		}
		start := time.Now()
		prefix := 0
		if len(traversals) == 1 && t.sourceKey == canonicalSemanticCorpusSourceKey && a.resolver.tx != nil && budget == 0 && a.wanted <= compactFilterProbe {
			prefix = max(semanticDiversityMinCandidates, a.wanted)
		}
		hits, err := a.resolver.compactShortlist(ctx, a.normalized, t.reader, t.query, prefix)
		stats.CompactScanElapsed += time.Since(start)
		if err != nil {
			return catalogSemanticResolvedPage{}, stats, err
		}
		total += min(len(hits), semanticSearchVisitBudget)
		normal = append(normal, compactRanking{reader: t.reader, query: t.query, hits: hits})
	}
	if budget > 0 {
		// Metadata can change which rows enter the page. When the first
		// metadata tier was incomplete, determine eligibility at the exact
		// per-source cap before promoting any additional rows.
		for i := range normal {
			rank := &normal[i]
			if len(rank.hits) <= semanticSearchVisitBudget {
				continue
			}
			top, err := rank.prefixOrdinals(ctx, semanticSearchVisitBudget)
			if err != nil {
				return catalogSemanticResolvedPage{}, stats, err
			}
			rank.hits = make([]compactHit, 0, len(top))
			for _, ord := range top {
				rank.hits = append(rank.hits, compactHit{ordinal: ord, score: rank.exact[ord].Similarity})
			}
		}
		start := time.Now()
		matches, timedOut, err := catalogSemanticMetadataOperationWithinBudget(ctx, budget, func(c context.Context) ([]map[uint32]bool, error) {
			matches := make([]map[uint32]bool, len(normal))
			for i, rank := range normal {
				found, err := a.resolver.withCompactMembership(c, rank.reader, func(tx *sql.Tx, published bool) (map[uint32]bool, error) {
					return compactPromoted(c, tx, published, a.normalized, rank.reader, rank.hits)
				})
				if err != nil {
					return nil, err
				}
				matches[i] = found
			}
			return matches, nil
		})
		stats.MetadataPromotionElapsed = time.Since(start)
		stats.MetadataPromotionTimedOut = timedOut
		if err != nil {
			return catalogSemanticResolvedPage{}, stats, err
		}
		for i, found := range matches {
			rank := normal[i]
			var priority []compactHit
			remaining := rank.hits[:0]
			for _, hit := range rank.hits {
				if found[hit.ordinal] {
					priority = append(priority, hit)
				} else {
					remaining = append(remaining, hit)
				}
			}
			normal[i].hits = remaining
			normal[i].exact = nil
			preferred = append(preferred, compactRanking{reader: rank.reader, query: rank.query, hits: priority})
		}
	}
	if err := addCompactPrefixes(ctx, a, preferred, normal, total, &stats); err != nil {
		return catalogSemanticResolvedPage{}, stats, fmt.Errorf("resolve compact search prefix: %w", err)
	}
	return a.Page(), stats, nil
}

func addCompactPrefixes(ctx context.Context, a *catalogSemanticResultAccumulator, preferred, normal []compactRanking, total int, stats *catalogSemanticTraversalStats) error {
	// A metadata prefix can already have filled part of the requested window.
	// Freeze at least the entire diversity window before emitting its first row.
	target := min(total, max(semanticDiversityMinCandidates, a.wanted-len(a.matched)))
	added := 0
	for target > added {
		ranked, err := compactMergedPrefix(ctx, preferred, target)
		if err != nil {
			return err
		}
		if len(ranked) < target {
			extra, err := compactMergedPrefix(ctx, normal, target-len(ranked))
			if err != nil {
				return err
			}
			ranked = append(ranked, extra...)
		}
		ranked = diversifySemanticCandidateSnapshot(ranked)
		if err = a.Add(ctx, ranked[added:]); err != nil {
			return err
		}
		stats.Rounds++
		added = len(ranked)
		if !a.NeedsMore() || added == total {
			break
		}
		target = min(total, target*2)
	}
	for _, rankings := range [][]compactRanking{normal, preferred} {
		for _, rank := range rankings {
			stats.CandidateVisits += len(rank.exact)
		}
	}
	return nil
}

package catalog

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
)

// Keep the membership check and the metadata query in the same SQLite snapshot.
// A canonical-only resolver opens a short transaction for this operation.
func (r *catalogSemanticResultResolver) withCompactMembership(ctx context.Context, reader *semanticBinaryIndexReader, lookup func(*sql.Tx, bool) (map[uint32]bool, error)) (map[uint32]bool, error) {
	tx := r.tx
	if tx == nil {
		var err error
		tx, err = r.store.semanticQueryDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
	}
	h := reader.header
	var published bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM semantic_index_membership_state
		WHERE source_key=? AND model_id=? AND vector_space_id=? AND asset_generation=? AND binary_sha256=?)`,
		h.SourceKey, h.ModelID, h.VectorSpaceID, h.AssetGeneration, reader.fileSHA256).Scan(&published); err != nil {
		return nil, err
	}
	return lookup(tx, published)
}

func compactMetadataOrdinals(ctx context.Context, tx *sql.Tx, published bool, normalized normalizedAssetSearch, reader *semanticBinaryIndexReader) (map[uint32]bool, error) {
	if !published {
		return retiredIndexMetadataOrdinals(ctx, tx, normalized, reader)
	}
	refs, err := catalogSemanticMetadataCandidateRefs(ctx, tx, normalized, normalized.Request.Collection.Query.Text, reader.header)
	if err != nil {
		return nil, err
	}
	ordinals := make(map[uint32]bool, len(refs))
	for _, ref := range refs {
		if ref.Ordinal < 0 || ref.Ordinal >= len(reader.nodes) {
			return nil, errSemanticBinaryIndexUnavailable
		}
		ordinals[uint32(ref.Ordinal)] = true
	}
	return ordinals, nil
}

// Reproduce the published query's separate text/favorite caps and its final
// ordered UNION, using only IDs present in the immutable file this search holds.
func retiredIndexMetadataOrdinals(ctx context.Context, tx *sql.Tx, normalized normalizedAssetSearch, reader *semanticBinaryIndexReader) (map[uint32]bool, error) {
	table, fts, id := "catalog_assets", "catalog_assets_metadata_fts", "a.upstream_asset_id"
	where, filters := catalogSemanticMetadataFilterWhere(normalized, "a")
	if reader.header.SourceKey == canonicalSemanticCorpusSourceKey {
		table, fts, id = "catalog_canonical_assets", "catalog_canonical_metadata_fts", "a.canonical_asset_id"
	} else {
		where += " AND a.source_key=?"
		filters = append(filters, reader.header.SourceKey)
	}
	query := normalized.Request.Collection.Query.Text
	textSQL := fmt.Sprintf("SELECT %s FROM %s CROSS JOIN %s a ON a.rowid=%s.rowid %s AND %s MATCH ?", id, fts, table, fts, where, fts)
	var fileIDs map[string]uint32
	matches := map[string]uint32{}
	collect := func(statement string, args []any) error {
		rows, err := tx.QueryContext(ctx, statement, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for count := 0; count < semanticSearchVisitBudget && rows.Next(); {
			var assetID string
			if err := rows.Scan(&assetID); err != nil {
				return err
			}
			if fileIDs == nil {
				fileIDs = make(map[string]uint32, len(reader.nodes))
				if err := reader.visitCompactIDs(ctx, func(ord uint32, raw []byte) {
					fileIDs[string(raw)] = ord
				}); err != nil {
					return err
				}
			}
			if ord, ok := fileIDs[assetID]; ok {
				matches[assetID] = ord
				count++
			}
		}
		return rows.Err()
	}
	if err := collect(textSQL, append(slices.Clone(filters), catalogSemanticFTSQuery(query))); err != nil {
		return nil, err
	}
	if semanticFavoriteQuery(query) {
		index := "idx_catalog_assets_metadata_favorite"
		if reader.header.SourceKey == canonicalSemanticCorpusSourceKey {
			index = "idx_catalog_canonical_metadata_favorite"
		}
		favorites := fmt.Sprintf("SELECT %s FROM %s a INDEXED BY %s %s AND a.is_favorite=1", id, table, index, where)
		if err := collect(favorites, filters); err != nil {
			return nil, err
		}
	}
	ids := make([]string, 0, len(matches))
	for id := range matches {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	ordinals := make(map[uint32]bool, min(len(ids), semanticSearchVisitBudget))
	for _, id := range ids[:min(len(ids), semanticSearchVisitBudget)] {
		ordinals[matches[id]] = true
	}
	return ordinals, nil
}

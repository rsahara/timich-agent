package catalog

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
)

// LocalPhase0DiagnosticRow describes one known local filesystem location for
// Admin-only CSV diagnostics.
type LocalPhase0DiagnosticRow struct {
	SourceKey             string
	RootKey               string
	ScanRunID             string
	RootStatus            string
	Phase0Status          string
	RelativePath          string
	ReasonCode            string
	LocationStatus        string
	StatusReason          string
	SizeBytes             int64
	MTime                 string
	FastSignature         string
	SHA1Hex               string
	AssetID               string
	MediaType             string
	AssetVisibilityStatus string
	ThumbnailStatus       string
	CapturedAt            string
	FirstSeenAt           string
	LastSeenAt            string
	VerifiedAt            string
	UpdatedAt             string
}

// LocalFailureDiagnosticRow describes a failed local datasource item at one
// known location for Admin-only CSV diagnostics and support bundles.
type LocalFailureDiagnosticRow struct {
	SourceKey    string
	RootKey      string
	RelativePath string
	AssetID      string
	MediaType    string
	FailureKind  string
	Component    string
	Status       string
	Attempts     int
	LastError    string
	UpdatedAt    string
}

func LocalPhase0DiagnosticCSVHeader() []string {
	return []string{
		"source_key",
		"root_key",
		"scan_run_id",
		"root_status",
		"phase0_status",
		"relative_path",
		"reason_code",
		"location_status",
		"status_reason",
		"size_bytes",
		"mtime",
		"fast_signature",
		"sha1_hex",
		"asset_id",
		"media_type",
		"asset_visibility_status",
		"thumbnail_status",
		"captured_at",
		"first_seen_at",
		"last_seen_at",
		"verified_at",
		"updated_at",
	}
}

func LocalFailureDiagnosticCSVHeader() []string {
	return []string{
		"source_key",
		"root_key",
		"relative_path",
		"asset_id",
		"media_type",
		"failure_kind",
		"component",
		"status",
		"attempts",
		"last_error",
		"updated_at",
	}
}

func (row LocalPhase0DiagnosticRow) CSVRecord() []string {
	return []string{
		row.SourceKey,
		row.RootKey,
		row.ScanRunID,
		row.RootStatus,
		row.Phase0Status,
		row.RelativePath,
		row.ReasonCode,
		row.LocationStatus,
		row.StatusReason,
		strconv.FormatInt(row.SizeBytes, 10),
		row.MTime,
		row.FastSignature,
		row.SHA1Hex,
		row.AssetID,
		row.MediaType,
		row.AssetVisibilityStatus,
		row.ThumbnailStatus,
		row.CapturedAt,
		row.FirstSeenAt,
		row.LastSeenAt,
		row.VerifiedAt,
		row.UpdatedAt,
	}
}

func (row LocalFailureDiagnosticRow) CSVRecord() []string {
	return []string{
		row.SourceKey,
		row.RootKey,
		row.RelativePath,
		row.AssetID,
		row.MediaType,
		row.FailureKind,
		row.Component,
		row.Status,
		strconv.Itoa(row.Attempts),
		row.LastError,
		row.UpdatedAt,
	}
}

const localDiagnosticPageSize = 256

type localDiagnosticKey struct {
	assetID string
	modelID string
	id      int64
}

type localDiagnosticRecord[Row any] struct {
	key localDiagnosticKey
	row Row
}

func visitLocalDiagnosticPages[Row any](ctx context.Context, db *sql.DB, query string, argsForPage func(localDiagnosticKey) []any, scan func(*sql.Rows) (localDiagnosticRecord[Row], error), visit func(Row) error) error {
	var after localDiagnosticKey
	page := make([]localDiagnosticRecord[Row], 0, localDiagnosticPageSize)
	for {
		rows, err := db.QueryContext(ctx, query, argsForPage(after)...)
		if err != nil {
			return err
		}
		page = page[:0]
		for rows.Next() {
			record, err := scan(rows)
			if err != nil {
				rows.Close()
				return err
			}
			page = append(page, record)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		// Release the read snapshot before a slow client can block a write.
		if err := rows.Close(); err != nil {
			return err
		}
		for _, record := range page {
			if err := visit(record.row); err != nil {
				return err
			}
		}
		if len(page) < localDiagnosticPageSize {
			return nil
		}
		after = page[len(page)-1].key
	}
}

func (s *Service) VisitLocalPhase0DiagnosticRows(ctx context.Context, sourceKey string, visit func(LocalPhase0DiagnosticRow) error) error {
	if s == nil || s.catalog == nil {
		return ErrNoDatasourceConfigured
	}
	sourceKey = strings.TrimSpace(sourceKey)
	if sourceKey != "" {
		if _, _, err := s.localDatasourceAndRoot(sourceKey); err != nil {
			return err
		}
	} else if len(s.LocalDatasourceSourceKeys()) == 0 {
		return ErrNoDatasourceConfigured
	}

	query := `SELECT l.id,
			l.source_key,
			l.root_key,
			rs.last_phase0_run_id,
			rs.root_status,
			rs.phase0_status,
			l.relative_path,
			l.status,
			l.status_reason,
			l.size_bytes,
			l.mtime,
			l.fast_signature,
			l.sha1_hex,
			l.asset_id,
			l.first_seen_at,
			l.last_seen_at,
			l.verified_at,
			l.updated_at,
			a.media_type,
			a.visibility_status,
			a.thumbnail_status,
			a.captured_at
		FROM local_asset_locations l
		LEFT JOIN local_scan_root_state rs
			ON rs.source_key = l.source_key AND rs.root_key = l.root_key
		LEFT JOIN local_assets a
			ON a.source_key = l.source_key AND a.asset_id = l.asset_id`
	query += "\nWHERE l.id > ?1 AND l.id <= ?2"
	if sourceKey != "" {
		query += " AND l.source_key = ?4"
	}
	query += " ORDER BY l.id LIMIT ?3"

	readDB, err := s.catalog.openReadOnlyDB(ctx)
	if err != nil {
		return err
	}
	defer readDB.Close()
	var lastID int64
	if err := readDB.QueryRowContext(ctx, "SELECT COALESCE(MAX(id), 0) FROM local_asset_locations").Scan(&lastID); err != nil {
		return fmt.Errorf("find end of local phase0 diagnostics: %w", err)
	}
	err = visitLocalDiagnosticPages(ctx, readDB, query, func(after localDiagnosticKey) []any {
		args := []any{after.id, lastID, localDiagnosticPageSize}
		if sourceKey != "" {
			args = append(args, sourceKey)
		}
		return args
	}, scanLocalPhase0DiagnosticRow, visit)
	if err != nil {
		return fmt.Errorf("read local phase0 diagnostics: %w", err)
	}
	return nil
}

func scanLocalPhase0DiagnosticRow(rows *sql.Rows) (localDiagnosticRecord[LocalPhase0DiagnosticRow], error) {
	var result localDiagnosticRecord[LocalPhase0DiagnosticRow]
	row := &result.row
	var scanRunID sql.NullInt64
	var rootStatus sql.NullString
	var phase0Status sql.NullString
	var statusReason sql.NullString
	var sha1Hex sql.NullString
	var assetID sql.NullString
	var verifiedAt sql.NullString
	var mediaType sql.NullString
	var visibilityStatus sql.NullString
	var thumbnailStatus sql.NullString
	var capturedAt sql.NullString
	if err := rows.Scan(
		&result.key.id,
		&row.SourceKey,
		&row.RootKey,
		&scanRunID,
		&rootStatus,
		&phase0Status,
		&row.RelativePath,
		&row.LocationStatus,
		&statusReason,
		&row.SizeBytes,
		&row.MTime,
		&row.FastSignature,
		&sha1Hex,
		&assetID,
		&row.FirstSeenAt,
		&row.LastSeenAt,
		&verifiedAt,
		&row.UpdatedAt,
		&mediaType,
		&visibilityStatus,
		&thumbnailStatus,
		&capturedAt,
	); err != nil {
		return result, fmt.Errorf("scan local phase0 diagnostic row: %w", err)
	}
	if scanRunID.Valid {
		row.ScanRunID = strconv.FormatInt(scanRunID.Int64, 10)
	}
	row.RootStatus = nullableString(rootStatus)
	row.Phase0Status = nullableString(phase0Status)
	row.StatusReason = nullableString(statusReason)
	row.SHA1Hex = nullableString(sha1Hex)
	row.AssetID = nullableString(assetID)
	row.VerifiedAt = nullableString(verifiedAt)
	row.MediaType = nullableString(mediaType)
	row.AssetVisibilityStatus = nullableString(visibilityStatus)
	row.ThumbnailStatus = nullableString(thumbnailStatus)
	row.CapturedAt = nullableString(capturedAt)
	row.ReasonCode = localPhase0DiagnosticReason(row.LocationStatus, row.StatusReason)
	return result, nil
}

func (s *Service) VisitLocalFailureDiagnosticRows(ctx context.Context, sourceKey string, visit func(LocalFailureDiagnosticRow) error) error {
	if s == nil || s.catalog == nil {
		return ErrNoDatasourceConfigured
	}
	state := s.datasourceStateSnapshot()
	sourceKey = strings.TrimSpace(sourceKey)
	sourceKeys := s.LocalDatasourceSourceKeys()
	if sourceKey != "" {
		sourceKeys = []string{sourceKey}
	}
	type diagnosticSource struct{ key, rootKey string }
	var sources []diagnosticSource
	for _, key := range sourceKeys {
		_, root, err := localDatasourceAndRootFromState(state, key)
		if err != nil {
			if sourceKey != "" {
				return err
			}
			continue
		}
		sources = append(sources, diagnosticSource{key: key, rootKey: root.Key})
	}
	if len(sources) == 0 {
		return ErrNoDatasourceConfigured
	}

	readDB, err := s.catalog.openReadOnlyDB(ctx)
	if err != nil {
		return err
	}
	defer readDB.Close()
	for _, query := range localFailureDiagnosticQueries {
		for _, source := range sources {
			err := visitLocalDiagnosticPages(ctx, readDB, query, func(after localDiagnosticKey) []any {
				return []any{source.key, source.rootKey, after.assetID, after.modelID, after.id, localDiagnosticPageSize}
			}, scanLocalFailureDiagnosticRow, visit)
			if err != nil {
				return fmt.Errorf("read local failure diagnostics: %w", err)
			}
		}
	}
	return nil
}

// Parameters are source key, root key, asset cursor, model cursor, numeric
// cursor, and page size. The first three result columns carry the next cursor.
// The thumbnail join caps each asset's rowid range before SQLite sorts the
// joined rows, so one asset with many copies cannot make every page sort the
// remainder of that asset.
var localFailureDiagnosticQueries = []string{
	`SELECT
		'', '', rs.rowid,
		rs.source_key, rs.root_key, '', '', '', 'media_discovery', 'root',
		rs.root_status, 0, COALESCE(rs.root_last_error, ''), rs.updated_at
	FROM local_scan_root_state rs
	WHERE rs.source_key = ?1 AND rs.rowid > ?5
		AND (
			COALESCE(TRIM(rs.root_last_error), '') != ''
			OR rs.root_status IN ('missing', 'not_directory', 'unreadable', 'failed')
			OR rs.phase0_status = 'failed'
		)
	ORDER BY rs.rowid LIMIT ?6`,
	`SELECT
		'', '', j.id,
		j.source_key, j.root_key,
		COALESCE(loc_id.relative_path, (
			SELECT MIN(l.relative_path) FROM local_asset_locations l INDEXED BY idx_local_asset_locations_root_asset_status
			WHERE l.source_key = j.source_key AND l.root_key = j.root_key
				AND l.asset_id = j.asset_id AND l.status = 'active'
		), ''),
		COALESCE(j.asset_id, ''), COALESCE(a.media_type, ''), j.job_kind,
		'job:' || j.id, j.status, j.attempts, COALESCE(j.last_error, ''),
		COALESCE(j.completed_at, j.locked_at, j.scheduled_at, '')
	FROM local_scan_jobs j
	JOIN local_scan_root_state current_root
		ON current_root.source_key = j.source_key
		AND current_root.root_key = j.root_key
		AND current_root.root_generation = j.root_generation
	LEFT JOIN local_asset_locations loc_id ON loc_id.id = j.location_id
		AND loc_id.source_key = j.source_key AND loc_id.root_key = j.root_key
	LEFT JOIN local_assets a ON a.source_key = j.source_key AND a.asset_id = j.asset_id
	WHERE j.source_key = ?1 AND j.id > ?5
		AND j.status = 'failed' AND j.job_kind != 'thumbnail'
	ORDER BY j.id LIMIT ?6`,
	`SELECT
		a.asset_id, '', COALESCE(l.id, 0),
		a.source_key, COALESCE(l.root_key, ''), COALESCE(l.relative_path, ''),
		a.asset_id, a.media_type, 'thumbnail',
		COALESCE((
			SELECT group_concat(r.kind, '+') FROM local_renditions r
			WHERE r.source_key = a.source_key AND r.asset_id = a.asset_id AND r.status = 'failed'
		), 'rendition'),
		a.thumbnail_status, 0,
		COALESCE((
			SELECT MAX(r.last_error) FROM local_renditions r
			WHERE r.source_key = a.source_key AND r.asset_id = a.asset_id AND r.status = 'failed'
		), ''), a.updated_at
	FROM local_assets a INDEXED BY idx_local_assets_failed_thumbnails
	LEFT JOIN local_asset_locations l INDEXED BY idx_local_asset_locations_root_asset_status
		ON l.source_key = a.source_key AND l.root_key = ?2
		AND l.asset_id = a.asset_id AND l.status = 'active'
		AND l.id > CASE WHEN a.asset_id = ?3 THEN ?5 ELSE 0 END
		AND l.id <= COALESCE((
			SELECT boundary.id
			FROM local_asset_locations boundary INDEXED BY idx_local_asset_locations_root_asset_status
			WHERE boundary.source_key = a.source_key AND boundary.root_key = ?2
				AND boundary.asset_id = a.asset_id AND boundary.status = 'active'
				AND boundary.id > CASE WHEN a.asset_id = ?3 THEN ?5 ELSE 0 END
			ORDER BY boundary.id LIMIT 1 OFFSET (?6 - 1)
		), 9223372036854775807)
	WHERE a.source_key = ?1 AND a.thumbnail_status = 'failed'
		AND a.asset_id >= ?3
		AND (a.asset_id > ?3 OR (?5 > 0 AND l.id IS NOT NULL))
	ORDER BY a.asset_id, l.id LIMIT ?6`,
	`SELECT
		'', '', l.id,
		l.source_key, l.root_key, l.relative_path, COALESCE(l.asset_id, ''),
		COALESCE(a.media_type, ''), 'content_verification', 'sha1', 'failed', 1,
		COALESCE(l.content_verification_error, ''),
		COALESCE(l.content_verification_attempted_at, l.updated_at)
	FROM local_asset_locations l INDEXED BY idx_local_asset_locations_verification_failed
	LEFT JOIN local_assets a ON a.source_key = l.source_key AND a.asset_id = l.asset_id
	WHERE l.source_key = ?1 AND l.id > ?5
		AND l.status = 'active' AND l.content_verification_error IS NOT NULL
	ORDER BY l.id LIMIT ?6`,
	`SELECT
		v.upstream_asset_id, v.model_id, 0,
		v.source_key,
		COALESCE(l.root_key, ''), COALESCE(l.relative_path, ''),
		v.upstream_asset_id, a.media_type, 'embedding', v.model_id, v.status, 0,
		COALESCE(v.last_error, ''), COALESCE(v.generated_at, '')
	FROM semantic_vectors v
	JOIN local_assets a ON a.source_key = v.source_key AND a.asset_id = v.upstream_asset_id
	LEFT JOIN local_asset_locations l ON l.id = (
		SELECT candidate.id FROM local_asset_locations candidate INDEXED BY idx_local_asset_locations_asset_status
		WHERE candidate.source_key = v.source_key
			AND candidate.asset_id = v.upstream_asset_id AND candidate.status = 'active'
		ORDER BY candidate.relative_path, candidate.id LIMIT 1
	)
	WHERE v.source_key = ?1 AND v.status = 'failed'
		AND (v.upstream_asset_id, v.model_id) > (?3, ?4)
	ORDER BY v.upstream_asset_id, v.model_id LIMIT ?6`,
}

func scanLocalFailureDiagnosticRow(rows *sql.Rows) (localDiagnosticRecord[LocalFailureDiagnosticRow], error) {
	var result localDiagnosticRecord[LocalFailureDiagnosticRow]
	row := &result.row
	var rootKey sql.NullString
	var relativePath sql.NullString
	var assetID sql.NullString
	var mediaType sql.NullString
	var lastError sql.NullString
	var updatedAt sql.NullString
	if err := rows.Scan(
		&result.key.assetID,
		&result.key.modelID,
		&result.key.id,
		&row.SourceKey,
		&rootKey,
		&relativePath,
		&assetID,
		&mediaType,
		&row.FailureKind,
		&row.Component,
		&row.Status,
		&row.Attempts,
		&lastError,
		&updatedAt,
	); err != nil {
		return result, fmt.Errorf("scan local failure diagnostic row: %w", err)
	}
	row.RootKey = nullableString(rootKey)
	row.RelativePath = nullableString(relativePath)
	row.AssetID = nullableString(assetID)
	row.MediaType = nullableString(mediaType)
	row.LastError = nullableString(lastError)
	row.UpdatedAt = nullableString(updatedAt)
	return result, nil
}

func nullableString(value sql.NullString) string {
	if !value.Valid {
		return ""
	}
	return value.String
}

func localPhase0DiagnosticReason(locationStatus string, statusReason string) string {
	statusReason = strings.TrimSpace(statusReason)
	if statusReason != "" {
		return statusReason
	}
	switch strings.TrimSpace(locationStatus) {
	case "active":
		return "active"
	case "discovered":
		return "metadata_pending"
	case "missing":
		return "phase0_absent"
	case "permission_blocked":
		return "phase0_read_error"
	case "failed":
		return "failed"
	default:
		return strings.TrimSpace(locationStatus)
	}
}

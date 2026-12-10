// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// SnapshotStore persists and queries immutable daily rows in
// cloud_vulnerability_snapshots.
type SnapshotStore struct {
	DB db.ExecQueryer
}

// NewSnapshotStore builds a SnapshotStore over database.
func NewSnapshotStore(database db.ExecQueryer) *SnapshotStore {
	return &SnapshotStore{DB: database}
}

// InsertSnapshots idempotently inserts date-bucketed vulnerability snapshot
// rows via ON CONFLICT DO NOTHING so historical daily baselines remain
// immutable. Returns the number of newly inserted rows.
func (s *SnapshotStore) InsertSnapshots(ctx context.Context, rows []SnapshotRow) (int64, error) {
	if s == nil || s.DB == nil {
		return 0, fmt.Errorf("snapshot store database is required")
	}
	normalized, err := normalizeSnapshotRows(rows)
	if err != nil {
		return 0, err
	}
	if len(normalized) == 0 {
		return 0, nil
	}
	beginner, ok := s.DB.(db.Beginner)
	if !ok {
		return 0, ErrTransactionRequired
	}

	txCtx := db.WithQuerySummary(ctx, "cloud_vulnerability_snapshots.insert")
	tx, err := beginner.Begin(txCtx)
	if err != nil {
		return 0, fmt.Errorf("begin cloud_vulnerability_snapshots transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	var inserted int64
	for start := 0; start < len(normalized); start += upsertBatchSize {
		end := min(start+upsertBatchSize, len(normalized))
		affected, err := execInsertSnapshotsBatch(txCtx, tx, normalized[start:end])
		if err != nil {
			return 0, err
		}
		inserted += affected
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit cloud_vulnerability_snapshots transaction: %w", err)
	}
	committed = true
	return inserted, nil
}

// ListByDate returns bounded snapshot rows matching filter in deterministic
// primary-key order.
func (s *SnapshotStore) ListByDate(ctx context.Context, filter SnapshotFilter) ([]SnapshotRow, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("snapshot store database is required")
	}
	query, args := buildSnapshotListSQL(filter)
	rows, err := s.DB.QueryContext(db.WithQuerySummary(ctx, "cloud_vulnerability_snapshots.list"), query, args...)
	if err != nil {
		return nil, fmt.Errorf("query cloud_vulnerability_snapshots: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []SnapshotRow
	for rows.Next() {
		var r SnapshotRow
		var fixAvail, exploitAvail sql.NullBool
		var lastScanned sql.NullTime
		if err := rows.Scan(
			&r.ScopeID, &r.SnapshotDate, &r.Provider, &r.SourceService, &r.AccountID,
			&r.Region, &r.ResourceType, &r.ResourceID, &r.CVEID, &r.PackageName,
			&r.FindingKey, &r.InstalledVersion, &r.FixedVersion, &r.ScanStatus, &r.Truncated,
			&r.ResourceActive, &r.SeverityLabel, &fixAvail, &exploitAvail, &r.Platform,
			&r.ImageDigest, &r.GenerationID, &lastScanned, &r.CapturedAt,
		); err != nil {
			return nil, fmt.Errorf("scan cloud_vulnerability_snapshots row: %w", err)
		}
		r.FixAvailable = nullBoolPtr(fixAvail)
		r.ExploitAvailable = nullBoolPtr(exploitAvail)
		r.LastScannedAt = nullTimePtr(lastScanned)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cloud_vulnerability_snapshots rows: %w", err)
	}
	return out, nil
}

// ListDates returns distinct snapshot dates newest-first, bounded by limit.
func (s *SnapshotStore) ListDates(ctx context.Context, scopeIDs []string, accountID string, limit int) ([]time.Time, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("snapshot store database is required")
	}
	var b strings.Builder
	b.WriteString(`SELECT DISTINCT snapshot_date FROM cloud_vulnerability_snapshots WHERE TRUE`)
	var args []any
	if len(scopeIDs) > 0 {
		args = append(args, array.StringArray(scopeIDs))
		fmt.Fprintf(&b, " AND scope_id = ANY($%d::text[])", len(args))
	}
	if acct := strings.TrimSpace(accountID); acct != "" {
		args = append(args, acct)
		fmt.Fprintf(&b, " AND account_id = $%d", len(args))
	}
	args = append(args, clampLimit(limit))
	fmt.Fprintf(&b, " ORDER BY snapshot_date DESC LIMIT $%d", len(args))

	rows, err := s.DB.QueryContext(db.WithQuerySummary(ctx, "cloud_vulnerability_snapshots.list_dates"), b.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("query cloud_vulnerability_snapshots dates: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []time.Time
	for rows.Next() {
		var d time.Time
		if err := rows.Scan(&d); err != nil {
			return nil, fmt.Errorf("scan cloud_vulnerability_snapshots date: %w", err)
		}
		out = append(out, d.UTC())
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cloud_vulnerability_snapshots dates: %w", err)
	}
	return out, nil
}

func buildSnapshotListSQL(f SnapshotFilter) (string, []any) {
	var b strings.Builder
	b.WriteString(`SELECT scope_id, snapshot_date, provider, source_service, account_id,
    region, resource_type, resource_id, cve_id, package_name,
    finding_key, installed_version, fixed_version, scan_status, truncated,
    resource_active, severity_label, fix_available, exploit_available, platform,
    image_digest, generation_id, last_scanned_at, captured_at
FROM cloud_vulnerability_snapshots
WHERE TRUE`)
	var args []any
	if len(f.ScopeIDs) > 0 {
		args = append(args, array.StringArray(f.ScopeIDs))
		fmt.Fprintf(&b, " AND scope_id = ANY($%d::text[])", len(args))
	}
	if !f.SnapshotDate.IsZero() {
		args = append(args, f.SnapshotDate.UTC().Format("2006-01-02"))
		fmt.Fprintf(&b, " AND snapshot_date = $%d::date", len(args))
	}
	appendEqCond(&b, &args, "provider", f.Provider)
	appendEqCond(&b, &args, "source_service", f.SourceService)
	appendEqCond(&b, &args, "account_id", f.AccountID)
	appendEqCond(&b, &args, "region", f.Region)
	appendEqCond(&b, &args, "resource_type", f.ResourceType)
	appendEqCond(&b, &args, "resource_id", f.ResourceID)
	appendPartialEqCond(&b, &args, "cve_id", f.CVEID)
	appendEqCond(&b, &args, "package_name", f.PackageName)
	appendEqCond(&b, &args, "finding_key", f.FindingKey)

	b.WriteString(" ORDER BY snapshot_date DESC, account_id, resource_type, resource_id, cve_id, package_name, finding_key, provider, source_service, region, scope_id")
	args = append(args, clampLimit(f.Limit))
	fmt.Fprintf(&b, " LIMIT $%d", len(args))
	if off := clampOffset(f.Offset); off > 0 {
		args = append(args, off)
		fmt.Fprintf(&b, " OFFSET $%d", len(args))
	}
	return b.String(), args
}

type snapshotKey struct {
	scopeID       string
	dateKey       string
	provider      string
	sourceService string
	accountID     string
	region        string
	resourceType  string
	resourceID    string
	cveID         string
	packageName   string
	findingKey    string
}

func normalizeSnapshotRows(in []SnapshotRow) ([]SnapshotRow, error) {
	byKey := make(map[snapshotKey]SnapshotRow, len(in))
	for i, r := range in {
		r.ScopeID = strings.TrimSpace(r.ScopeID)
		r.Provider = strings.TrimSpace(r.Provider)
		r.SourceService = strings.TrimSpace(r.SourceService)
		r.AccountID = strings.TrimSpace(r.AccountID)
		r.Region = strings.TrimSpace(r.Region)
		r.ResourceType = strings.TrimSpace(r.ResourceType)
		r.ResourceID = strings.TrimSpace(r.ResourceID)
		r.CVEID = strings.TrimSpace(r.CVEID)
		r.PackageName = strings.TrimSpace(r.PackageName)
		r.FindingKey = strings.TrimSpace(r.FindingKey)
		r.ScanStatus = strings.TrimSpace(r.ScanStatus)
		if r.Provider == "" {
			r.Provider = "aws"
		}
		if r.SourceService == "" {
			r.SourceService = "inspector2"
		}
		if r.ScanStatus == "" {
			r.ScanStatus = "UNKNOWN"
		}
		if r.ScopeID == "" || r.SnapshotDate.IsZero() || r.AccountID == "" || r.Region == "" || r.ResourceType == "" || r.ResourceID == "" {
			return nil, fmt.Errorf("snapshot row %d missing required scope_id, snapshot_date, or resource identity", i)
		}
		dateKey := r.SnapshotDate.UTC().Format("2006-01-02")
		key := snapshotKey{
			r.ScopeID, dateKey, r.Provider, r.SourceService, r.AccountID,
			r.Region, r.ResourceType, r.ResourceID, r.CVEID, r.PackageName, r.FindingKey,
		}
		if _, exists := byKey[key]; !exists {
			byKey[key] = r
		}
	}
	out := make([]SnapshotRow, 0, len(byKey))
	for _, r := range byKey {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.ScopeID != b.ScopeID {
			return a.ScopeID < b.ScopeID
		}
		ad, bd := a.SnapshotDate.UTC().Format("2006-01-02"), b.SnapshotDate.UTC().Format("2006-01-02")
		if ad != bd {
			return ad < bd
		}
		if a.Provider != b.Provider {
			return a.Provider < b.Provider
		}
		if a.SourceService != b.SourceService {
			return a.SourceService < b.SourceService
		}
		if a.AccountID != b.AccountID {
			return a.AccountID < b.AccountID
		}
		if a.Region != b.Region {
			return a.Region < b.Region
		}
		if a.ResourceType != b.ResourceType {
			return a.ResourceType < b.ResourceType
		}
		if a.ResourceID != b.ResourceID {
			return a.ResourceID < b.ResourceID
		}
		if a.CVEID != b.CVEID {
			return a.CVEID < b.CVEID
		}
		if a.PackageName != b.PackageName {
			return a.PackageName < b.PackageName
		}
		return a.FindingKey < b.FindingKey
	})
	return out, nil
}

func execInsertSnapshotsBatch(ctx context.Context, tx db.Transaction, batch []SnapshotRow) (int64, error) {
	n := len(batch)
	scopeIDs := make([]string, n)
	dates := make([]string, n)
	providers := make([]string, n)
	sourceServices := make([]string, n)
	accountIDs := make([]string, n)
	regions := make([]string, n)
	resourceTypes := make([]string, n)
	resourceIDs := make([]string, n)
	cveIDs := make([]string, n)
	packageNames := make([]string, n)
	findingKeys := make([]string, n)
	installedVersions := make([]string, n)
	fixedVersions := make([]string, n)
	scanStatuses := make([]string, n)
	truncated := make([]string, n)
	resourceActives := make([]string, n)
	severityLabels := make([]string, n)
	fixAvails := make([]string, n)
	exploitAvails := make([]string, n)
	platforms := make([]string, n)
	imageDigests := make([]string, n)
	generationIDs := make([]string, n)
	lastScannedAt := make([]string, n)

	for i, r := range batch {
		scopeIDs[i] = r.ScopeID
		dates[i] = r.SnapshotDate.UTC().Format("2006-01-02")
		providers[i] = r.Provider
		sourceServices[i] = r.SourceService
		accountIDs[i] = r.AccountID
		regions[i] = r.Region
		resourceTypes[i] = r.ResourceType
		resourceIDs[i] = r.ResourceID
		cveIDs[i] = r.CVEID
		packageNames[i] = r.PackageName
		findingKeys[i] = r.FindingKey
		installedVersions[i] = r.InstalledVersion
		fixedVersions[i] = r.FixedVersion
		scanStatuses[i] = r.ScanStatus
		truncated[i] = strconv.FormatBool(r.Truncated)
		resourceActives[i] = strconv.FormatBool(r.ResourceActive)
		severityLabels[i] = r.SeverityLabel
		fixAvails[i] = nullableBoolString(r.FixAvailable)
		exploitAvails[i] = nullableBoolString(r.ExploitAvailable)
		platforms[i] = r.Platform
		imageDigests[i] = r.ImageDigest
		generationIDs[i] = r.GenerationID
		lastScannedAt[i] = nullableTimeString(r.LastScannedAt)
	}

	res, err := tx.ExecContext(ctx, insertSnapshotsSQL,
		array.StringArray(scopeIDs), array.StringArray(dates), array.StringArray(providers),
		array.StringArray(sourceServices), array.StringArray(accountIDs), array.StringArray(regions),
		array.StringArray(resourceTypes), array.StringArray(resourceIDs), array.StringArray(cveIDs),
		array.StringArray(packageNames), array.StringArray(findingKeys), array.StringArray(installedVersions),
		array.StringArray(fixedVersions), array.StringArray(scanStatuses), array.StringArray(truncated),
		array.StringArray(resourceActives), array.StringArray(severityLabels), array.StringArray(fixAvails),
		array.StringArray(exploitAvails), array.StringArray(platforms), array.StringArray(imageDigests),
		array.StringArray(generationIDs), array.StringArray(lastScannedAt),
	)
	if err != nil {
		return 0, fmt.Errorf("insert cloud_vulnerability_snapshots batch (%d rows): %w", n, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read cloud_vulnerability_snapshots insert row count: %w", err)
	}
	return affected, nil
}

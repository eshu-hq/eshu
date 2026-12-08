// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Reader reads active-generation DNS records from dns_records_current.
type Reader struct {
	DB db.Queryer
}

// NewReader constructs a Reader backed by a guarded read queryer.
func NewReader(queryer db.Queryer) *Reader {
	return &Reader{DB: queryer}
}

// ReadDNSRecords executes a filtered, deterministic, keyset-paginated active
// read over dns_records_current. Scoped callers with empty grants receive an
// empty Page without executing any SQL query.
func (r *Reader) ReadDNSRecords(ctx context.Context, filter Filter) (Page, error) {
	normalized, cursor, err := normalizeFilter(filter)
	if err != nil {
		return Page{}, err
	}
	if !normalized.AllScopes && len(normalized.AllowedScopeIDs) == 0 && len(normalized.AllowedRepoIDs) == 0 {
		return Page{
			Records: []Record{},
			Limit:   normalized.Limit,
		}, nil
	}
	if r == nil || r.DB == nil {
		return Page{}, fmt.Errorf("clouddns: read database is required")
	}

	query, args := buildReadDNSRecordsSQL(normalized, cursor)
	queryCtx := db.WithQuerySummary(ctx, "clouddns.read_dns_records")
	rows, err := r.DB.QueryContext(queryCtx, query, args...)
	if err != nil {
		return Page{}, fmt.Errorf("read dns_records_current: %w", err)
	}
	defer func() { _ = rows.Close() }()

	results := make([]Record, 0, min(normalized.Limit+1, 64))
	for rows.Next() {
		var rec Record
		var ttl sql.NullInt64
		var targets array.StringArray
		if err := rows.Scan(
			&rec.RecordUID,
			&rec.Provider,
			&rec.ScopeID,
			&rec.GenerationID,
			&rec.AccountID,
			&rec.Region,
			&rec.HostedZoneID,
			&rec.HostedZoneName,
			&rec.RecordName,
			&rec.NormalizedRecordName,
			&rec.RecordType,
			&ttl,
			&targets,
			&rec.AliasTargetDNSName,
			&rec.AliasTargetHostedZoneID,
			&rec.TargetCloudResourceUID,
			&rec.ZoneCloudResourceUID,
			&rec.IsFingerprinted,
			&rec.OwningRepoID,
			&rec.UpdatedAt,
		); err != nil {
			return Page{}, fmt.Errorf("scan dns_records_current row: %w", err)
		}
		if ttl.Valid {
			v := ttl.Int64
			rec.TTL = &v
		}
		if targets == nil {
			rec.Targets = []string{}
		} else {
			rec.Targets = []string(targets)
		}
		results = append(results, rec)
	}
	if err := rows.Err(); err != nil {
		return Page{}, fmt.Errorf("iterate dns_records_current rows: %w", err)
	}

	truncated := len(results) > normalized.Limit
	if truncated {
		results = results[:normalized.Limit]
	}

	nextCursor := ""
	if truncated && len(results) > 0 {
		last := results[len(results)-1]
		encoded, err := Cursor{
			NormalizedRecordName: last.NormalizedRecordName,
			RecordType:           last.RecordType,
			HostedZoneID:         last.HostedZoneID,
			RecordUID:            last.RecordUID,
		}.Encode()
		if err != nil {
			return Page{}, err
		}
		nextCursor = encoded
	}

	return Page{
		Records:    results,
		Count:      len(results),
		Limit:      normalized.Limit,
		Truncated:  truncated,
		NextCursor: nextCursor,
	}, nil
}

func normalizeFilter(filter Filter) (Filter, *Cursor, error) {
	out := filter
	out.Provider = strings.ToLower(strings.TrimSpace(filter.Provider))
	if out.Provider != "" && !IsValidProvider(out.Provider) {
		return Filter{}, nil, fmt.Errorf("%w: unsupported provider %q", ErrInvalidFilter, filter.Provider)
	}
	out.AccountID = strings.TrimSpace(filter.AccountID)
	if out.Provider == "azure" && out.AccountID != "" {
		out.AccountID = strings.ToLower(out.AccountID)
	}
	out.HostedZoneID = strings.TrimSpace(filter.HostedZoneID)
	out.HostedZoneName = strings.TrimSpace(filter.HostedZoneName)
	out.RecordName = strings.TrimSpace(filter.RecordName)
	out.RecordType = strings.ToUpper(strings.TrimSpace(filter.RecordType))
	out.Target = strings.TrimSpace(filter.Target)
	out.OwningRepoID = strings.TrimSpace(filter.OwningRepoID)
	out.Cursor = strings.TrimSpace(filter.Cursor)

	if out.Limit <= 0 {
		out.Limit = DefaultLimit
	} else if out.Limit > MaxLimit {
		out.Limit = MaxLimit
	}

	var parsedCursor *Cursor
	if out.Cursor != "" {
		c, err := DecodeCursor(out.Cursor)
		if err != nil {
			return Filter{}, nil, err
		}
		parsedCursor = &c
	}

	out.AllowedScopeIDs = uniqueNonEmpty(trimNonEmptySlice(filter.AllowedScopeIDs)...)
	out.AllowedRepoIDs = uniqueNonEmpty(trimNonEmptySlice(filter.AllowedRepoIDs)...)
	return out, parsedCursor, nil
}

func trimNonEmptySlice(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func uniqueNonEmpty(values ...string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func buildReadDNSRecordsSQL(filter Filter, cursor *Cursor) (string, []any) {
	var b strings.Builder
	args := make([]any, 0, 14)
	addArg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}

	// OFFSET 0 keeps active-generation verification as a per-candidate correlated
	// semi-join probe instead of letting PostgreSQL flatten (s JOIN g) into a
	// HashAggregate outer loop that scans dns_records_current_pkey across all
	// scopes on filtered or keyset-paginated reads.
	b.WriteString(`SELECT
    r.record_uid,
    r.provider,
    r.scope_id,
    r.generation_id,
    r.account_id,
    r.region,
    r.hosted_zone_id,
    r.hosted_zone_name,
    r.record_name,
    r.normalized_record_name,
    r.record_type,
    r.ttl,
    r.targets,
    r.alias_target_dns_name,
    r.alias_target_hosted_zone_id,
    r.target_cloud_resource_uid,
    r.zone_cloud_resource_uid,
    r.is_fingerprinted,
    r.owning_repo_id,
    r.updated_at
FROM dns_records_current r
WHERE EXISTS (
    SELECT 1
    FROM ingestion_scopes s
    INNER JOIN scope_generations g
        ON g.scope_id = s.scope_id
       AND g.generation_id = s.active_generation_id
       AND g.status = 'active'
    WHERE s.scope_id = r.scope_id
      AND s.status = 'active'
      AND s.active_generation_id = r.generation_id
    OFFSET 0
)`)

	if !filter.AllScopes {
		switch {
		case len(filter.AllowedScopeIDs) > 0 && len(filter.AllowedRepoIDs) > 0:
			sp := addArg(array.StringArray(filter.AllowedScopeIDs))
			rp := addArg(array.StringArray(filter.AllowedRepoIDs))
			fmt.Fprintf(&b, "\n  AND (r.scope_id = ANY(%s::text[]) OR (r.owning_repo_id <> '' AND r.owning_repo_id = ANY(%s::text[])))", sp, rp)
		case len(filter.AllowedScopeIDs) == 1:
			// Emit scalar equality so PostgreSQL matches the leading scope_id
			// prefix of dns_records_current_scope_keyset_idx for keyset order
			// without an in-memory Sort or BitmapAnd scan.
			sp := addArg(filter.AllowedScopeIDs[0])
			fmt.Fprintf(&b, "\n  AND r.scope_id = %s", sp)
		case len(filter.AllowedScopeIDs) > 1:
			sp := addArg(array.StringArray(filter.AllowedScopeIDs))
			fmt.Fprintf(&b, "\n  AND r.scope_id = ANY(%s::text[])", sp)
		case len(filter.AllowedRepoIDs) > 0:
			rp := addArg(array.StringArray(filter.AllowedRepoIDs))
			fmt.Fprintf(&b, "\n  AND (r.owning_repo_id <> '' AND r.owning_repo_id = ANY(%s::text[]))", rp)
		}
	}

	if filter.Provider != "" {
		p := addArg(filter.Provider)
		fmt.Fprintf(&b, "\n  AND r.provider = %s", p)
	}
	if filter.AccountID != "" {
		p := addArg(filter.AccountID)
		if filter.Provider != "" {
			fmt.Fprintf(&b, "\n  AND r.account_id = %s", p)
		} else {
			lp := addArg(strings.ToLower(filter.AccountID))
			fmt.Fprintf(&b, "\n  AND (r.account_id = %s OR (r.provider = 'azure' AND r.account_id = %s))", p, lp)
		}
	}
	if filter.HostedZoneID != "" {
		p := addArg(filter.HostedZoneID)
		fmt.Fprintf(&b, "\n  AND r.hosted_zone_id = %s", p)
	}
	if filter.HostedZoneName != "" {
		p := addArg(NormalizeDNSName(filter.HostedZoneName))
		fmt.Fprintf(&b, "\n  AND lower(trim(trailing '.' from r.hosted_zone_name)) = %s", p)
	}
	if filter.RecordName != "" {
		rawP := addArg(filter.RecordName)
		normP := addArg(NormalizeDNSName(filter.RecordName))
		fmt.Fprintf(&b, "\n  AND (r.normalized_record_name = %s OR r.record_name = %s)", normP, rawP)
	}
	if filter.RecordType != "" {
		p := addArg(filter.RecordType)
		fmt.Fprintf(&b, "\n  AND r.record_type = %s", p)
	}
	if filter.Target != "" {
		rawP := addArg(filter.Target)
		normTarget := NormalizeDNSName(filter.Target)
		normP := addArg(normTarget)
		candidates := uniqueNonEmpty(filter.Target, normTarget)
		if normTarget != "" && !strings.HasSuffix(normTarget, ".") {
			candidates = uniqueNonEmpty(append(candidates, normTarget+".")...)
		}
		arrP := addArg(array.StringArray(candidates))
		fmt.Fprintf(
			&b,
			"\n  AND (r.targets && %s::text[] OR (r.target_cloud_resource_uid <> '' AND r.target_cloud_resource_uid = %s) OR (r.alias_target_dns_name <> '' AND lower(trim(trailing '.' from r.alias_target_dns_name)) = %s))",
			arrP, rawP, normP,
		)
	}
	if filter.OwningRepoID != "" {
		p := addArg(filter.OwningRepoID)
		fmt.Fprintf(&b, "\n  AND (r.owning_repo_id <> '' AND r.owning_repo_id = %s)", p)
	}
	if cursor != nil {
		c1 := addArg(cursor.NormalizedRecordName)
		c2 := addArg(cursor.RecordType)
		c3 := addArg(cursor.HostedZoneID)
		c4 := addArg(cursor.RecordUID)
		fmt.Fprintf(
			&b,
			"\n  AND (r.normalized_record_name, r.record_type, r.hosted_zone_id, r.record_uid) > (%s, %s, %s, %s)",
			c1, c2, c3, c4,
		)
	}

	limitP := addArg(filter.Limit + 1)
	fmt.Fprintf(
		&b,
		"\nORDER BY r.normalized_record_name ASC, r.record_type ASC, r.hosted_zone_id ASC, r.record_uid ASC\nLIMIT %s",
		limitP,
	)
	return b.String(), args
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// readOnlyDB wraps a db.Queryer as a read-only db.ExecQueryer whose ExecContext
// fails closed with ErrTransactionRequired and which never implements
// db.Beginner.
type readOnlyDB struct {
	db.Queryer
}

func (readOnlyDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, ErrTransactionRequired
}

// NewPostureReader builds a read-only PostureStore over queryer, returning nil
// when queryer is nil so handlers fail closed with 503.
func NewPostureReader(queryer db.Queryer) *PostureStore {
	if queryer == nil {
		return nil
	}
	return NewPostureStore(readOnlyDB{Queryer: queryer})
}

// NewSnapshotReader builds a read-only SnapshotStore over queryer, returning nil
// when queryer is nil.
func NewSnapshotReader(queryer db.Queryer) *SnapshotStore {
	if queryer == nil {
		return nil
	}
	return NewSnapshotStore(readOnlyDB{Queryer: queryer})
}

// NewFindingReader builds a read-only FindingStore over queryer, returning nil
// when queryer is nil.
func NewFindingReader(queryer db.Queryer) *FindingStore {
	if queryer == nil {
		return nil
	}
	return NewFindingStore(readOnlyDB{Queryer: queryer})
}

// NewTrustedAdvisorReader builds a read-only TrustedAdvisorStore over queryer,
// returning nil when queryer is nil.
func NewTrustedAdvisorReader(queryer db.Queryer) *TrustedAdvisorStore {
	if queryer == nil {
		return nil
	}
	return NewTrustedAdvisorStore(readOnlyDB{Queryer: queryer})
}

// NewAccountMetadataReader builds a read-only AccountMetadataStore over
// queryer, returning nil when queryer is nil.
func NewAccountMetadataReader(queryer db.Queryer) *AccountMetadataStore {
	if queryer == nil {
		return nil
	}
	return NewAccountMetadataStore(readOnlyDB{Queryer: queryer})
}

// PostureTotals summarizes fleet compute vulnerability posture across matching
// cloud_vulnerability_posture_current rows.
type PostureTotals struct {
	TotalResources                 int64 `json:"total_resources"`
	EOLResources                   int64 `json:"eol_resources"`
	WithPublicExploit              int64 `json:"with_public_exploit"`
	WithFixAvailable               int64 `json:"with_fix_available"`
	CriticalCount                  int64 `json:"critical_count"`
	HighCount                      int64 `json:"high_count"`
	MediumCount                    int64 `json:"medium_count"`
	LowCount                       int64 `json:"low_count"`
	InformationalCount             int64 `json:"informational_count"`
	TotalFindingsCount             int64 `json:"total_findings_count"`
	PublicExploitCount             int64 `json:"public_exploit_count"`
	CriticalWithExploitAndFixCount int64 `json:"critical_with_exploit_and_fix_count"`
	FixOSUpdate                    int64 `json:"fix_os_update"`
	FixKernelReboot                int64 `json:"fix_kernel_reboot"`
	FixAppDep                      int64 `json:"fix_app_dep"`
	NoFixYet                       int64 `json:"no_fix_yet"`
}

// PostureRollupGroup is one grouped breakdown bucket returned by PostureStore.Rollup.
type PostureRollupGroup struct {
	Key                    string `json:"key"`
	ResourceCount          int64  `json:"resource_count"`
	EOLResourceCount       int64  `json:"eol_resource_count"`
	WithPublicExploitCount int64  `json:"with_public_exploit_count"`
	WithFixAvailableCount  int64  `json:"with_fix_available_count"`
	CriticalCount          int64  `json:"critical_count"`
	HighCount              int64  `json:"high_count"`
	MediumCount            int64  `json:"medium_count"`
	LowCount               int64  `json:"low_count"`
	TotalFindingsCount     int64  `json:"total_findings_count"`
	PublicExploitCount     int64  `json:"public_exploit_count"`
	FixOSUpdate            int64  `json:"fix_os_update"`
	FixKernelReboot        int64  `json:"fix_kernel_reboot"`
	FixAppDep              int64  `json:"fix_app_dep"`
	NoFixYet               int64  `json:"no_fix_yet"`
}

// Count returns aggregate fleet posture totals matching filter.
func (s *PostureStore) Count(ctx context.Context, filter PostureFilter) (PostureTotals, error) {
	if s == nil || s.DB == nil {
		return PostureTotals{}, fmt.Errorf("posture store database is required")
	}
	query, args := buildPostureCountSQL(filter)
	rows, err := s.DB.QueryContext(db.WithQuerySummary(ctx, "cloud_vulnerability_posture.count"), query, args...)
	if err != nil {
		return PostureTotals{}, fmt.Errorf("count cloud_vulnerability_posture_current: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return PostureTotals{}, fmt.Errorf("iterate cloud_vulnerability_posture_current count: %w", err)
		}
		return PostureTotals{}, nil
	}
	var out PostureTotals
	if err := rows.Scan(
		&out.TotalResources, &out.EOLResources, &out.WithPublicExploit, &out.WithFixAvailable,
		&out.CriticalCount, &out.HighCount, &out.MediumCount, &out.LowCount, &out.InformationalCount,
		&out.TotalFindingsCount, &out.PublicExploitCount, &out.CriticalWithExploitAndFixCount,
		&out.FixOSUpdate, &out.FixKernelReboot, &out.FixAppDep, &out.NoFixYet,
	); err != nil {
		return PostureTotals{}, fmt.Errorf("scan cloud_vulnerability_posture_current count: %w", err)
	}
	if err := rows.Err(); err != nil {
		return PostureTotals{}, fmt.Errorf("iterate cloud_vulnerability_posture_current count: %w", err)
	}
	return out, nil
}

// Rollup returns bounded grouped posture counts for groupBy in
// platform|account_id|env|resource_type|exposure_tier|eol_status in
// deterministic order.
func (s *PostureStore) Rollup(ctx context.Context, filter PostureFilter, groupBy string, limit int) ([]PostureRollupGroup, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("posture store database is required")
	}
	query, args, err := buildPostureRollupSQL(filter, groupBy, limit)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(db.WithQuerySummary(ctx, "cloud_vulnerability_posture.rollup"), query, args...)
	if err != nil {
		return nil, fmt.Errorf("rollup cloud_vulnerability_posture_current: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []PostureRollupGroup
	for rows.Next() {
		var g PostureRollupGroup
		if err := rows.Scan(
			&g.Key, &g.ResourceCount, &g.EOLResourceCount, &g.WithPublicExploitCount, &g.WithFixAvailableCount,
			&g.CriticalCount, &g.HighCount, &g.MediumCount, &g.LowCount, &g.TotalFindingsCount,
			&g.PublicExploitCount, &g.FixOSUpdate, &g.FixKernelReboot, &g.FixAppDep, &g.NoFixYet,
		); err != nil {
			return nil, fmt.Errorf("scan cloud_vulnerability_posture_current rollup row: %w", err)
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cloud_vulnerability_posture_current rollup rows: %w", err)
	}
	return out, nil
}

func buildPostureCountSQL(f PostureFilter) (string, []any) {
	joinEnv := strings.TrimSpace(f.Environment) != ""
	p := ""
	if joinEnv {
		p = "p."
	}
	var b strings.Builder
	fmt.Fprintf(&b, `SELECT
    COUNT(*)::bigint,
    COALESCE(SUM(CASE WHEN UPPER(%seol_status) IN ('EOL', 'END_OF_LIFE', 'EXPIRED', 'UNSUPPORTED') THEN 1 ELSE 0 END), 0)::bigint,
    COALESCE(SUM(CASE WHEN %spublic_exploit_count > 0 THEN 1 ELSE 0 END), 0)::bigint,
    COALESCE(SUM(CASE WHEN (%sfix_os_update + %sfix_kernel_reboot + %sfix_app_dep) > 0 THEN 1 ELSE 0 END), 0)::bigint,
    COALESCE(SUM(%scritical_count), 0)::bigint,
    COALESCE(SUM(%shigh_count), 0)::bigint,
    COALESCE(SUM(%smedium_count), 0)::bigint,
    COALESCE(SUM(%slow_count), 0)::bigint,
    COALESCE(SUM(%sinformational_count), 0)::bigint,
    COALESCE(SUM(%stotal_findings_count), 0)::bigint,
    COALESCE(SUM(%spublic_exploit_count), 0)::bigint,
    COALESCE(SUM(%scritical_with_exploit_and_fix_count), 0)::bigint,
    COALESCE(SUM(%sfix_os_update), 0)::bigint,
    COALESCE(SUM(%sfix_kernel_reboot), 0)::bigint,
    COALESCE(SUM(%sfix_app_dep), 0)::bigint,
    COALESCE(SUM(%sno_fix_yet), 0)::bigint`,
		p, p, p, p, p, p, p, p, p, p, p, p, p, p, p, p, p)
	args := appendPostureFromAndWhere(&b, f, joinEnv)
	return b.String(), args
}

func buildPostureRollupSQL(f PostureFilter, groupBy string, limit int) (string, []any, error) {
	dim := strings.ToLower(strings.TrimSpace(groupBy))
	joinEnv := dim == "env" || strings.TrimSpace(f.Environment) != ""
	p := ""
	if joinEnv {
		p = "p."
	}
	var groupExpr string
	switch dim {
	case "platform":
		groupExpr = fmt.Sprintf("COALESCE(NULLIF(%splatform, ''), 'UNKNOWN')", p)
	case "account_id":
		groupExpr = fmt.Sprintf("COALESCE(NULLIF(%saccount_id, ''), 'UNKNOWN')", p)
	case "env":
		groupExpr = "COALESCE(acct_env.environment, 'UNKNOWN')"
	case "resource_type":
		groupExpr = fmt.Sprintf("COALESCE(NULLIF(%sresource_type, ''), 'UNKNOWN')", p)
	case "exposure_tier":
		groupExpr = fmt.Sprintf("COALESCE(NULLIF(%sexposure_tier, ''), 'UNKNOWN')", p)
	case "eol_status":
		groupExpr = fmt.Sprintf("COALESCE(NULLIF(%seol_status, ''), 'UNKNOWN')", p)
	default:
		return "", nil, fmt.Errorf("unsupported compute posture group_by %q", groupBy)
	}

	var b strings.Builder
	fmt.Fprintf(&b, `SELECT
    %s AS group_key,
    COUNT(*)::bigint AS resource_count,
    COALESCE(SUM(CASE WHEN UPPER(%seol_status) IN ('EOL', 'END_OF_LIFE', 'EXPIRED', 'UNSUPPORTED') THEN 1 ELSE 0 END), 0)::bigint,
    COALESCE(SUM(CASE WHEN %spublic_exploit_count > 0 THEN 1 ELSE 0 END), 0)::bigint,
    COALESCE(SUM(CASE WHEN (%sfix_os_update + %sfix_kernel_reboot + %sfix_app_dep) > 0 THEN 1 ELSE 0 END), 0)::bigint,
    COALESCE(SUM(%scritical_count), 0)::bigint AS critical_count,
    COALESCE(SUM(%shigh_count), 0)::bigint AS high_count,
    COALESCE(SUM(%smedium_count), 0)::bigint,
    COALESCE(SUM(%slow_count), 0)::bigint,
    COALESCE(SUM(%stotal_findings_count), 0)::bigint,
    COALESCE(SUM(%spublic_exploit_count), 0)::bigint,
    COALESCE(SUM(%sfix_os_update), 0)::bigint,
    COALESCE(SUM(%sfix_kernel_reboot), 0)::bigint,
    COALESCE(SUM(%sfix_app_dep), 0)::bigint,
    COALESCE(SUM(%sno_fix_yet), 0)::bigint`,
		groupExpr, p, p, p, p, p, p, p, p, p, p, p, p, p, p, p)
	args := appendPostureFromAndWhere(&b, f, joinEnv)
	b.WriteString(" GROUP BY 1 ORDER BY resource_count DESC, critical_count DESC, high_count DESC, group_key ASC")
	args = append(args, clampLimit(limit))
	fmt.Fprintf(&b, " LIMIT $%d", len(args))
	if f.Offset > 0 {
		args = append(args, f.Offset)
		fmt.Fprintf(&b, " OFFSET $%d", len(args))
	}
	return b.String(), args, nil
}

func appendPostureFromAndWhere(b *strings.Builder, f PostureFilter, joinEnv bool) []any {
	var args []any
	col := func(name string) string {
		if joinEnv {
			return "p." + name
		}
		return name
	}
	scopeParamIdx := 0
	if len(f.ScopeIDs) > 0 {
		args = append(args, array.StringArray(f.ScopeIDs))
		scopeParamIdx = len(args)
	}
	if joinEnv {
		b.WriteString("\nFROM cloud_vulnerability_posture_current AS p\nLEFT JOIN LATERAL (\n    SELECT cam.environment\n    FROM cloud_account_metadata_current AS cam\n    WHERE cam.provider = p.provider\n      AND cam.account_id = p.account_id")
		if scopeParamIdx > 0 {
			fmt.Fprintf(b, "\n      AND cam.scope_id = ANY($%d::text[])", scopeParamIdx)
		}
		b.WriteString("\n    ORDER BY cam.observed_at DESC, cam.fencing_token DESC, cam.generation_id COLLATE \"C\" DESC, cam.scope_id ASC\n    LIMIT 1\n) AS acct_env ON TRUE\nWHERE TRUE")
	} else {
		b.WriteString("\nFROM cloud_vulnerability_posture_current\nWHERE TRUE")
	}
	if scopeParamIdx > 0 {
		fmt.Fprintf(b, " AND %s = ANY($%d::text[])", col("scope_id"), scopeParamIdx)
	}
	appendEqCond(b, &args, col("account_id"), f.AccountID)
	if env := normalizeEnvFilter(f.Environment); env != "" {
		args = append(args, env)
		fmt.Fprintf(b, " AND COALESCE(acct_env.environment, 'UNKNOWN') = $%d", len(args))
	}
	appendEqCond(b, &args, col("region"), f.Region)
	appendEqCond(b, &args, col("resource_type"), f.ResourceType)
	appendPartialEqCond(b, &args, col("platform"), f.Platform)
	if f.EOLOnly {
		fmt.Fprintf(b, " AND UPPER(%s) IN ('EOL', 'END_OF_LIFE', 'EXPIRED', 'UNSUPPORTED')", col("eol_status"))
	}
	appendPartialEqCond(b, &args, col("image_digest"), f.ImageDigest)
	appendPartialEqCond(b, &args, col("exposure_tier"), f.ExposureTier)
	if f.HasPublicExploit != nil {
		if *f.HasPublicExploit {
			fmt.Fprintf(b, " AND %s > 0", col("public_exploit_count"))
		} else {
			fmt.Fprintf(b, " AND %s = 0", col("public_exploit_count"))
		}
	}
	if f.FixAvailable != nil {
		fixSum := fmt.Sprintf("(%s + %s + %s)", col("fix_os_update"), col("fix_kernel_reboot"), col("fix_app_dep"))
		if *f.FixAvailable {
			fmt.Fprintf(b, " AND %s > 0", fixSum)
		} else {
			fmt.Fprintf(b, " AND %s = 0", fixSum)
		}
	}
	appendEqCond(b, &args, col("scan_status"), f.ScanStatus)
	return args
}

func normalizeEnvFilter(raw string) string {
	trimmed := strings.ToUpper(strings.TrimSpace(raw))
	switch trimmed {
	case "PROD", "PRODUCTION":
		return AccountEnvProd
	case "NON-PROD", "NONPROD", "NON_PROD":
		return AccountEnvNonProd
	case "UNKNOWN":
		return AccountEnvUnknown
	default:
		return trimmed
	}
}

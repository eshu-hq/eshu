// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rollup

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func scanMaterializedRow(rows db.Rows) (MaterializedRow, error) {
	var (
		row       MaterializedRow
		sev       sql.NullString
		cve       sql.NullString
		ghsa      sql.NullString
		pub       sql.NullString
		sources   array.StringArray
		ecos      array.StringArray
		pkgs      array.StringArray
		pkgTokens array.StringArray
		scopeIDs  array.StringArray
	)
	if err := rows.Scan(
		&row.AdvisoryKey,
		&row.CVSSScore,
		&sev,
		&cve,
		&ghsa,
		&pub,
		&sources,
		&ecos,
		&pkgs,
		&row.KEV,
		&pkgTokens,
		&scopeIDs,
	); err != nil {
		return MaterializedRow{}, err
	}
	row.SeverityLabel = nullStringPtr(sev)
	row.CVEID = nullStringPtr(cve)
	row.GHSAID = nullStringPtr(ghsa)
	row.PublishedAt = nullStringPtr(pub)
	row.Sources = nonNilSlice(sources)
	row.Ecosystems = nonNilSlice(ecos)
	row.PackageIDs = nonNilSlice(pkgs)
	row.PackageTokens = nonNilSlice(pkgTokens)
	row.ScopeIDs = nonNilSlice(scopeIDs)
	return row, nil
}

func upsertSurvivingBatchTx(ctx context.Context, tx db.Transaction, rows []MaterializedRow) (int64, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	payloads := make([]rollupUpsertPayload, len(rows))
	survivingKeys := make([]string, len(rows))
	var (
		pkgKeys   []string
		pkgTokens []string
		scopeIDs  []string
		scopeKeys []string
	)
	for i, r := range rows {
		payloads[i] = rollupUpsertPayload{
			AdvisoryKey:   r.AdvisoryKey,
			CVSSScore:     r.CVSSScore,
			SeverityLabel: r.SeverityLabel,
			CVEID:         r.CVEID,
			GHSAID:        r.GHSAID,
			PublishedAt:   r.PublishedAt,
			Sources:       nonNilSlice(r.Sources),
			Ecosystems:    nonNilSlice(r.Ecosystems),
			PackageIDs:    nonNilSlice(r.PackageIDs),
			KEV:           r.KEV,
		}
		survivingKeys[i] = r.AdvisoryKey
		for _, tok := range r.PackageTokens {
			pkgKeys = append(pkgKeys, r.AdvisoryKey)
			pkgTokens = append(pkgTokens, tok)
		}
		for _, sc := range r.ScopeIDs {
			scopeIDs = append(scopeIDs, sc)
			scopeKeys = append(scopeKeys, r.AdvisoryKey)
		}
	}
	rawJSON, err := json.Marshal(payloads)
	if err != nil {
		return 0, fmt.Errorf("marshal rollup batch payload: %w", err)
	}
	res, err := tx.ExecContext(ctx, UpsertRollupBatchSQL, string(rawJSON))
	if err != nil {
		return 0, fmt.Errorf("upsert advisory_catalog_rollup batch: %w", err)
	}
	upserted, _ := res.RowsAffected()

	if _, err := tx.ExecContext(
		ctx,
		DeleteStalePackagesSQL,
		nonNilStringArray(survivingKeys),
		nonNilStringArray(pkgKeys),
		nonNilStringArray(pkgTokens),
	); err != nil {
		return 0, fmt.Errorf("delete stale advisory_catalog_rollup_packages: %w", err)
	}
	if len(pkgKeys) > 0 {
		if _, err := tx.ExecContext(
			ctx,
			InsertPackagesSQL,
			nonNilStringArray(pkgKeys),
			nonNilStringArray(pkgTokens),
		); err != nil {
			return 0, fmt.Errorf("insert advisory_catalog_rollup_packages: %w", err)
		}
	}

	if _, err := tx.ExecContext(
		ctx,
		DeleteStaleScopeKeysSQL,
		nonNilStringArray(survivingKeys),
		nonNilStringArray(scopeIDs),
		nonNilStringArray(scopeKeys),
	); err != nil {
		return 0, fmt.Errorf("delete stale advisory_catalog_rollup_scope_keys: %w", err)
	}
	if len(scopeIDs) > 0 {
		if _, err := tx.ExecContext(
			ctx,
			InsertScopeKeysSQL,
			nonNilStringArray(scopeIDs),
			nonNilStringArray(scopeKeys),
		); err != nil {
			return 0, fmt.Errorf("insert advisory_catalog_rollup_scope_keys: %w", err)
		}
	}
	return upserted, nil
}

func nullStringPtr(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	s := v.String
	return &s
}

func nonNilSlice(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func nonNilStringArray(in []string) array.StringArray {
	if len(in) == 0 {
		return array.StringArray{}
	}
	return array.StringArray(in)
}

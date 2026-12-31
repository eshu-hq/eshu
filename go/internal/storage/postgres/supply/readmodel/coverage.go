// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

var scanningAlertCoverageSpec = tableSpec{
	table: TableSecurityScanningAlertCoverage,
	keys:  []string{"scope_id", "alert_kind", "provider"},
	columns: []column{
		{"scope_id", colText},
		{"alert_kind", colText},
		{"provider", colText},
		{"generation_id", colText},
		{"fencing_token", colBigint},
		{"coverage_state", colText},
		{"truncated", colBool},
		{"pages_fetched", colNullBigint},
		{"state_filter", colText},
		{"incomplete_reasons", colTextArray},
		{"source_freshness", colText},
		{"observed_at", colTimestamp},
	},
}

// normalizeScanningAlertCoverage validates and deduplicates coverage entries
// by (alert_kind, provider), keeping the fencing winner, and sorts them for
// a stable row-lock order. An entry whose state is set must name the closed
// complete/incomplete vocabulary; an unstamped ("") entry is valid, persists
// nothing, and never sweeps.
func normalizeScanningAlertCoverage(in []ScanningAlertCoverage, generationID string) ([]ScanningAlertCoverage, error) {
	byKey := make(map[string]ScanningAlertCoverage, len(in))
	for _, c := range in {
		c.AlertKind = strings.TrimSpace(c.AlertKind)
		c.Provider = strings.TrimSpace(c.Provider)
		c.State = strings.TrimSpace(c.State)
		switch c.AlertKind {
		case AlertKindCodeScanning, AlertKindSecretScanning:
		default:
			return nil, fmt.Errorf("%s alert_kind %q is not %q or %q", TableSecurityScanningAlertCoverage, c.AlertKind, AlertKindCodeScanning, AlertKindSecretScanning)
		}
		switch c.State {
		case "", CoverageStateComplete, CoverageStateIncomplete:
		default:
			return nil, fmt.Errorf("%s coverage_state %q is not %q or %q", TableSecurityScanningAlertCoverage, c.State, CoverageStateComplete, CoverageStateIncomplete)
		}
		if err := requireFence(TableSecurityScanningAlertCoverage, c.AlertKind+"/"+c.Provider, c.Fence); err != nil {
			return nil, err
		}
		c.Fence = c.OrGeneration(generationID)
		reasons := make([]string, 0, len(c.IncompleteReasons))
		for _, r := range c.IncompleteReasons {
			if r = strings.TrimSpace(r); r != "" {
				reasons = append(reasons, r)
			}
		}
		c.IncompleteReasons = reasons
		k := c.AlertKind + "\x00" + c.Provider
		if existing, ok := byKey[k]; ok && !fenceNewerOrEqual(c.Fence, existing.Fence) {
			continue
		}
		byKey[k] = c
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]ScanningAlertCoverage, 0, len(keys))
	for _, k := range keys {
		out = append(out, byKey[k])
	}
	return out, nil
}

// persistScanningAlertCoverage upserts the stamped coverage rows under the
// generation-aware fencing guard shared with every read-model table, so a
// late retry never regresses a newer generation's verdict. Unstamped
// entries write nothing.
func persistScanningAlertCoverage(ctx context.Context, tx db.ExecQueryer, write ScanningAlertWrite, coverage []ScanningAlertCoverage) (int64, error) {
	rows := make([][]string, 0, len(coverage))
	for _, c := range coverage {
		if c.State == "" {
			continue
		}
		state := c.State
		reasons := c.IncompleteReasons
		if c.QuarantineCount > 0 && state == CoverageStateComplete {
			state = CoverageStateIncomplete
			if !slices.Contains(reasons, "quarantined_facts_present") {
				reasons = append(append([]string(nil), reasons...), "quarantined_facts_present")
				sort.Strings(reasons)
			}
		}
		fence := c.OrGeneration(write.GenerationID)
		rows = append(rows, []string{
			write.ScopeID, c.AlertKind, c.Provider, fence.GenerationID, formatToken(c.Token),
			state, strconv.FormatBool(c.Truncated), formatOptionalInt(c.PagesFetched),
			strings.TrimSpace(c.StateFilter), jsonStrings(reasons),
			strings.TrimSpace(c.SourceFreshness), formatTime(c.ObservedAt),
		})
	}
	if len(rows) == 0 {
		return 0, nil
	}
	upserted, err := execUpserts(ctx, tx, scanningAlertCoverageSpec, rows)
	if err != nil {
		return 0, fmt.Errorf("persist scanning alert coverage: %w", err)
	}
	return upserted, nil
}

// sweepPredicate renders the shared proof that a stored alert row belongs
// to a generation this write supersedes: a different generation whose
// fence the coverage fence strictly outranks under the generation-aware
// rule (#12769). canonicalOnly splits the two dispositions of a proven
// out-of-window row: canonical rows are swept, never-canonicalized legacy
// rows are retained and counted (#12784). excludeWriteKeys additionally
// keeps every row whose (repository_id, alert_key) the current write
// lists: a listed alert that was stale-skipped against a newer stored row
// is absent from no complete collection, so the sweep must not delete the
// stored row it failed to replace. The exclusion binds $7/$8.
func sweepPredicate(canonicalOnly, excludeWriteKeys bool) string {
	repo := "t.repository_id LIKE 'repository:%'"
	if !canonicalOnly {
		repo = "t.repository_id NOT LIKE 'repository:%'"
	}
	pred := "t.scope_id = $1\n  AND t.alert_kind = $2\n  AND t.provider = $3\n  AND t.generation_id <> $4\n  AND " + repo +
		"\n  AND " + fenceWinsSQL("t.generation_id", "t.fencing_token", "t.observed_at", "$4", "$5::bigint", "$6::timestamptz", false)
	if excludeWriteKeys {
		pred += "\n  AND NOT EXISTS (SELECT 1 FROM UNNEST($7::text[], $8::text[]) AS k(repository_id, alert_key)" +
			" WHERE k.repository_id = t.repository_id AND k.alert_key = t.alert_key)"
	}
	return pred
}

// sweepSupersededScanningAlerts deletes the canonical rows of one
// (alert_kind, provider) that a proven-complete whole generation no longer
// lists, and counts the never-canonicalized legacy rows it retains. It runs
// inside the caller's scope transaction, after that write's upserts, so the
// advisory lock and the active-generation gate in scopeTx have already
// proven this write's generation is the scope's active one; the fencing
// predicate then proves each deleted row's generation is superseded by
// this write rather than merely different from it.
func sweepSupersededScanningAlerts(ctx context.Context, tx db.ExecQueryer, write ScanningAlertWrite, alerts []ScanningAlert, c ScanningAlertCoverage) (swept, legacyRetained int64, err error) {
	fence := c.OrGeneration(write.GenerationID)
	args := []any{write.ScopeID, c.AlertKind, c.Provider, fence.GenerationID, formatToken(c.Token), formatTime(c.ObservedAt)}
	var keyRepos, keyAlerts []string
	for _, a := range alerts {
		if a.AlertKind == c.AlertKind && a.Provider == c.Provider {
			keyRepos = append(keyRepos, a.RepositoryID)
			keyAlerts = append(keyAlerts, a.AlertKey)
		}
	}
	exclude := len(keyRepos) > 0
	if exclude {
		args = append(args, stringArray(keyRepos), stringArray(keyAlerts))
	}

	var legacy int64
	rows, err := tx.QueryContext(ctx,
		"SELECT count(*) FROM "+TableSecurityScanningAlerts+" AS t\nWHERE "+sweepPredicate(false, exclude), args...)
	if err != nil {
		return 0, 0, fmt.Errorf("count retained legacy scanning alerts: %w", err)
	}
	if rows.Next() {
		if err := rows.Scan(&legacy); err != nil {
			_ = rows.Close()
			return 0, 0, fmt.Errorf("scan retained legacy scanning alert count: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, 0, fmt.Errorf("count retained legacy scanning alerts: %w", err)
	}
	_ = rows.Close()

	res, err := tx.ExecContext(ctx,
		"DELETE FROM "+TableSecurityScanningAlerts+" AS t\nWHERE "+sweepPredicate(true, exclude), args...)
	if err != nil {
		return 0, 0, fmt.Errorf("sweep superseded scanning alerts: %w", err)
	}
	swept, err = res.RowsAffected()
	if err != nil {
		return 0, 0, fmt.Errorf("read swept scanning alert count: %w", err)
	}
	return swept, legacy, nil
}

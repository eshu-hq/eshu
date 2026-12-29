// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factwrite"
)

// ResetSuppressionDiffStatementTimeoutQuery restores the transaction default
// after the walk, so the bound cannot leak onto the row writes that follow.
const ResetSuppressionDiffStatementTimeoutQuery = `RESET statement_timeout`

// SuppressionDiffReport is one pass's suppression diff for the writer
// outcome and the handler's signals. Action is a suppressionDiffAction and
// Baseline a suppressionBaseline kind (or suppressionBaselineNone when the
// pass never chose one); both are bounded telemetry labels.
type SuppressionDiffReport struct {
	Action          SuppressionDiffAction
	Baseline        string
	CveIDs          []string
	Rows            int
	Statements      int
	NoIdentityScope int
	WalkTruncated   int
	Duration        time.Duration
}

// FanOutOwedRecorder records, inside the writer's transaction, that the commit
// owes a fan-out. Recording it in the same transaction as the rows makes "an
// attempt committed" and "the rows are there" one fact: a crash cannot leave one
// without the other. A lost lease fails the record, and the writer rolls back.
type FanOutOwedRecorder interface {
	RecordFanOutOwed(ctx context.Context, exec factwrite.Execer) error
}

// Decided reports whether the pass reached a diff decision (as opposed to a
// write that failed before the diff, which carries no signal).
func (r SuppressionDiffReport) Decided() bool { return r.Action != "" }

// readSuppressionCandidates returns the scope's retained generations for the
// baseline decision, including the current one: its row carries this pass's
// status, activation, and admission state (read before this pass's own
// admission upsert, so Admitted means a previous attempt committed).
func readSuppressionCandidates(
	ctx context.Context,
	tx SupplyChainImpactTx,
	scopeID string,
) ([]SuppressionGeneration, error) {
	rows, err := tx.QueryContext(ctx, SelectSuppressionCandidatesQuery,
		scopeID, string(reducercontract.DomainSupplyChainImpact))
	if err != nil {
		return nil, fmt.Errorf("read suppression diff candidates: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []SuppressionGeneration
	for rows.Next() {
		var (
			g         SuppressionGeneration
			activated bool
		)
		if err := rows.Scan(&g.GenerationID, &g.Status, &activated,
			&g.IngestedAt, &g.Admitted, &g.Owed); err != nil {
			return nil, fmt.Errorf("scan suppression diff candidate: %w", err)
		}
		if activated {
			g.ActivatedAt = g.IngestedAt
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate suppression diff candidates: %w", err)
	}
	return out, nil
}

// SetSuppressionDiffStatementTimeoutQuery scopes the statement bound to the
// writer transaction, so a pooled connection never carries it away.
const SetSuppressionDiffStatementTimeoutQuery = `SELECT set_config('statement_timeout', $1, true)`

// BoolSignal executes supply-chain reducer logic in the writer package.
func BoolSignal(value bool) float64 {
	if value {
		return 1
	}
	return 0
}

// mergeSubSignals adds the diff counts to a result's sub-signals, beside the
// fanout_* keys.
func (r SuppressionDiffReport) mergeSubSignals(subSignals map[string]float64) {
	subSignals["suppression_diff_rows"] = float64(r.Rows)
	subSignals["suppression_diff_cve_ids"] = float64(len(r.CveIDs))
	subSignals["suppression_diff_no_identity_scope"] = float64(r.NoIdentityScope)
}

// The suppression fan-out wiring (#10019): an identity-scoped operator
// suppression changes no finding row on the operator pass, so ChangedCVEIDs
// is empty and no holder reopens. The writer diffs the pass's suppression
// facts against the newest admitted older generation with a cleared owed
// marker and unions the changed suppressions' identity ids (CVE and
// advisory ids since #10409) into the fan-out set,
// before the owed marker is recorded. The pure decisions live in
// suppression_diff.go and suppression_walk.go; this file owns the reads,
// the statement bound, and the report the handler emits.

// suppressionDiffStatementTimeout bounds one diff statement inside the writer
// transaction. One pair costs 143 ms at p50 (145 ms max over seven rounds) at
// 100,000 suppressions on a quiet host (#10330: PostgreSQL 18.6, stock
// settings, generic plans); K=4 pairs plus the endpoint remainder run five
// statements in about 0.7 s, so 10 s holds (K+1) statements with headroom for
// a p95 under 5 s. The holder read uses its own 10 s bound in its own
// transaction; this one covers only the diff statements and is reset before
// the row writes that follow.
const suppressionDiffStatementTimeout = 10 * time.Second

// runSuppressionDiff decides and, when the pass runs it, executes the
// suppression diff inside the writer transaction: the candidate read, the
// adjacent-pair walk under the statement bound, and the union. A pass whose
// own facts hold no suppression (KEV, EPSS, advisory) returns before any
// statement. A diff read error or timeout fails the whole walk with no
// partial set as the existing retryable fan-out class, so the pass retries
// as a unit; a persistent failure dead-letters loudly instead of fanning out
// nothing. statementTimeout overrides the default bound; non-positive keeps
// it, so production never threads a value and tests shorten it.
func runSuppressionDiff(
	ctx context.Context,
	tx SupplyChainImpactTx,
	scopeID string,
	generationID string,
	scopeFactKinds []string,
	recovery bool,
	statementTimeout time.Duration,
) (SuppressionDiffReport, error) {
	started := time.Now()
	report := func(action SuppressionDiffAction, baseline string) SuppressionDiffReport {
		return SuppressionDiffReport{Action: action, Baseline: baseline, Duration: time.Since(started)}
	}
	if !slices.Contains(scopeFactKinds, chain.VulnerabilitySuppressionFactKind) {
		return report(SuppressionDiffSkipKind, SuppressionBaselineNone), nil
	}
	candidates, err := readSuppressionCandidates(ctx, tx, scopeID)
	if err != nil {
		return report("", SuppressionBaselineNone), finding.RetryableFanOutError(err)
	}
	currentIdx := slices.IndexFunc(candidates, func(g SuppressionGeneration) bool {
		return g.GenerationID == generationID
	})
	if currentIdx < 0 {
		return report(suppressionDiffSkipNeverActivated, SuppressionBaselineNone), nil
	}
	current := candidates[currentIdx]
	pass := suppressionDiffPass{
		ScopeFactKinds:      scopeFactKinds,
		GenerationStatus:    current.Status,
		GenerationActivated: !current.ActivatedAt.IsZero(),
		AlreadyAdmitted:     current.Admitted,
		Recovery:            recovery,
	}
	switch action := decideSuppressionDiff(pass); action {
	case SuppressionDiffDeferUnactivated:
		rep := report(action, SuppressionBaselineNone)
		return rep, action.failClosedError(scopeID, generationID)
	case SuppressionDiffRun:
		// Run below.
	default:
		return report(action, SuppressionBaselineNone), nil
	}
	baseline := selectSuppressionDiffBaseline(generationID, candidates)
	bound := statementTimeout
	if bound <= 0 {
		bound = suppressionDiffStatementTimeout
	}
	setRows, err := tx.QueryContext(ctx, SetSuppressionDiffStatementTimeoutQuery,
		fmt.Sprintf("%dms", bound.Milliseconds()))
	if err != nil {
		return report(SuppressionDiffRun, baseline.Kind), finding.RetryableFanOutError(
			fmt.Errorf("set suppression diff statement timeout: %w", err))
	}
	_ = setRows.Close()
	rep := SuppressionDiffReport{
		Action:   SuppressionDiffRun,
		Baseline: baseline.Kind,
	}
	read := func(priorID, currentID string) ([]SuppressionDiffRow, error) {
		rows, err := tx.QueryContext(ctx, SelectSuppressionDiffPairQuery, scopeID, currentID, priorID)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()
		return scanSuppressionDiffRows(rows)
	}
	if baseline.Kind == SuppressionBaselineNone {
		rows, err := tx.QueryContext(ctx, SelectSuppressionWholeGenerationQuery, scopeID, generationID)
		if err != nil {
			rep.Duration = time.Since(started)
			return rep, finding.RetryableFanOutError(fmt.Errorf("read suppression generation: %w", err))
		}
		all, err := scanSuppressionDiffRows(rows)
		_ = rows.Close()
		if err != nil {
			rep.Duration = time.Since(started)
			return rep, finding.RetryableFanOutError(fmt.Errorf("read suppression generation: %w", err))
		}
		rep.Statements = 1
		rep.Rows = len(all)
		rep.CveIDs = ChangedSuppressionIDs(all)
		rep.NoIdentityScope = countDistinctSuppressionsWithoutIdentityScope(all)
	} else {
		plan := planSuppressionWalk(generationID, baseline, candidates, suppressionWalkMaxPairs)
		result, err := walkSuppressionDiff(plan, read)
		if err != nil {
			rep.Duration = time.Since(started)
			return rep, finding.RetryableFanOutError(fmt.Errorf("run suppression diff walk: %w", err))
		}
		rep.CveIDs = result.CVEIDs
		rep.Rows = result.DiffRows
		rep.Statements = result.Statements
		rep.NoIdentityScope = result.NoIdentityScopeRows
		rep.WalkTruncated = result.WalkTruncated
	}
	// The bound must not leak onto the row writes that follow. A rollback
	// would discard it, so only the success path resets.
	if _, err := tx.ExecContext(ctx, ResetSuppressionDiffStatementTimeoutQuery); err != nil {
		rep.Duration = time.Since(started)
		return rep, finding.RetryableFanOutError(
			fmt.Errorf("reset suppression diff statement timeout: %w", err))
	}
	rep.Duration = time.Since(started)
	return rep, nil
}

// SelectSuppressionCandidatesQuery returns every retained generation of the
// scope with what the baseline decision needs: lifecycle order, the
// reader-visible predicate, this pass's admission state, and whether the
// generation's reducer item still owes fan-out. Arguments: $1 scope id,
// $2 domain. The owed probe mirrors the #10060 sweep spare
// (reducer_generation_filter_sql.go): an owed marker or a non-empty
// continuation list means the generation has not finished fanning out, so a
// successor covers its range again instead of taking it as covered.
const SelectSuppressionCandidatesQuery = `
SELECT g.generation_id,
       g.status,
       (g.activated_at IS NOT NULL),
       g.ingested_at,
       EXISTS (SELECT 1 FROM supply_chain_impact_write_admission AS a
               WHERE a.scope_id = g.scope_id AND a.generation_id = g.generation_id),
       EXISTS (SELECT 1 FROM fact_work_items AS w
               WHERE w.scope_id = g.scope_id AND w.generation_id = g.generation_id
                 AND w.stage = 'reducer' AND w.domain = $2
                 AND (COALESCE(w.payload->>'fanout_owed', '') = 'true'
                      OR (jsonb_typeof(w.payload->'fanout_remaining') = 'array'
                          AND jsonb_array_length(w.payload->'fanout_remaining') > 0)))
FROM scope_generations AS g
WHERE g.scope_id = $1
`

// SelectSuppressionDiffPairQuery returns the suppressions whose payload
// differs between two generations of the scope: added, removed, or edited,
// on both sides of each change so a re-scope reaches the old CVE's holders
// too. The suppression store carries unchanged payload bytes forward and
// JSONB equality ignores key order, so an untouched suppression never shows.
// KEV and EPSS facts cannot join: the fact kind literal matches suppressions
// only. Arguments: $1 scope id, $2 current generation id, $3 prior
// generation id.
const SelectSuppressionDiffPairQuery = `
SELECT COALESCE(cur.stable_fact_key, prior.stable_fact_key) AS stable_fact_key,
       COALESCE(cur.payload #>> '{scope,cve_id}', '') AS current_cve_id,
       COALESCE(prior.payload #>> '{scope,cve_id}', '') AS prior_cve_id,
       COALESCE(cur.payload #>> '{scope,advisory_id}', '') AS current_advisory_id,
       COALESCE(prior.payload #>> '{scope,advisory_id}', '') AS prior_advisory_id
FROM (SELECT stable_fact_key, payload FROM fact_records
      WHERE fact_kind = '` + chain.VulnerabilitySuppressionFactKind + `' AND is_tombstone = FALSE
        AND scope_id = $1 AND generation_id = $2) AS cur
FULL JOIN (SELECT stable_fact_key, payload FROM fact_records
      WHERE fact_kind = '` + chain.VulnerabilitySuppressionFactKind + `' AND is_tombstone = FALSE
        AND scope_id = $1 AND generation_id = $3) AS prior USING (stable_fact_key)
WHERE cur.payload IS DISTINCT FROM prior.payload
`

// SelectSuppressionWholeGenerationQuery reads every suppression of one
// generation: the no-baseline first pass names them all as new. Arguments:
// $1 scope id, $2 generation id.
const SelectSuppressionWholeGenerationQuery = `
SELECT stable_fact_key,
       COALESCE(payload #>> '{scope,cve_id}', '') AS current_cve_id,
       '' AS prior_cve_id,
       COALESCE(payload #>> '{scope,advisory_id}', '') AS current_advisory_id,
       '' AS prior_advisory_id
FROM fact_records
WHERE fact_kind = '` + chain.VulnerabilitySuppressionFactKind + `' AND is_tombstone = FALSE
  AND scope_id = $1 AND generation_id = $2
`

// scanSuppressionDiffRows drains one diff statement into rows.
func scanSuppressionDiffRows(rows SupplyChainImpactRows) ([]SuppressionDiffRow, error) {
	var out []SuppressionDiffRow
	for rows.Next() {
		var row SuppressionDiffRow
		if err := rows.Scan(&row.SuppressionID, &row.CurrentCVEID, &row.PriorCVEID, &row.CurrentAdvisoryID, &row.PriorAdvisoryID); err != nil {
			return nil, fmt.Errorf("scan suppression diff row: %w", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate suppression diff rows: %w", err)
	}
	return out, nil
}

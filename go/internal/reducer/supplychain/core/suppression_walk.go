// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// suppressionWalkMaxPairs is the most adjacent generation pairs one pass diffs
// one by one; past it the pass folds the older remainder into one endpoint diff.
// The value is data-supported: the quiet-host re-measure at the cap (#10330) on
// PostgreSQL 18.6 (stock 4 MB work_mem, generic plans, 100,000 suppressions
// per generation) timed one pair at p50 143 ms with a 145 ms max over seven
// rounds, so K=4 walks at most five statements in about 0.7 s, inside the 5 s
// headroom the 10 s statement bound needs. See
// #10019.
const suppressionWalkMaxPairs = 4

// suppressionWalkStep is one diff statement of a walk: the suppressions whose
// payload differs between two generations of the scope. Adjacent steps compare
// neighbouring activated generations. At most one step per plan is an endpoint
// step, which spans several generations.
type suppressionWalkStep struct {
	PriorGenerationID   string
	CurrentGenerationID string
}

// suppressionWalkPlan is the ordered statements a pass runs, oldest first.
// WalkTruncated counts the activated generations strictly inside the endpoint
// step, whose own changes the walk could not separate. It is zero when every
// adjacent pair is walked, and it never fails the pass: a failing pass would
// leave the baseline where it is, so each later pass would face a longer walk.
type suppressionWalkPlan struct {
	Steps         []suppressionWalkStep
	WalkTruncated int
}

// suppressionWalkResult is what a walk hands the writer. CVEIDs is the sorted
// union of every step's changed identity ids (CVE and advisory ids, #10409
// D4; the holder read matches either). DiffRows counts rows read across all
// steps and Statements counts the steps run. NoIdentityScopeRows counts
// distinct changed suppressions that named no identity id in any step, since
// the fan-out cannot reach their holders by id. WalkTruncated repeats the plan's count so the span,
// the log line and the counter read it from one place.
type suppressionWalkResult struct {
	CVEIDs              []string
	DiffRows            int
	NoIdentityScopeRows int
	Statements          int
	WalkTruncated       int
}

// planSuppressionWalk lists the diff statements a pass on currentID runs. A
// single endpoint diff loses a change that cancels out inside the span: X added
// in B and removed in C leaves nothing between A and C, yet a holder that ran
// during B read X as suppressed. The set is therefore the union of the diff of
// every adjacent pair of activated generations from the baseline to the current
// one, in lifecycle order (ingested_at, generation_id). A never-activated or
// failed generation is not in the chain: the first was seen by no reader, and the
// second is excluded by rule even if it was once active (see the design's Known
// limits for the change that cancels out through it).
//
// At most maxPairs pairs are walked one by one, newest first. Past that, one
// endpoint step spans the older remainder, so a pass issues at most maxPairs+1
// statements. A remainder of a single pair is already an adjacent pair and loses
// nothing. A maxPairs below one is treated as one. With no baseline the plan is
// empty and the caller reads the current generation whole.
func planSuppressionWalk(currentID string, baseline suppressionDiffBaseline, candidates []suppressionGeneration, maxPairs int) suppressionWalkPlan {
	baseIdx := slices.IndexFunc(candidates, func(g suppressionGeneration) bool { return g.GenerationID == baseline.GenerationID })
	curIdx := slices.IndexFunc(candidates, func(g suppressionGeneration) bool { return g.GenerationID == currentID })
	if baseline.GenerationID == "" || baseIdx < 0 || curIdx < 0 {
		return suppressionWalkPlan{}
	}
	base, current := candidates[baseIdx], candidates[curIdx]

	var chain []suppressionGeneration
	for _, g := range candidates {
		inRange := g.GenerationID == base.GenerationID || g.GenerationID == current.GenerationID ||
			(suppressionGenerationNewer(g, base) && suppressionGenerationNewer(current, g))
		if inRange && suppressionGenerationReadable(g) {
			chain = append(chain, g)
		}
	}
	slices.SortFunc(chain, func(a, b suppressionGeneration) int {
		switch {
		case suppressionGenerationNewer(a, b):
			return 1
		case suppressionGenerationNewer(b, a):
			return -1
		}
		return cmp.Compare(a.GenerationID, b.GenerationID)
	})
	pairs := len(chain) - 1
	if pairs < 1 {
		return suppressionWalkPlan{}
	}
	maxPairs = max(maxPairs, 1)

	// split is the chain index where the pairwise walk starts. Everything before
	// it is one endpoint step, unless that would be a single adjacent pair.
	split := 0
	if pairs > maxPairs+1 {
		split = pairs - maxPairs
	}
	var plan suppressionWalkPlan
	if split > 0 {
		plan.Steps = append(plan.Steps, suppressionWalkStep{
			PriorGenerationID:   chain[0].GenerationID,
			CurrentGenerationID: chain[split].GenerationID,
		})
		plan.WalkTruncated = split - 1
	}
	for i := split; i < pairs; i++ {
		plan.Steps = append(plan.Steps, suppressionWalkStep{
			PriorGenerationID:   chain[i].GenerationID,
			CurrentGenerationID: chain[i+1].GenerationID,
		})
	}
	return plan
}

// walkSuppressionDiff runs the plan through read and unions the steps. read is
// the diff statement for one pair of generations. A read error fails the whole
// walk and returns no partial set: the pass retries as a unit, and a partial set
// would reopen fewer holders than the pass owes.
func walkSuppressionDiff(plan suppressionWalkPlan, read func(priorID, currentID string) ([]suppressionDiffRow, error)) (suppressionWalkResult, error) {
	var all []suppressionDiffRow
	result := suppressionWalkResult{WalkTruncated: plan.WalkTruncated}
	for _, step := range plan.Steps {
		rows, err := read(step.PriorGenerationID, step.CurrentGenerationID)
		if err != nil {
			return suppressionWalkResult{}, fmt.Errorf("suppression diff %s to %s: %w", step.PriorGenerationID, step.CurrentGenerationID, err)
		}
		result.Statements++
		result.DiffRows += len(rows)
		all = append(all, rows...)
	}
	result.CVEIDs = changedSuppressionIDs(all)
	result.NoIdentityScopeRows = countDistinctSuppressionsWithoutIdentityScope(all)
	return result, nil
}

// countDistinctSuppressionsWithoutIdentityScope counts the suppressions that
// never named a CVE or advisory id in any row of the walk. A suppression that
// named one in another step reached its holders through that id and is not
// counted.
func countDistinctSuppressionsWithoutIdentityScope(rows []suppressionDiffRow) int {
	scoped := map[string]struct{}{}
	unscoped := map[string]struct{}{}
	for _, row := range rows {
		if countSuppressionsWithoutIdentityScope([]suppressionDiffRow{row}) == 1 {
			unscoped[row.SuppressionID] = struct{}{}
		} else {
			scoped[row.SuppressionID] = struct{}{}
		}
	}
	count := 0
	for id := range unscoped {
		if _, ok := scoped[id]; !ok {
			count++
		}
	}
	return count
}

// selectAffectedProductDiffPairQuery returns distinct CVE ids whose
// vulnerability.affected_product rows were added, modified, or removed between
// two generations of the same scope (#11743). Served by
// fact_records_scope_generation_idx (scope_id, generation_id, fact_kind, ...).
// Arguments: $1 scope id, $2 current generation id, $3 prior generation id.
const selectAffectedProductDiffPairQuery = `
SELECT DISTINCT
       COALESCE(cur.payload->>'cve_id', '') AS current_cve_id,
       COALESCE(prior.payload->>'cve_id', '') AS prior_cve_id
FROM (SELECT stable_fact_key, payload FROM fact_records
      WHERE fact_kind = '` + chain.VulnerabilityAffectedProductFactKind + `' AND is_tombstone = FALSE
        AND scope_id = $1 AND generation_id = $2) AS cur
FULL JOIN (SELECT stable_fact_key, payload FROM fact_records
      WHERE fact_kind = '` + chain.VulnerabilityAffectedProductFactKind + `' AND is_tombstone = FALSE
        AND scope_id = $1 AND generation_id = $3) AS prior USING (stable_fact_key)
WHERE cur.payload IS DISTINCT FROM prior.payload
`

// selectAffectedProductWholeGenerationQuery returns every distinct CVE id of
// active vulnerability.affected_product rows in a generation when no older
// admitted or retained baseline exists (#11743). Arguments: $1 scope id,
// $2 generation id.
const selectAffectedProductWholeGenerationQuery = `
SELECT DISTINCT
       COALESCE(payload->>'cve_id', '') AS current_cve_id,
       '' AS prior_cve_id
FROM fact_records
WHERE fact_kind = '` + chain.VulnerabilityAffectedProductFactKind + `' AND is_tombstone = FALSE
  AND scope_id = $1 AND generation_id = $2
`

// scopeMayOwnAffectedProducts reports whether a committing generation may add,
// modify, or remove vulnerability.affected_product rows. A scope carrying
// affected_product always qualifies; a CVE-only scope without affected_package
// also qualifies so removing the last affected_product row in a newer NVD
// generation still diffs against the prior admitted generation. EPSS, KEV,
// SBOM, operator, and package-advisory scopes return false with zero SQL work.
func scopeMayOwnAffectedProducts(scopeFactKinds []string) bool {
	if slices.Contains(scopeFactKinds, chain.VulnerabilityAffectedProductFactKind) {
		return true
	}
	return slices.Contains(scopeFactKinds, chain.VulnerabilityCVEFactKind) &&
		!slices.Contains(scopeFactKinds, chain.VulnerabilityAffectedPackageFactKind)
}

func decideAffectedProductDiff(pass suppressionDiffPass) suppressionDiffAction {
	if !scopeMayOwnAffectedProducts(pass.ScopeFactKinds) {
		return suppressionDiffSkipKind
	}
	if !pass.GenerationActivated {
		if pass.GenerationStatus == "pending" {
			return suppressionDiffDeferUnactivated
		}
		return suppressionDiffSkipNeverActivated
	}
	if pass.AlreadyAdmitted && !pass.Recovery {
		return suppressionDiffSkipDuplicate
	}
	return suppressionDiffRun
}

func scanAffectedProductDiffRows(rows SupplyChainImpactRows) ([][2]string, error) {
	var out [][2]string
	for rows.Next() {
		var curID, priorID string
		if err := rows.Scan(&curID, &priorID); err != nil {
			return nil, fmt.Errorf("scan affected product diff row: %w", err)
		}
		out = append(out, [2]string{curID, priorID})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate affected product diff rows: %w", err)
	}
	return out, nil
}

func changedAffectedProductCVEIDs(rows [][2]string) []string {
	set := make(map[string]struct{}, len(rows))
	add := func(raw string) {
		id := strings.TrimSpace(raw)
		if id == "" {
			return
		}
		set[id] = struct{}{}
		if upper := strings.ToUpper(id); upper != id {
			set[upper] = struct{}{}
		}
	}
	for _, pair := range rows {
		add(pair[0])
		add(pair[1])
	}
	return sortedSetKeys(set)
}

// affectedProductDiffReport is one pass's own-scope affected_product diff for
// the writer outcome and the handler's signals (#11743), mirroring
// suppressionDiffReport.
type affectedProductDiffReport struct {
	action        suppressionDiffAction
	baseline      string
	cveIDs        []string
	rows          int
	statements    int
	walkTruncated int
	duration      time.Duration
}

func (r affectedProductDiffReport) decided() bool { return r.action != "" }

func (r affectedProductDiffReport) mergeSubSignals(subSignals map[string]float64) {
	subSignals["affected_product_diff_rows"] = float64(r.rows)
	subSignals["affected_product_diff_cve_ids"] = float64(len(r.cveIDs))
	subSignals["affected_product_diff_statements"] = float64(r.statements)
	subSignals["affected_product_diff_walk_truncated"] = float64(r.walkTruncated)
}

func (h SupplyChainImpactHandler) emitAffectedProductDiff(ctx context.Context, intent reducercontract.Intent, rep affectedProductDiffReport) {
	if !rep.decided() || rep.action == suppressionDiffSkipKind || h.Logger == nil {
		return
	}
	h.Logger.InfoContext(ctx, "supply chain impact affected product diff",
		slog.String("domain", string(reducercontract.DomainSupplyChainImpact)),
		slog.String("scope_id", intent.ScopeID),
		slog.String("generation_id", intent.GenerationID),
		slog.String("intent_id", intent.IntentID),
		slog.String("action", string(rep.action)),
		slog.String("baseline", rep.baseline),
		slog.Int("diff_rows", rep.rows),
		slog.Int("changed_cve_ids", len(rep.cveIDs)),
		slog.Int("walk_truncated", rep.walkTruncated),
		slog.Int("statements", rep.statements),
		slog.String("duration", rep.duration.String()),
	)
}

// runAffectedProductDiff computes the CVE ids whose vulnerability.affected_product
// rows were added, modified, or removed since the newest prior admitted
// generation whose owed fan-out cleared (#11743). Mirrors runSuppressionDiff
// (#10019): runs inside the writer transaction before admission, skips unchanged
// rescans with zero diff, fails closed on pending generations, and replays on
// crash recovery.
func runAffectedProductDiff(
	ctx context.Context,
	tx SupplyChainImpactTx,
	scopeID string,
	generationID string,
	scopeFactKinds []string,
	recovery bool,
	statementTimeout time.Duration,
) (affectedProductDiffReport, error) {
	started := time.Now()
	report := func(action suppressionDiffAction, baseline string) affectedProductDiffReport {
		return affectedProductDiffReport{action: action, baseline: baseline, duration: time.Since(started)}
	}
	if !scopeMayOwnAffectedProducts(scopeFactKinds) {
		return report(suppressionDiffSkipKind, suppressionBaselineNone), nil
	}
	candidates, err := readSuppressionCandidates(ctx, tx, scopeID)
	if err != nil {
		return report("", suppressionBaselineNone), RetryableFanOutError(err)
	}
	currentIdx := slices.IndexFunc(candidates, func(g suppressionGeneration) bool {
		return g.GenerationID == generationID
	})
	if currentIdx < 0 {
		return report(suppressionDiffSkipNeverActivated, suppressionBaselineNone), nil
	}
	current := candidates[currentIdx]
	pass := suppressionDiffPass{
		ScopeFactKinds:      scopeFactKinds,
		GenerationStatus:    current.Status,
		GenerationActivated: !current.ActivatedAt.IsZero(),
		AlreadyAdmitted:     current.Admitted,
		Recovery:            recovery,
	}
	switch action := decideAffectedProductDiff(pass); action {
	case suppressionDiffDeferUnactivated:
		return report(action, suppressionBaselineNone), action.failClosedError(scopeID, generationID)
	case suppressionDiffRun:
		// Run below.
	default:
		return report(action, suppressionBaselineNone), nil
	}
	baseline := selectSuppressionDiffBaseline(generationID, candidates)
	bound := statementTimeout
	if bound <= 0 {
		bound = suppressionDiffStatementTimeout
	}
	setRows, err := tx.QueryContext(ctx, setSuppressionDiffStatementTimeoutQuery,
		fmt.Sprintf("%dms", bound.Milliseconds()))
	if err != nil {
		return report(suppressionDiffRun, baseline.Kind), RetryableFanOutError(fmt.Errorf("set affected product diff statement timeout: %w", err))
	}
	_ = setRows.Close()

	rep := affectedProductDiffReport{
		action:   suppressionDiffRun,
		baseline: baseline.Kind,
	}
	var all [][2]string
	if baseline.Kind == suppressionBaselineNone {
		rows, err := tx.QueryContext(ctx, selectAffectedProductWholeGenerationQuery, scopeID, generationID)
		if err != nil {
			rep.duration = time.Since(started)
			return rep, RetryableFanOutError(fmt.Errorf("read affected product generation: %w", err))
		}
		all, err = scanAffectedProductDiffRows(rows)
		_ = rows.Close()
		if err != nil {
			rep.duration = time.Since(started)
			return rep, RetryableFanOutError(fmt.Errorf("read affected product generation: %w", err))
		}
		rep.statements = 1
	} else {
		plan := planSuppressionWalk(generationID, baseline, candidates, suppressionWalkMaxPairs)
		rep.walkTruncated = plan.WalkTruncated
		for _, step := range plan.Steps {
			rows, err := tx.QueryContext(ctx, selectAffectedProductDiffPairQuery, scopeID, step.CurrentGenerationID, step.PriorGenerationID)
			if err != nil {
				rep.duration = time.Since(started)
				return rep, RetryableFanOutError(fmt.Errorf("affected product diff %s to %s: %w", step.PriorGenerationID, step.CurrentGenerationID, err))
			}
			part, scanErr := scanAffectedProductDiffRows(rows)
			_ = rows.Close()
			if scanErr != nil {
				rep.duration = time.Since(started)
				return rep, RetryableFanOutError(fmt.Errorf("affected product diff %s to %s: %w", step.PriorGenerationID, step.CurrentGenerationID, scanErr))
			}
			rep.statements++
			all = append(all, part...)
		}
	}
	if _, err := tx.ExecContext(ctx, resetSuppressionDiffStatementTimeoutQuery); err != nil {
		rep.duration = time.Since(started)
		return rep, RetryableFanOutError(fmt.Errorf("reset affected product diff statement timeout: %w", err))
	}
	rep.rows = len(all)
	rep.cveIDs = changedAffectedProductCVEIDs(all)
	rep.duration = time.Since(started)
	return rep, nil
}

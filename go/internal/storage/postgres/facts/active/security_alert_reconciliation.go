// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"errors"
	"fmt"
	"time"

	alertmatch "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity/alert"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// ListActiveSecurityAlertReconciliationFactsQuery is the legacy fact statement: the
// alert and consumption facts of the filter, ordered and paged by fact id. The
// supply-chain impact findings are read separately from the supports table
// (#11198); this statement no longer selects the impact kind (#11200).
const ListActiveSecurityAlertReconciliationFactsQuery = `
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    fact.fact_kind,
    fact.stable_fact_key,
    fact.schema_version,
    fact.collector_kind,
    fact.fencing_token,
    fact.source_confidence,
    fact.source_system,
    fact.source_fact_key,
    COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''),
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind IN (
    'security_alert.repository_alert',
    'reducer_package_consumption_correlation'
)
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND (
      fact.payload->>'repository_id' = ANY($1::text[])
      OR fact.payload->>'package_id' = ANY($2::text[])
      OR fact.payload->'cve_ids' ?| $3::text[]
      OR fact.payload->'ghsa_ids' ?| $4::text[]
      OR fact.payload->>'cve_id' = ANY($3::text[])
      OR fact.payload->>'advisory_id' = ANY($4::text[])
  )
  AND ($5 = '' OR fact.fact_id > $5)
ORDER BY fact.fact_id ASC
LIMIT $6
`

// ListActiveSecurityAlertReconciliationFacts loads active owned dependency and
// reducer impact evidence used to compare provider-reported repository alerts.
// Alert and consumption facts come from fact_records on their own cursor; the
// supply-chain impact findings come from the per-support table (#11198) as
// impact-kind envelopes carrying the verbatim payload, drained on their own raw
// cursor (supplyChainImpactSupportsDrain). When the filter names repositories
// alongside package, CVE or advisory keys (NEW-1, #12981), both the fact
// stream and the supports drain run on the repository arm alone — so a hot
// shared package, CVE or advisory recorded by many repositories cannot fan
// out the keyed sidecar or spend the shared per-call budget on foreign rows
// the handler must drop — and each supports page's active envelopes are
// filtered in Go to the filter's keys before they count toward the delivered
// budget. The result
// is the fact rows in fact_id order followed by the supports rows in fact_id
// order: the handler reads each kind in its own order and never the
// interleave between kinds. The supports are unconditionally ready since
// #12921, so an empty supports read is a true "no impact finding". Every
// read of the handler precedes its one write. Both streams share one per-call active-row
// budget (supplyChainImpactSupportsCallBudget): past it the call fails with
// the drain truncation error and the resume cursor instead of serving a prefix
// as complete.
func ListActiveSecurityAlertReconciliationFacts(
	ctx context.Context,
	env Env,
	filter alertmatch.SecurityAlertReconciliationFactFilter,
) ([]facts.Envelope, error) {
	if env.DB == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	filter.RepositoryIDs = pgshared.CleanStringFilterValues(filter.RepositoryIDs)
	filter.PackageIDs = pgshared.CleanStringFilterValues(filter.PackageIDs)
	filter.CVEIDs = pgshared.CleanStringFilterValues(filter.CVEIDs)
	filter.GHSAIDs = pgshared.CleanStringFilterValues(filter.GHSAIDs)
	if len(filter.RepositoryIDs) == 0 && len(filter.PackageIDs) == 0 &&
		len(filter.CVEIDs) == 0 && len(filter.GHSAIDs) == 0 {
		return nil, nil
	}
	reader := telemetry.SupplyChainImpactSupportsReaderSecurityAlertReconciliation
	// One budget across both streams of the call (#11436): the fact stream
	// spends it first and the supports drain stops on the remainder, so a hot
	// filter fails fast instead of accumulating every envelope of both kinds.
	started := time.Now()
	tracker := fanout.NewSupplyChainImpactSupportsCallTracker()
	loaded, factStats, err := drainActiveSecurityAlertReconciliationFacts(ctx, env, filter, tracker, reader)
	if err != nil {
		var truncated *fanout.SupplyChainImpactSupportsDrainTruncatedError
		if errors.As(err, &truncated) {
			// A call-budget truncation stops the whole call: record the
			// fact-stream drain sample as failed+truncated and count the
			// read as failed, mirroring the supports-phase cut below, so
			// the hot filter leaves its rows in the signals.
			factStats.Failed, factStats.Truncated = true, true
			factStats.Elapsed = time.Since(started)
			fanout.RecordSupplyChainImpactSupportsDrain(ctx, env.Instruments, reader, fanout.SupplyChainImpactSupportsSampleDrain, factStats)
			env.Instruments.RecordSupplyChainImpactSupportsRead(ctx, reader, telemetry.SupplyChainImpactSupportsReadFailed)
		}
		return nil, err
	}
	impactsBase := tracker.Delivered
	var impacts []facts.Envelope
	drain, match := SecurityAlertReconciliationSupportsDrainForFilter(env.Instruments, reader, filter)
	impactStats, err := drain.DrainPages(ctx, env.DB,
		func(page []facts.Envelope) error {
			if match != nil {
				kept := page[:0:0]
				for _, envelope := range page {
					if match(envelope.Payload) {
						kept = append(kept, envelope)
					}
				}
				page = kept
			}
			serve := tracker.Head(page)
			impacts = append(impacts, serve...)
			if len(serve) < len(page) {
				return fanout.ErrSupplyChainImpactSupportsCallBudgetTruncated
			}
			return nil
		})
	// The tracker's head is what the call delivered: on a call-budget cut the
	// drain's own counter misses the folded head of the final page.
	impactStats.ActiveRows = tracker.Delivered - impactsBase
	if errors.Is(err, fanout.ErrSupplyChainImpactSupportsCallBudgetTruncated) {
		impactStats.Truncated = true
		fanout.RecordSupplyChainImpactSupportsDrain(ctx, env.Instruments, reader, fanout.SupplyChainImpactSupportsSampleDrain, impactStats)
		env.Instruments.RecordSupplyChainImpactSupportsRead(ctx, reader, telemetry.SupplyChainImpactSupportsReadFailed)
		combined := factStats
		combined.Add(impactStats)
		combined.Elapsed = time.Since(started)
		combined.Failed, combined.Truncated = true, true
		return nil, fmt.Errorf("list active security alert reconciliation facts: %w", &fanout.SupplyChainImpactSupportsDrainTruncatedError{
			Reader:             reader,
			ResumeCursorFactID: tracker.LastDelivered,
			Stats:              combined,
		})
	}
	fanout.RecordSupplyChainImpactSupportsDrain(ctx, env.Instruments, reader, fanout.SupplyChainImpactSupportsSampleDrain, impactStats)
	if err != nil {
		env.Instruments.RecordSupplyChainImpactSupportsRead(ctx, reader, telemetry.SupplyChainImpactSupportsReadFailed)
		return nil, fmt.Errorf("list active security alert reconciliation facts: %w", err)
	}
	env.Instruments.RecordSupplyChainImpactSupportsRead(ctx, reader, telemetry.SupplyChainImpactSupportsReadServed)
	return append(loaded, impacts...), nil
}

// SecurityAlertReconciliationSupportsArms are the four filter arms of the
// reconciliation read of the supports table, one per key array of the filter in
// the order the statement binds them: repository, package, CVE, advisory. A
// support row holds the fact payload verbatim, so each arm is the fact arm over
// the same value: the repository, package, cve and advisory columns hold
// payload->>'repository_id', 'package_id', 'cve_id' and 'advisory_id'. The
// package, cve and advisory arms carry the literal <> ” guard of their partial
// btrees (the package one from fanout.SupplyChainImpactSupportsPackageIndexPredicate);
// the repository arm carries the guard of migration 346's (repository_id, fact_id) btree. The legacy
// payload array arms (payload->'cve_ids' and 'ghsa_ids') are not reproduced: the
// typed finding payload has no such field, so they never matched a finding fact
// (TestSupplyChainImpactFindingPayloadCarriesNoIDArrays pins it). The
// reconciliation handler reads only the fact id and the payload of an impact
// envelope (extractSecurityAlertImpacts).
var SecurityAlertReconciliationSupportsArms = []fanout.SupplyChainImpactSupportsArm{
	{Column: "repository_id", Guard: fanout.SupplyChainImpactSupportsRepositoryIndexPredicate, Param: 1},
	{Column: "package_id", Guard: fanout.SupplyChainImpactSupportsPackageIndexPredicate, Param: 2},
	{Column: "cve_id", Guard: "cve_id <> ''", Param: 3},
	{Column: "advisory_id", Guard: "advisory_id <> ''", Param: 4},
}

// SecurityAlertReconciliationSupportsScoped reports whether the reconciliation
// read drains scoped: the filter names repositories alongside at least one
// package, CVE or advisory key. With no repositories, or with repositories
// but no other keys, scoping is a no-op and the read keeps the static arms.
func SecurityAlertReconciliationSupportsScoped(filter alertmatch.SecurityAlertReconciliationFactFilter) bool {
	return len(filter.RepositoryIDs) > 0 &&
		(len(filter.PackageIDs) > 0 || len(filter.CVEIDs) > 0 || len(filter.GHSAIDs) > 0)
}

// SecurityAlertReconciliationSupportsDrainForFilter returns the supports drain
// for one reconciliation read, and the key predicate each page's active
// envelopes must satisfy before they count toward the delivered budget (nil
// when the read is unscoped).
//
// A scoped read drains the repository arm alone over the filter's repository
// ids: each lateral is the proven (repository_id, fact_id) composite walk that
// stops after N index entries per repository key, so a hot shared package, CVE
// or advisory recorded by many repositories cannot spend the shared per-call
// budget on rows the handler must drop — the unscoped arms served those rows
// and the call truncated instead of serving the alert repository's rows. The
// key predicate then keeps only the envelopes the downstream admission
// predicate can accept (the filter's packages, and one of its CVE or advisory
// identifiers; the repository is implied by the arm). No predicate enters the
// lateral fence: the rendered statement is the single-arm repository page the
// repository-arm bounds proof already covers.
//
// The scope contract is exact repository_id equality with the filter's
// RepositoryIDs. To bridge provider repository ids (e.g.
// security-alert:github:acme/api) to canonical repository:r_<hash> ids stored
// on supply-chain impact findings and package consumption facts,
// reconciliation_handler.go preloads active repository facts before
// loadActiveEvidence and resolves matching canonical repository ids (by name,
// repo_slug, repo_name, or full_name) into filter.RepositoryIDs alongside the
// alert payload's repository_id (#12420, #12981). Any impact or consumption
// stored under a differently spelled repository id outside filter.RepositoryIDs
// remains outside the scoped drain's reach and never produces a fabricated
// matched verdict (missing impact stays unmatched; missing consumption falls
// through to provider_only unless manifest dependency evidence matches).
func SecurityAlertReconciliationSupportsDrainForFilter(
	instruments *telemetry.Instruments,
	reader string,
	filter alertmatch.SecurityAlertReconciliationFactFilter,
) (fanout.SupplyChainImpactSupportsDrain, func(map[string]any) bool) {
	if !SecurityAlertReconciliationSupportsScoped(filter) {
		return fanout.NewSupplyChainImpactSupportsDrain(instruments, reader, SecurityAlertReconciliationSupportsArms,
			filter.RepositoryIDs, filter.PackageIDs, filter.CVEIDs, filter.GHSAIDs), nil
	}
	drain := fanout.NewSupplyChainImpactSupportsDrain(instruments, reader,
		[]fanout.SupplyChainImpactSupportsArm{
			{Column: "repository_id", Guard: fanout.SupplyChainImpactSupportsRepositoryIndexPredicate, Param: 1},
		}, filter.RepositoryIDs)
	// The key rule lives with the admission logic it mirrors
	// (alertmatch.SupportsKeyMatches): the loader only binds
	// the drain.
	return drain, func(payload map[string]any) bool {
		return alertmatch.SupportsKeyMatches(filter, payload)
	}
}

// drainActiveSecurityAlertReconciliationFacts pages the alert and consumption
// fact statement on its own fact-id cursor until a short page, folding at most
// the tracker's remaining call budget: past it the drain stops with the
// resume cursor (the last delivered fact id) on a
// *fanout.SupplyChainImpactSupportsDrainTruncatedError and serves nothing, the same
// fail-fast contract as the supports drain's active-row cap. On an error it
// returns the stats of what it read so far, marked failed.
func drainActiveSecurityAlertReconciliationFacts(
	ctx context.Context,
	env Env,
	filter alertmatch.SecurityAlertReconciliationFactFilter,
	tracker *fanout.SupplyChainImpactSupportsCallTracker,
	reader string,
) ([]facts.Envelope, fanout.SupplyChainImpactSupportsDrainStats, error) {
	// Mirror the supports drain (#12346, #12981): when repositories are named
	// alongside package/CVE/advisory keys, bind only RepositoryIDs.
	if SecurityAlertReconciliationSupportsScoped(filter) {
		filter = alertmatch.SecurityAlertReconciliationFactFilter{
			RepositoryIDs: filter.RepositoryIDs, PackageIDs: []string{}, CVEIDs: []string{}, GHSAIDs: []string{},
		}
	}
	started := time.Now()
	pages, rawRows := 0, 0
	stats := func(failed, truncated bool) fanout.SupplyChainImpactSupportsDrainStats {
		return fanout.SupplyChainImpactSupportsDrainStats{
			Pages: pages, RawRows: rawRows, ActiveRows: tracker.Delivered,
			Keys:    len(filter.RepositoryIDs) + len(filter.PackageIDs) + len(filter.CVEIDs) + len(filter.GHSAIDs),
			Elapsed: time.Since(started), Failed: failed, Truncated: truncated,
		}
	}
	// The keyed reader is single-pass (#13034, #12922): its page call caps
	// the statement at the call budget's remaining rows + 1 (the +1 probes
	// truncation), so candidate_keys runs once instead of per 500-row page.
	page, err := listActiveSecurityAlertReconciliationFactsPageKeyed(ctx, env, filter, "", securityAlertReconciliationKeyedLimit(tracker))
	if err != nil {
		return nil, stats(true, false), err
	}
	serve := tracker.Head(page)
	pages++
	rawRows += len(page)
	if len(serve) < len(page) {
		truncated := stats(false, true)
		return nil, truncated, &fanout.SupplyChainImpactSupportsDrainTruncatedError{
			Reader:             reader,
			ResumeCursorFactID: tracker.LastDelivered,
			Stats:              truncated,
		}
	}
	return serve, stats(false, false), nil
}

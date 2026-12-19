// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/securityalert"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// listActiveSecurityAlertReconciliationFactsQuery is the legacy fact statement: the
// alert and consumption facts of the filter, ordered and paged by fact id. The
// supply-chain impact findings are read separately from the supports table
// (#11198); this statement no longer selects the impact kind (#11200).
const listActiveSecurityAlertReconciliationFactsQuery = `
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
// interleave between kinds. The supports
// readiness check comes first and refuses with the retryable non-counting
// *supplychaincore.SupplyChainImpactSupportsNotReadyError until the supports
// backfill is ready: an unready table must not read as "no impact finding",
// which the handler turns into a durable provider_only decision. Every read of
// the handler precedes its one write, so the loader-level refusal defers the
// intent with nothing written. Both streams share one per-call active-row
// budget (supplyChainImpactSupportsCallBudget): past it the call fails with
// the drain truncation error and the resume cursor instead of serving a prefix
// as complete.
func (s FactStore) ListActiveSecurityAlertReconciliationFacts(
	ctx context.Context,
	filter securityalert.SecurityAlertReconciliationFactFilter,
) ([]facts.Envelope, error) {
	if s.database == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	filter.RepositoryIDs = cleanStringFilterValues(filter.RepositoryIDs)
	filter.PackageIDs = cleanStringFilterValues(filter.PackageIDs)
	filter.CVEIDs = cleanStringFilterValues(filter.CVEIDs)
	filter.GHSAIDs = cleanStringFilterValues(filter.GHSAIDs)
	if len(filter.RepositoryIDs) == 0 && len(filter.PackageIDs) == 0 &&
		len(filter.CVEIDs) == 0 && len(filter.GHSAIDs) == 0 {
		return nil, nil
	}
	reader := telemetry.SupplyChainImpactSupportsReaderSecurityAlertReconciliation
	if err := requireSupplyChainImpactSupportsReady(ctx, s.database, s.instruments, reader); err != nil {
		return nil, fmt.Errorf("list active security alert reconciliation facts: %w", err)
	}
	// One budget across both streams of the call (#11436): the fact stream
	// spends it first and the supports drain stops on the remainder, so a hot
	// filter fails fast instead of accumulating every envelope of both kinds.
	started := time.Now()
	tracker := newSupplyChainImpactSupportsCallTracker()
	loaded, factStats, err := s.drainActiveSecurityAlertReconciliationFacts(ctx, filter, tracker, reader)
	if err != nil {
		var truncated *SupplyChainImpactSupportsDrainTruncatedError
		if errors.As(err, &truncated) {
			// A call-budget truncation stops the whole call: record the
			// fact-stream drain sample as failed+truncated and count the
			// read as failed, mirroring the supports-phase cut below, so
			// the hot filter leaves its rows in the signals.
			factStats.failed, factStats.truncated = true, true
			factStats.elapsed = time.Since(started)
			recordSupplyChainImpactSupportsDrain(ctx, s.instruments, reader, supplyChainImpactSupportsSampleDrain, factStats)
			s.instruments.RecordSupplyChainImpactSupportsRead(ctx, reader, telemetry.SupplyChainImpactSupportsReadFailed)
		}
		return nil, err
	}
	impactsBase := tracker.delivered
	var impacts []facts.Envelope
	drain, match := securityAlertReconciliationSupportsDrainForFilter(s.instruments, reader, filter)
	impactStats, err := drain.drainPages(ctx, s.database,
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
			serve := tracker.head(page)
			impacts = append(impacts, serve...)
			if len(serve) < len(page) {
				return errSupplyChainImpactSupportsCallBudgetTruncated
			}
			return nil
		})
	// The tracker's head is what the call delivered: on a call-budget cut the
	// drain's own counter misses the folded head of the final page.
	impactStats.activeRows = tracker.delivered - impactsBase
	if errors.Is(err, errSupplyChainImpactSupportsCallBudgetTruncated) {
		impactStats.truncated = true
		recordSupplyChainImpactSupportsDrain(ctx, s.instruments, reader, supplyChainImpactSupportsSampleDrain, impactStats)
		s.instruments.RecordSupplyChainImpactSupportsRead(ctx, reader, telemetry.SupplyChainImpactSupportsReadFailed)
		combined := factStats
		combined.add(impactStats)
		combined.elapsed = time.Since(started)
		combined.failed, combined.truncated = true, true
		return nil, fmt.Errorf("list active security alert reconciliation facts: %w", &SupplyChainImpactSupportsDrainTruncatedError{
			Reader:             reader,
			ResumeCursorFactID: tracker.lastDelivered,
			Stats:              combined,
		})
	}
	recordSupplyChainImpactSupportsDrain(ctx, s.instruments, reader, supplyChainImpactSupportsSampleDrain, impactStats)
	if err != nil {
		s.instruments.RecordSupplyChainImpactSupportsRead(ctx, reader, telemetry.SupplyChainImpactSupportsReadFailed)
		return nil, fmt.Errorf("list active security alert reconciliation facts: %w", err)
	}
	s.instruments.RecordSupplyChainImpactSupportsRead(ctx, reader, telemetry.SupplyChainImpactSupportsReadServed)
	return append(loaded, impacts...), nil
}

// securityAlertReconciliationSupportsArms are the four filter arms of the
// reconciliation read of the supports table, one per key array of the filter in
// the order the statement binds them: repository, package, CVE, advisory. A
// support row holds the fact payload verbatim, so each arm is the fact arm over
// the same value: the repository, package, cve and advisory columns hold
// payload->>'repository_id', 'package_id', 'cve_id' and 'advisory_id'. The
// package, cve and advisory arms carry the literal <> ” guard of their partial
// btrees (the package one from supplyChainImpactSupportsPackageIndexPredicate);
// the repository arm carries the guard of migration 346's (repository_id, fact_id) btree. The legacy
// payload array arms (payload->'cve_ids' and 'ghsa_ids') are not reproduced: the
// typed finding payload has no such field, so they never matched a finding fact
// (TestSupplyChainImpactFindingPayloadCarriesNoIDArrays pins it). The
// reconciliation handler reads only the fact id and the payload of an impact
// envelope (extractSecurityAlertImpacts).
var securityAlertReconciliationSupportsArms = []supplyChainImpactSupportsArm{
	{column: "repository_id", guard: supplyChainImpactSupportsRepositoryIndexPredicate, param: 1},
	{column: "package_id", guard: supplyChainImpactSupportsPackageIndexPredicate, param: 2},
	{column: "cve_id", guard: "cve_id <> ''", param: 3},
	{column: "advisory_id", guard: "advisory_id <> ''", param: 4},
}

// securityAlertReconciliationSupportsScoped reports whether the reconciliation
// read drains scoped: the filter names repositories alongside at least one
// package, CVE or advisory key. With no repositories, or with repositories
// but no other keys, scoping is a no-op and the read keeps the static arms.
func securityAlertReconciliationSupportsScoped(filter securityalert.SecurityAlertReconciliationFactFilter) bool {
	return len(filter.RepositoryIDs) > 0 &&
		(len(filter.PackageIDs) > 0 || len(filter.CVEIDs) > 0 || len(filter.GHSAIDs) > 0)
}

// securityAlertReconciliationSupportsDrainForFilter returns the supports drain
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
func securityAlertReconciliationSupportsDrainForFilter(
	instruments *telemetry.Instruments,
	reader string,
	filter securityalert.SecurityAlertReconciliationFactFilter,
) (supplyChainImpactSupportsDrain, func(map[string]any) bool) {
	if !securityAlertReconciliationSupportsScoped(filter) {
		return newSupplyChainImpactSupportsDrain(instruments, reader, securityAlertReconciliationSupportsArms,
			filter.RepositoryIDs, filter.PackageIDs, filter.CVEIDs, filter.GHSAIDs), nil
	}
	drain := newSupplyChainImpactSupportsDrain(instruments, reader,
		[]supplyChainImpactSupportsArm{
			{column: "repository_id", guard: supplyChainImpactSupportsRepositoryIndexPredicate, param: 1},
		}, filter.RepositoryIDs)
	// The key rule lives with the admission logic it mirrors
	// (securityalert.SecurityAlertSupportsKeyMatches): the loader only binds
	// the drain.
	return drain, func(payload map[string]any) bool {
		return securityalert.SecurityAlertSupportsKeyMatches(filter, payload)
	}
}

// drainActiveSecurityAlertReconciliationFacts pages the alert and consumption
// fact statement on its own fact-id cursor until a short page, folding at most
// the tracker's remaining call budget: past it the drain stops with the
// resume cursor (the last delivered fact id) on a
// *SupplyChainImpactSupportsDrainTruncatedError and serves nothing, the same
// fail-fast contract as the supports drain's active-row cap. On an error it
// returns the stats of what it read so far, marked failed.
func (s FactStore) drainActiveSecurityAlertReconciliationFacts(
	ctx context.Context,
	filter securityalert.SecurityAlertReconciliationFactFilter,
	tracker *supplyChainImpactSupportsCallTracker,
	reader string,
) ([]facts.Envelope, supplyChainImpactSupportsDrainStats, error) {
	// Mirror the supports drain (#12346, #12981): when repositories are named
	// alongside package/CVE/advisory keys, bind only RepositoryIDs.
	if securityAlertReconciliationSupportsScoped(filter) {
		filter = securityalert.SecurityAlertReconciliationFactFilter{
			RepositoryIDs: filter.RepositoryIDs, PackageIDs: []string{}, CVEIDs: []string{}, GHSAIDs: []string{},
		}
	}
	started := time.Now()
	var loaded []facts.Envelope
	var cursorFactID string
	pages, rawRows := 0, 0
	stats := func(failed, truncated bool) supplyChainImpactSupportsDrainStats {
		return supplyChainImpactSupportsDrainStats{
			pages: pages, rawRows: rawRows, activeRows: tracker.delivered,
			keys:    len(filter.RepositoryIDs) + len(filter.PackageIDs) + len(filter.CVEIDs) + len(filter.GHSAIDs),
			elapsed: time.Since(started), failed: failed, truncated: truncated,
		}
	}
	for {
		// The keyed reader is single-pass (#13034): its page call caps the
		// statement at the call budget's remaining rows + 1 (the +1 probes
		// truncation) and ends the drain, so candidate_keys runs once
		// instead of once per 500-row cursor page. The legacy reader keeps
		// paginating on its fact-id cursor.
		page, keyed, err := s.listActiveSecurityAlertReconciliationFactsPageKeyed(ctx, filter, cursorFactID, securityAlertReconciliationKeyedLimit(tracker))
		if err != nil {
			return nil, stats(true, false), err
		}
		serve := tracker.head(page)
		loaded = append(loaded, serve...)
		pages++
		rawRows += len(page)
		if len(serve) < len(page) {
			truncated := stats(false, true)
			return nil, truncated, &SupplyChainImpactSupportsDrainTruncatedError{
				Reader:             reader,
				ResumeCursorFactID: tracker.lastDelivered,
				Stats:              truncated,
			}
		}
		if keyed {
			return loaded, stats(false, false), nil
		}
		if len(page) < listFactsByKindPageSize {
			return loaded, stats(false, false), nil
		}
		cursorFactID = page[len(page)-1].FactID
	}
}

// securityAlertReconciliationKeyedLimit returns the keyed single-pass cap:
// the tracker's remaining call budget plus one truncation-probe row, never
// below 1 so a spent budget still probes for the truncating row.
func securityAlertReconciliationKeyedLimit(tracker *supplyChainImpactSupportsCallTracker) int {
	remaining := tracker.max - tracker.delivered
	if remaining < 0 {
		remaining = 0
	}
	return remaining + 1
}

func (s FactStore) listActiveSecurityAlertReconciliationFactsPage(
	ctx context.Context,
	filter securityalert.SecurityAlertReconciliationFactFilter,
	cursorFactID string,
) ([]facts.Envelope, error) {
	page, _, err := s.listActiveSecurityAlertReconciliationFactsPageKeyed(ctx, filter, cursorFactID, listFactsByKindPageSize)
	return page, err
}

// listActiveSecurityAlertReconciliationFactsPageKeyed runs one fact page and
// reports whether the keyed sidecar statement ran. When it did, keyedLimit
// caps the statement (the single-pass drain passes remaining+1); the legacy
// statement always caps at listFactsByKindPageSize.
func (s FactStore) listActiveSecurityAlertReconciliationFactsPageKeyed(
	ctx context.Context,
	filter securityalert.SecurityAlertReconciliationFactFilter,
	cursorFactID string,
	keyedLimit int,
) ([]facts.Envelope, bool, error) {
	// The keyed sidecar path runs only after the backfill marker proves every
	// eligible fact has keys; until then the legacy six-arm query runs
	// verbatim so a partially backfilled table can never under-select
	// (issue #10875).
	query := listActiveSecurityAlertReconciliationFactsQuery
	keyed := false
	limit := listFactsByKindPageSize
	if ready, err := SecurityAlertReconciliationKeysReady(ctx, s.database); err != nil {
		// Fail open to the legacy query, but say so: a silent fallback
		// hides a broken readiness path behind correct-looking results
		// (issue #10875 review). Only filter-class counts are logged;
		// values are unbounded.
		log.Printf("event_name=security_alert_reconciliation_keys.readiness_probe_failed error=%q repository_filters=%d package_filters=%d cve_filters=%d ghsa_filters=%d",
			err, len(filter.RepositoryIDs), len(filter.PackageIDs), len(filter.CVEIDs), len(filter.GHSAIDs))
	} else if ready {
		query = listActiveSecurityAlertReconciliationFactsKeyedQuery
		keyed = true
		limit = keyedLimit
	}
	rows, err := s.database.QueryContext(
		ctx,
		query,
		filter.RepositoryIDs,
		filter.PackageIDs,
		filter.CVEIDs,
		filter.GHSAIDs,
		cursorFactID,
		limit,
	)
	if err != nil {
		return nil, false, fmt.Errorf("list active security alert reconciliation facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0,
		len(filter.RepositoryIDs)+len(filter.PackageIDs)+len(filter.CVEIDs)+len(filter.GHSAIDs))
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, false, fmt.Errorf("list active security alert reconciliation facts: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("list active security alert reconciliation facts: %w", err)
	}
	return loaded, keyed, nil
}

// listSecurityAlertPartitionFactsQuery loads the security_alert.repository_alert
// facts (live and tombstone) of one scope generation whose raw
// payload->>'repository_id' is in the partition's repository set (#12962).
//
// A partitioned security_alert_reconciliation pass needs only the alerts of
// its own repositories, yet the kind-filtered generation read returned every
// alert of the generation and dropped all but one partition's share in Go —
// O(partitions x generation) rows per generation. Each arm below is shaped
// for an existing partial index, so the read needs no migration:
//
//   - The live arm matches fact_records_security_alert_repository_lookup_idx
//     (kind + is_tombstone = FALSE predicate, payload->>'repository_id'
//     leading key, generation_id in the key). It deliberately omits scope_id:
//     with scope_id present the planner prefers
//     fact_records_scope_generation_idx and walks the whole generation again.
//
//   - The tombstone arm repeats the NOT LIKE 'reducer\_%' literal of
//     fact_records_changed_since_tombstone_keys_idx so a generic plan can
//     prove that partial index applies; a generation without tombstones costs
//     one empty index probe.
//
//   - The outer join fetches each matched fact_id by key and re-asserts
//     scope_id and generation_id, so a generation_id shared with another
//     scope can never leak that scope's alerts. It does not repeat the kind
//     predicate, which keeps the planner driving from matched_ids.
//
//   - Every arm and the join carry the literal domain_family of
//     security_alert.repository_alert ('supply_chain'), so plan-time
//     partition pruning keeps all three on the one LIST leaf that holds the
//     kind and its leaf-local indexes, and the join probes that leaf's
//     (domain_family, fact_id) primary key. Without it each arm and every
//     join loop appends all eight leaves, and on the populated leaves that
//     lack the kind's partial indexes the planner must scan them.
//
// The ORDER BY matches ListFactsByKind, so the partition read returns
// the same rows in the same order as the full read filtered in Go.
const listSecurityAlertPartitionFactsQuery = `
WITH matched_ids AS MATERIALIZED (
    SELECT fact_id
    FROM fact_records
    WHERE domain_family = 'supply_chain'
      AND fact_kind = 'security_alert.repository_alert'
      AND is_tombstone = FALSE
      AND (payload ->> 'repository_id') = ANY($3::text[])
      AND generation_id = $2
    UNION
    SELECT fact_id
    FROM fact_records
    WHERE domain_family = 'supply_chain'
      AND scope_id = $1
      AND generation_id = $2
      AND is_tombstone = TRUE
      AND fact_kind NOT LIKE 'reducer\_%'
      AND fact_kind = 'security_alert.repository_alert'
      AND (payload ->> 'repository_id') = ANY($3::text[])
)
SELECT
    f.fact_id,
    f.scope_id,
    f.generation_id,
    f.fact_kind,
    f.stable_fact_key,
    f.schema_version,
    f.collector_kind,
    f.fencing_token,
    f.source_confidence,
    f.source_system,
    f.source_fact_key,
    COALESCE(f.source_uri, ''),
    COALESCE(f.source_record_id, ''),
    f.observed_at,
    f.is_tombstone,
    f.payload
FROM matched_ids AS m
JOIN fact_records AS f
  ON f.domain_family = 'supply_chain'
 AND f.fact_id = m.fact_id
WHERE f.scope_id = $1
  AND f.generation_id = $2
ORDER BY f.observed_at ASC, f.fact_id ASC
`

// protectedStaticSecurityAlertPartitionFactsQuery carries the same derived
// image scope exclusion the protected kind-filtered read applies
// (protectedStaticScopeFactPredicate), so a supply-chain impact snapshot
// store never serves derived image scope rows through the partition read.
var protectedStaticSecurityAlertPartitionFactsQuery = strings.Replace(
	listSecurityAlertPartitionFactsQuery,
	"WHERE f.scope_id = $1",
	"WHERE f.scope_id NOT LIKE 'image://derived/%'\n  AND f.scope_id = $1",
	1,
)

// ListSecurityAlertPartitionFacts loads the security_alert.repository_alert
// facts of one scope generation whose payload repository_id is one of
// repositoryIDs, live and tombstoned, in observed_at, fact_id order (#12962).
// It is the indexed read behind a partitioned security_alert_reconciliation
// pass that excludes unscoped alerts; its result equals the kind-filtered
// generation read restricted to those repositories. Matching is exact on the
// stored payload->>'repository_id' text the lookup index keys. repositoryIDs
// are trimmed, deduplicated and sorted; an empty set returns no facts.
func (s FactStore) ListSecurityAlertPartitionFacts(
	ctx context.Context,
	scopeID string,
	generationID string,
	repositoryIDs []string,
) ([]facts.Envelope, error) {
	if s.database == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	repositoryIDs = cleanStringFilterValues(repositoryIDs)
	if len(repositoryIDs) == 0 {
		return nil, nil
	}
	query := listSecurityAlertPartitionFactsQuery
	if s.impactStaticSnapshot {
		query = protectedStaticSecurityAlertPartitionFactsQuery
	}
	rows, err := s.database.QueryContext(ctx, query, scopeID, generationID, repositoryIDs)
	if err != nil {
		return nil, fmt.Errorf("list security alert partition facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var loaded []facts.Envelope
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("list security alert partition facts: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list security alert partition facts: %w", err)
	}
	return loaded, nil
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/code/value/affected"
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	reducerroot "github.com/eshu-hq/eshu/go/internal/contract/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// isValueFlowRefreshProducer reports the five producer domains whose ACKs
// feed the value-flow refresh emit gate (issues #6785, #6923): workload,
// USES, CAN_PERFORM, aws_resource materialization, and code_function_summary.
// The summary producer stopped solving the fixpoint inline (#6923) and
// became this fifth producer instead, so every trigger of the global solve
// coalesces onto the one fenced #6785 refresh singleton.
func isValueFlowRefreshProducer(domain reducercontract.Domain) bool {
	switch domain {
	case reducercontract.DomainWorkloadMaterialization,
		reducercontract.DomainWorkloadCloudRelationshipMaterialization,
		reducercontract.DomainIAMCanPerformMaterialization,
		reducercontract.DomainAWSResourceMaterialization,
		reducercontract.DomainCodeFunctionSummary:
		return true
	default:
		return false
	}
}

// isCrossScopeCloudCompletionProducer reports cloud resource producers that
// emit cross-scope completion events outside the code_value_flow_refresh
// singleton (GCP feeds Cloudflare; Cloudflare feeds DNS).
func isCrossScopeCloudCompletionProducer(domain reducercontract.Domain) bool {
	switch domain {
	case reducercontract.DomainGCPResourceMaterialization,
		reducercontract.DomainCloudflareResourceMaterialization:
		return true
	default:
		return false
	}
}

// shouldEmitCloudResourceCompletion reports whether a GCP or Cloudflare
// materialization ACK should emit a completion event so downstream consumers
// wake on canonical writes or node retractions.
func shouldEmitCloudResourceCompletion(result reducercontract.Result) bool {
	return result.CanonicalWrites > 0 || hasAWSResourceRetractionSignal(result)
}

// shouldEmitValueFlowRefresh applies the affected-repo emit gate to one
// producer run: positive canonical writes plus an absent (fail-open) or
// positive affected-repo signal.
func shouldEmitValueFlowRefresh(result reducercontract.Result) bool {
	return affected.ShouldEmitRefresh(result.CanonicalWrites, result.SubSignals)
}

// hasAWSResourceRetractionSignal reports whether an aws_resource_materialization
// run retracted at least one predecessor-only CloudResource node.
func hasAWSResourceRetractionSignal(result reducercontract.Result) bool {
	return result.SubSignals[reducerroot.AWSResourceRetractedNodesSignal] > 0
}

// shouldEmitAWSResourceCompletion reports whether an aws_resource_materialization
// ACK should emit a cross_scope_completion_events row: any run with positive
// canonical writes or retracted nodes emits so DomainDNSRecordMaterialization is
// notified even when zero repositories call cloud actions or a destructive
// generation deletes its last resource (changed_keys_unbounded tracks whether
// DomainCodeValueFlowRefresh is also interested).
func shouldEmitAWSResourceCompletion(result reducercontract.Result) bool {
	return result.CanonicalWrites > 0 || hasAWSResourceRetractionSignal(result)
}

const ackValueFlowRefreshSinglePrefix = `
WITH acknowledged AS MATERIALIZED (
    UPDATE fact_work_items AS work
    SET status = 'succeeded', lease_owner = NULL, claim_until = NULL,
        provenance_edge_identity_upgrade_required = FALSE,
        cross_scope_completion_ack_epoch = cross_scope_completion_ack_epoch + 1,
        visible_at = NULL, updated_at = $1,
        failure_class = NULL, failure_message = NULL, failure_details = NULL
    WHERE work.work_item_id = $2
      AND stage = 'reducer'
      AND domain = $5
      AND lease_owner = $3
      AND status IN ('claimed', 'running')
      AND claim_until > clock_timestamp()
      AND last_attempt_at = $4
    RETURNING work.work_item_id, work.status, work.scope_id
), emission_clock AS MATERIALIZED (
    SELECT clock_timestamp() AS emitted_at
), emitted AS (`

const ackValueFlowRefreshBatchPrefix = `
WITH requested AS MATERIALIZED (
    SELECT id, claimed_at, 'reducer'::text AS expected_stage,
           $5::text AS expected_domain
	FROM unnest($3::text[], $4::timestamptz[]) AS input(id, claimed_at)
	GROUP BY id, claimed_at
    ORDER BY id COLLATE "C"
), locked_work AS MATERIALIZED (
    SELECT lookup.work_item_id
    FROM requested
    CROSS JOIN LATERAL (
        SELECT work_item_id
        FROM fact_work_items
        WHERE work_item_id = requested.id
          AND stage = requested.expected_stage
          AND domain = requested.expected_domain
          AND lease_owner = $2
          AND status IN ('claimed', 'running')
		  AND claim_until > clock_timestamp()
		  AND last_attempt_at = requested.claimed_at
        FOR NO KEY UPDATE
    ) AS lookup
), acknowledged AS MATERIALIZED (
UPDATE fact_work_items AS work
SET status = 'succeeded',
    cross_scope_completion_ack_epoch = cross_scope_completion_ack_epoch + 1,
    lease_owner = NULL,
    claim_until = NULL,
    visible_at = NULL,
    updated_at = $1,
    failure_class = NULL,
    failure_message = NULL,
    failure_details = NULL
WHERE work.work_item_id IN (SELECT work_item_id FROM locked_work)
  AND (SELECT count(*) FROM locked_work) > 0
RETURNING work.work_item_id, work.status, work.scope_id
), emission_clock AS MATERIALIZED (
    SELECT clock_timestamp() AS emitted_at
), emitted AS (`

const ackValueFlowRefreshConflictHead = `
    ON CONFLICT (producer_domain) WHERE status IN ('pending', 'retrying') DO UPDATE SET
        producer_item_count = cross_scope_completion_events.producer_item_count + EXCLUDED.producer_item_count,
        visible_at = CASE
            WHEN cross_scope_completion_events.status = 'retrying'
                THEN cross_scope_completion_events.visible_at
            ELSE LEAST(cross_scope_completion_events.created_at + INTERVAL '2 seconds', EXCLUDED.visible_at)
        END,`

const ackValueFlowRefreshConflictTail = `
        updated_at = EXCLUDED.updated_at
    RETURNING 1
)`

// AckAWSResourceMaterializationReducerWorkQuery ACKs one aws_resource_materialization
// work item and, when $6 is true, emits its completion event with $7 setting
// changed_keys_unbounded so Fanout wakes code_value_flow_refresh only when $7 is
// true while always waking dns_record_materialization on canonical writes or retractions.
const AckAWSResourceMaterializationReducerWorkQuery = ackValueFlowRefreshSinglePrefix + `
    INSERT INTO cross_scope_completion_events (
        producer_domain, producer_item_count, status,
        visible_at, created_at, updated_at, changed_keys_unbounded
    )
    SELECT $5, count(*)::BIGINT, 'pending',
           emission_clock.emitted_at + INTERVAL '250 milliseconds',
           emission_clock.emitted_at, emission_clock.emitted_at, $7::boolean
    FROM acknowledged CROSS JOIN emission_clock
    WHERE acknowledged.status = 'succeeded'
      AND $6
    GROUP BY emission_clock.emitted_at` + ackValueFlowRefreshConflictHead + "\n        " + reducercontract.CrossScopeCompletionMergeKeysSQL + "," + ackValueFlowRefreshConflictTail + `
SELECT 1 FROM acknowledged
`

// AckAWSResourceMaterializationReducerWorkBatchQuery builds the AWS resource materialization domain's batched Ack statement.
func AckAWSResourceMaterializationReducerWorkBatchQuery(
	now time.Time,
	leaseOwner string,
	ids []string,
	claimedAts []time.Time,
	emitIDs []string,
	changedKeysUnbounded bool,
) (string, []any) {
	return ackValueFlowRefreshBatchPrefix + `
INSERT INTO cross_scope_completion_events (
    producer_domain, producer_item_count, status,
    visible_at, created_at, updated_at, changed_keys_unbounded
)
SELECT $5, count(*)::BIGINT, 'pending',
       emission_clock.emitted_at + INTERVAL '250 milliseconds',
       emission_clock.emitted_at, emission_clock.emitted_at, $7::boolean
FROM acknowledged
CROSS JOIN emission_clock
WHERE acknowledged.status = 'succeeded'
  AND acknowledged.work_item_id = ANY($6::text[])
GROUP BY emission_clock.emitted_at` + ackValueFlowRefreshConflictHead + "\n        " + reducercontract.CrossScopeCompletionMergeKeysSQL + "," + ackValueFlowRefreshConflictTail + `
SELECT 1 FROM acknowledged
`, []any{now, leaseOwner, ids, claimedAts, string(reducercontract.DomainAWSResourceMaterialization), emitIDs, changedKeysUnbounded}
}

// AckValueFlowRefreshProducerReducerWorkQuery ACKs one refresh-producer work
// item and, when $6 is true, emits its domain's completion event in the same
// statement. Beside the domain predicate ($5) and the emit CTE it bumps
// cross_scope_completion_ack_epoch like the other emitting ACKs, so the
// rolling-upgrade fallback trigger (which fires only on a preserved epoch)
// never double-emits a new-path ACK — including a gate-suppressed one.
const AckValueFlowRefreshProducerReducerWorkQuery = ackValueFlowRefreshProducerReducerWorkCTEs + `
SELECT 1 FROM acknowledged
`

// ackValueFlowRefreshProducerReducerWorkCTEs is the single-item ACK and emit
// CTE list both the value-flow ACK and the workload_materialization ACK
// (service_catalog_runtime_retrigger.go, #8169) compose. acknowledged returns
// the scope_id so the workload ACK can name the repository it re-triggers.
const ackValueFlowRefreshProducerReducerWorkCTEs = ackValueFlowRefreshSinglePrefix + `
    INSERT INTO cross_scope_completion_events (
        producer_domain, producer_item_count, status,
        visible_at, created_at, updated_at
    )
    SELECT $5, count(*)::BIGINT, 'pending',
           emission_clock.emitted_at + INTERVAL '250 milliseconds',
           emission_clock.emitted_at, emission_clock.emitted_at
    FROM acknowledged CROSS JOIN emission_clock
    WHERE acknowledged.status = 'succeeded'
      AND $6
    GROUP BY emission_clock.emitted_at` + ackValueFlowRefreshConflictHead + ackValueFlowRefreshConflictTail

// AckValueFlowRefreshProducerReducerWorkBatchQuery ACKs one domain's
// refresh-producer batch and emits a completion event covering only the
// emit-approved ids ($6). Items outside $6 still transition to succeeded;
// with an empty $6 the INSERT selects no rows, so no event row appears.
func AckValueFlowRefreshProducerReducerWorkBatchQuery(
	now time.Time,
	leaseOwner string,
	domain string,
	ids []string,
	claimedAts []time.Time,
	emitIDs []string,
) (string, []any) {
	return ackValueFlowRefreshProducerReducerWorkBatchCTEs + `
SELECT 1 FROM acknowledged
`, []any{now, leaseOwner, ids, claimedAts, domain, emitIDs}
}

// ackValueFlowRefreshProducerReducerWorkBatchCTEs is the batch ACK and emit
// CTE list the value-flow batch ACK and the workload_materialization batch
// ACK (#8169) compose. Its binds are $1 now, $2 lease owner, $3 ids, $4 claim
// times, $5 domain, $6 emit ids.
const ackValueFlowRefreshProducerReducerWorkBatchCTEs = ackValueFlowRefreshBatchPrefix + `
INSERT INTO cross_scope_completion_events (
    producer_domain, producer_item_count, status,
    visible_at, created_at, updated_at
)
SELECT $5, count(*)::BIGINT, 'pending',
       emission_clock.emitted_at + INTERVAL '250 milliseconds',
       emission_clock.emitted_at, emission_clock.emitted_at
FROM acknowledged
CROSS JOIN emission_clock
WHERE acknowledged.status = 'succeeded'
  AND acknowledged.work_item_id = ANY($6::text[])
GROUP BY emission_clock.emitted_at` + ackValueFlowRefreshConflictHead + ackValueFlowRefreshConflictTail

// valueFlowRefreshAckGroup is one domain's batch slice: every id is ACKed,
// only emitIDs contribute to the completion event.
type valueFlowRefreshAckGroup struct {
	domain               reducercontract.Domain
	ids                  []string
	claimedAts           []time.Time
	emitIDs              []string
	changedKeysUnbounded bool
}

// splitValueFlowRefreshAckIntents pulls refresh-producer items out of the
// unrelated batch tail and groups them by domain in sorted order (stable
// statement sequence). Emit membership comes from each item's paired result,
// fail-open when the entry is missing.
func splitValueFlowRefreshAckIntents(
	unrelated []reducercontract.Intent,
	resultByID map[string]reducercontract.Result,
) ([]reducercontract.Intent, []valueFlowRefreshAckGroup) {
	kept := make([]reducercontract.Intent, 0, len(unrelated))
	byDomain := make(map[reducercontract.Domain]*valueFlowRefreshAckGroup)
	for _, intent := range unrelated {
		isRefresh := isValueFlowRefreshProducer(intent.Domain)
		isCloud := isCrossScopeCloudCompletionProducer(intent.Domain)
		if !isRefresh && !isCloud {
			kept = append(kept, intent)
			continue
		}
		group, ok := byDomain[intent.Domain]
		if !ok {
			group = &valueFlowRefreshAckGroup{domain: intent.Domain}
			byDomain[intent.Domain] = group
		}
		group.ids = append(group.ids, intent.IntentID)
		group.claimedAts = append(group.claimedAts, ClaimedAtValue(intent))
		// A refresh-producer intent with no paired result entry fails open:
		// the production call site always pairs results, so a missing entry
		// is a future caller bug, and a bounded spurious refresh is the
		// documented better outcome versus a silent missed one (#6884 P2).
		result, paired := resultByID[intent.IntentID]
		if isCloud {
			if !paired || shouldEmitCloudResourceCompletion(result) {
				group.emitIDs = append(group.emitIDs, intent.IntentID)
			}
			continue
		}
		if intent.Domain == reducercontract.DomainAWSResourceMaterialization {
			if !paired || shouldEmitAWSResourceCompletion(result) {
				group.emitIDs = append(group.emitIDs, intent.IntentID)
				if !paired || shouldEmitValueFlowRefresh(result) {
					group.changedKeysUnbounded = true
				}
			}
			continue
		}
		if !paired || shouldEmitValueFlowRefresh(result) {
			group.emitIDs = append(group.emitIDs, intent.IntentID)
			group.changedKeysUnbounded = true
		}
	}
	domains := make([]reducercontract.Domain, 0, len(byDomain))
	for domain := range byDomain {
		domains = append(domains, domain)
	}
	sort.Slice(domains, func(i, j int) bool { return domains[i] < domains[j] })
	groups := make([]valueFlowRefreshAckGroup, 0, len(domains))
	for _, domain := range domains {
		groups = append(groups, *byDomain[domain])
	}
	return kept, groups
}

// ValueFlowInputsFenceReducerDomains is the six fact_work_items queue
// domains whose completion the #6785/#6923 global value-flow solve's
// cloud-sink chain read depends on: code_function_summary (the fixpoint's
// summary, source, and graph-id inputs; it writes no graph node),
// code_call_materialization (enqueues the runs_in/invokes_cloud_action
// shared intents whose projections write RUNS_IN and INVOKES_CLOUD_ACTION
// and MERGE the CloudAction nodes), the workload and
// workload-cloud-relationship materializers (Workload/WorkloadInstance
// nodes, INSTANCE_OF, USES), iam_can_perform_materialization (CAN_PERFORM),
// and aws_resource materialization (the CloudResource node writer). The
// Function node itself is written by code/semantic materialization, which
// is not fenced: the edge writers anchor on it and their intents stay open
// until it has published. Exported so
// TestValueFlowInputsFenceDomainsCoverCloudSinkChain
// (go/internal/reducer/code/value) can assert this set covers every
// relationship type the two probe statements in
// go/internal/reducer/code/value/cloud_sink_loader.go traverse, every node
// label they traverse (directly or through the fenced edge writer that
// anchors on it), the shared-intent enqueuer, and the fixpoint input
// producer, so this list cannot drift from those statements.
var ValueFlowInputsFenceReducerDomains = []reducercontract.Domain{
	reducercontract.DomainCodeFunctionSummary,
	reducercontract.DomainCodeCallMaterialization,
	reducercontract.DomainWorkloadMaterialization,
	reducercontract.DomainWorkloadCloudRelationshipMaterialization,
	reducercontract.DomainIAMCanPerformMaterialization,
	reducercontract.DomainAWSResourceMaterialization,
}

// ValueFlowInputsFenceSharedDomains is the shared_projection_intents
// projection_domain values the fence also watches. RUNS_IN and
// INVOKES_CLOUD_ACTION are shared-projection edges
// (materialized/families.go: "runs_in", "invokes_cloud_action") drained by
// the shared worker rather than a fact_work_items row, so a fence on
// fact_work_items alone would pass while one of these is still queued and
// the solve would again read Functions with no workload. Exported for the
// same drift guard as ValueFlowInputsFenceReducerDomains.
var ValueFlowInputsFenceSharedDomains = []reducercontract.Domain{
	reducercontract.DomainRunsIn,
	reducercontract.DomainInvokesCloudAction,
}

// valueFlowInputsFenceStatusList is the fact_work_items status set that holds
// the fence: rows that will still commit a graph write without operator
// action. It deliberately omits failed and dead_letter, unlike #6887's
// cloudAdmissionNonterminalStatusList: a retract that skips a dead-lettered
// admission leaks forever, but a refresh that solves past a dead-lettered
// producer is re-triggered by that producer's ACK when an operator replays
// it (the replayed row is pending again and holds the fence naturally). Holding
// on them instead would stall EVERY refresh cycle by the full bound, because
// each fanout reopen resets the cycle anchor. Each status value is one range
// on fact_work_items_stage_domain_status_idx.
const valueFlowInputsFenceStatusList = `('pending', 'claimed', 'running', 'retrying')`

// valueFlowInputsFenceSQL is the #6923 value-flow refresh input-liveness
// fence: one statement, UNION ALL, so both halves share the same READ
// COMMITTED snapshot. Each half is LIMIT 5 so the pending sample stays
// bounded and a single row is enough to refuse. Both halves join
// ingestion_scopes on active_generation_id so a superseded generation's
// nonterminal rows and orphaned open intents never hold the fence; the
// reducer half additionally restricts to valueFlowInputsFenceStatusList.
// Each pending description carries scope/generation so the deferral log
// names what holds the singleton. Built from the exported domain lists, not
// a hand-copied literal, so the SQL and the test-covered lists cannot drift
// apart. See
// (#6923) for the EXPLAIN
// (ANALYZE, BUFFERS) proof (index range scans only, sub-millisecond at B-7
// scale) and #6785 for
// why the writer set is eight domains (six reducer, two shared), not four.
var valueFlowInputsFenceSQL = `
(SELECT 'reducer' AS kind,
        work.scope_id || '/' || work.generation_id || '=' || work.domain || ':' || work.status AS pending
 FROM fact_work_items AS work
 JOIN ingestion_scopes AS scope
   ON scope.scope_id = work.scope_id
  AND scope.active_generation_id = work.generation_id
 WHERE work.stage = 'reducer'
   AND work.domain IN ` + sqlDomainInList(ValueFlowInputsFenceReducerDomains) + `
   AND work.status IN ` + valueFlowInputsFenceStatusList + `
 ORDER BY work.scope_id, work.generation_id
 LIMIT 5)
UNION ALL
(SELECT 'shared' AS kind,
        intent.scope_id || '/' || intent.generation_id || '=' || intent.projection_domain || ':' || intent.partition_key AS pending
 FROM shared_projection_intents AS intent
 JOIN ingestion_scopes AS scope
   ON scope.scope_id = intent.scope_id
  AND scope.active_generation_id = intent.generation_id
 WHERE intent.completed_at IS NULL
   AND intent.projection_domain IN ` + sqlDomainInList(ValueFlowInputsFenceSharedDomains) + `
 ORDER BY intent.scope_id, intent.generation_id, intent.projection_domain, intent.partition_key
 LIMIT 5)
`

// sqlDomainInList renders domains as a SQL IN-list literal, single-quoted.
// Callers pass only the closed, compile-time domain lists above — never
// request- or database-derived values — so this is not a SQL-injection
// surface.
func sqlDomainInList(domains []reducercontract.Domain) string {
	quoted := make([]string, len(domains))
	for i, d := range domains {
		quoted[i] = "'" + string(d) + "'"
	}
	return "(" + strings.Join(quoted, ", ") + ")"
}

// ValueFlowInputsLivenessStore implements
// refresh.InputsLiveness (go/internal/reducer/code/value/refresh) for the
// #6923 value-flow refresh singleton's pre-load fence.
type ValueFlowInputsLivenessStore struct {
	DB db.ExecQueryer
}

// PendingValueFlowInputs runs the fence statement and returns every pending
// row's description (reducer queue rows plus shared-projection intents,
// bounded to at most 10 total by the SQL's two LIMIT 5 halves). An empty,
// nil-error result means the cloud-sink chain has drained and the singleton
// may solve.
func (s ValueFlowInputsLivenessStore) PendingValueFlowInputs(ctx context.Context) ([]string, error) {
	if s.DB == nil {
		return nil, fmt.Errorf("value-flow inputs liveness queryer is required")
	}
	rows, err := s.DB.QueryContext(ctx, valueFlowInputsFenceSQL)
	if err != nil {
		return nil, fmt.Errorf("query value-flow inputs liveness: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var pending []string
	for rows.Next() {
		var kind, value string
		if err := rows.Scan(&kind, &value); err != nil {
			return nil, fmt.Errorf("scan value-flow inputs liveness row: %w", err)
		}
		pending = append(pending, value)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate value-flow inputs liveness rows: %w", err)
	}
	return pending, nil
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	vulnerabilitystore "github.com/eshu-hq/eshu/go/internal/storage/postgres/vulnerability"

	"github.com/eshu-hq/eshu/go/internal/content"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	semanticstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/semantic"
)

type recordingCanonicalWriter struct {
	calls []canonical.CanonicalMaterialization
}

func (w *recordingCanonicalWriter) Write(_ context.Context, mat canonical.CanonicalMaterialization) error {
	w.calls = append(w.calls, mat)
	return nil
}

type recordingContentWriter struct {
	calls []content.Materialization
}

func (w *recordingContentWriter) Write(_ context.Context, materialization content.Materialization) (content.Result, error) {
	w.calls = append(w.calls, materialization.Clone())
	return content.Result{RecordCount: len(materialization.Records)}, nil
}

type proofDomainDB struct {
	now           time.Time
	state         proofState
	reducerClaims int
	reducerAcked  int
}

type proofState struct {
	scopes            map[string]scope.IngestionScope
	scopeStatuses     map[string]string
	activeGenerations map[string]string
	generations       map[string]scope.ScopeGeneration
	facts             map[string]facts.Envelope
	evidenceFacts     map[string]evidenceRecord
	workItems         map[string]proofWorkItem
}

type proofWorkItem struct {
	workItemID   string
	stage        string
	domain       string
	status       string
	attemptCount int
	// admissionWaitAttempts mirrors fact_work_items.admission_wait_attempts
	// (#10671): incremented once per admission-timeout retry.
	admissionWaitAttempts int
	// sourcePacedWaits mirrors fact_work_items.source_paced_waits (#10882).
	sourcePacedWaits int
	scopeID          string
	generationID     string
	leaseOwner       string
	visibleAt        time.Time
	createdAt        time.Time
	updatedAt        time.Time
	claimUntil       time.Time
	payload          []byte
}

func newProofDomainDB(t *testing.T, now time.Time) *proofDomainDB {
	t.Helper()

	return &proofDomainDB{
		now: now.UTC(),
		state: proofState{
			scopes:            make(map[string]scope.IngestionScope),
			scopeStatuses:     make(map[string]string),
			activeGenerations: make(map[string]string),
			generations:       make(map[string]scope.ScopeGeneration),
			facts:             make(map[string]facts.Envelope),
			evidenceFacts:     make(map[string]evidenceRecord),
			workItems:         make(map[string]proofWorkItem),
		},
	}
}

func (database *proofDomainDB) Begin(context.Context) (db.Transaction, error) {
	return &proofDomainTx{
		database: database,
		state: proofState{
			scopes:            cloneScopes(database.state.scopes),
			scopeStatuses:     cloneStrings(database.state.scopeStatuses),
			activeGenerations: cloneStrings(database.state.activeGenerations),
			generations:       cloneGenerations(database.state.generations),
			facts:             cloneFacts(database.state.facts),
			evidenceFacts:     cloneEvidenceFacts(database.state.evidenceFacts),
			workItems:         cloneWorkItems(database.state.workItems),
		},
	}, nil
}

// BeginReadOnlyRepeatableRead opens the generation-fact fetch snapshot
// (#11432): one read-only view of a state clone per listFactsGeneration
// call. Exec is refused and Commit and Rollback are no-ops, so the fetch
// can serve keyset pages from a stable snapshot without ever merging
// harness state.
func (database *proofDomainDB) BeginReadOnlyRepeatableRead(ctx context.Context) (db.Transaction, error) {
	tx, err := database.Begin(ctx)
	if err != nil {
		return nil, err
	}
	inner, ok := tx.(*proofDomainTx)
	if !ok {
		return nil, fmt.Errorf("proof read snapshot: unexpected transaction %T", tx)
	}
	return &proofDomainReadTx{tx: inner}, nil
}

// proofDomainReadTx is the read-only facade over a snapshot-cloned proof
// transaction. The generation-fact fetch pages through it; writes are
// refused so a loader can never merge harness state through a read.
type proofDomainReadTx struct {
	tx *proofDomainTx
}

// QueryContext serves reads from the snapshot.
func (r *proofDomainReadTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return r.tx.QueryContext(ctx, query, args...)
}

// ExecContext refuses every statement: a proof read snapshot is read-only.
func (r *proofDomainReadTx) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("proof read snapshot is read-only")
}

// Commit does nothing: the outer snapshot owns nothing to merge.
func (r *proofDomainReadTx) Commit() error { return nil }

// Rollback does nothing: the outer snapshot owns nothing to merge.
func (r *proofDomainReadTx) Rollback() error { return nil }

func (database *proofDomainDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	switch {
	case strings.Contains(query, "WHERE stage = 'projector'") && strings.Contains(query, "status = 'succeeded'"):
		if len(args) != 6 {
			return nil, fmt.Errorf("projector ack args = %d, want 6", len(args))
		}
		return database.updateWorkItemStatus("projector", args[1].(string), args[2].(string), args[3].(string), "succeeded")
	case strings.Contains(query, "WITH owned_work AS") && strings.Contains(query, "status = 'dead_letter'"):
		if len(args) != 9 {
			return nil, fmt.Errorf("projector fail args = %d, want 9", len(args))
		}
		return database.updateWorkItemStatus("projector", args[4].(string), args[5].(string), args[6].(string), "dead_letter")
	case strings.Contains(query, "WHERE stage = 'projector'") && strings.Contains(query, "status = 'retrying'"):
		if len(args) != 10 {
			return nil, fmt.Errorf("projector retry args = %d, want 10", len(args))
		}
		// #10671: the admission-twin retry UPDATE carries the
		// admission_wait_attempts increment; model it so the harness
		// counter matches production row state.
		admissionRetry := strings.Contains(query, "admission_wait_attempts")
		return database.retryProjectorWork(args[5].(string), args[6].(string), args[7].(string), args[4].(time.Time), admissionRetry)
	case strings.Contains(query, "stage = 'reducer'") && strings.Contains(query, "SET status = 'succeeded'"):
		if len(args) != 4 {
			return nil, fmt.Errorf("reducer ack args = %d, want 4", len(args))
		}
		return database.updateWorkItemStatusByID(args[1].(string), args[2].(string), "succeeded")
	case strings.Contains(query, "stage = 'reducer'") && strings.Contains(query, "SET status = 'retrying'"):
		if len(args) != 8 {
			return nil, fmt.Errorf("reducer retry args = %d, want 8", len(args))
		}
		return database.retryReducerWork(args[5].(string), args[6].(string), args[4].(time.Time))
	case strings.Contains(query, "stage = 'reducer'") && strings.Contains(query, "SET status = 'dead_letter'"):
		if len(args) != 7 {
			return nil, fmt.Errorf("reducer fail args = %d, want 7", len(args))
		}
		return database.updateWorkItemStatusByID(args[4].(string), args[5].(string), "dead_letter")
	case strings.Contains(query, "INSERT INTO fact_work_items") && strings.Contains(query, "'reducer'"):
		// The enqueue is a multi-row INSERT of reducerqueue.ColumnsPerReducerEnqueue
		// arguments per intent; record every row, not only the first, so a
		// generation that enqueues several domains (#9874 adds the manifest
		// marker beside the others) keeps them all.
		inserted := int64(0)
		for offset := 0; offset+reducerqueue.ColumnsPerReducerEnqueue <= len(args); offset += reducerqueue.ColumnsPerReducerEnqueue {
			row := args[offset : offset+reducerqueue.ColumnsPerReducerEnqueue]
			workItemID := row[0].(string)
			if _, exists := database.state.workItems[workItemID]; exists {
				continue
			}
			if _, err := payloadstore.UnmarshalPayload(row[7].([]byte)); err != nil {
				return nil, err
			}
			database.state.workItems[workItemID] = proofWorkItem{
				workItemID:   workItemID,
				stage:        "reducer",
				domain:       row[3].(string),
				status:       "pending",
				scopeID:      row[1].(string),
				generationID: row[2].(string),
				visibleAt:    row[6].(time.Time).UTC(),
				createdAt:    row[6].(time.Time).UTC(),
				updatedAt:    row[6].(time.Time).UTC(),
				payload:      row[7].([]byte),
			}
			inserted++
		}
		// Report the rows ON CONFLICT DO NOTHING really admitted, like
		// Postgres, so a coalesced duplicate is a shortfall (#11215).
		return proofInsertResult{rows: inserted}, nil
	case strings.Contains(query, "pg_notify"):
		return proofResult{}, nil
	default:
		return nil, fmt.Errorf("unexpected exec query: %s", query)
	}
}

func (database *proofDomainDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	switch {
	// #10876: the activation reopens parked waits in the same transaction.
	// No waits are parked in the proof domain, so the wake is a no-op
	// (0, 0). This arm leads the switch because the wake's
	// "work.stage = 'reducer'" predicate would otherwise fall into the
	// reducer-claim arm below, whose 7-arg shape the 3-arg wake cannot
	// satisfy. Matched by the waiting-table name plus the reopen CTE so a
	// genuinely unknown statement still falls through to the error below.
	case strings.Contains(query, "reducer_waiting_items") && strings.Contains(query, "reopened"):
		return newProofRows([][]any{{int64(0), int64(0)}}), nil
	// #11015: the post-claim probe lists parked generation_active waits
	// on terminal generations. No waits are parked in the proof domain,
	// so it answers zero keys; exact constant so an unknown statement
	// still falls through to the error below.
	case query == reducerqueue.TerminalGenerationActiveWaitKeysQuery:
		return newProofRows(nil), nil
	// #11215: the held-work-item probe after a short enqueue. The proof
	// domain re-enqueues the same intents, never a different intent under one
	// id, so no held row differs.
	case query == reducerqueue.HeldWorkItemsQuery:
		return newProofRows(nil), nil
	// Exact query matches come before the substring matches below: the
	// summary's grouped history CTE contains "GROUP BY status" and
	// "FROM scope_generations" too (#7009).
	case query == activeWorkSummaryQuery:
		if len(args) != 1 {
			return nil, fmt.Errorf("active work summary args = %d, want 1", len(args))
		}
		rows, err := proofActiveWorkSummaryRows(database.state.workItems, args[0].(time.Time))
		if err != nil {
			return nil, err
		}
		return newProofRows(rows), nil
	case query == projectorqueue.DeltaBaselineFenceQuery:
		return newProofRows(proofDeltaBaselineFenceRows(database.state, args)), nil
	case query == unchangedGenerationCandidateQuery:
		return proofUnchangedGenerationCandidateRows(database.state, args)
	case strings.Contains(query, "FROM ingestion_scopes") && strings.Contains(query, "GROUP BY status"):
		return newProofRows(proofScopeCountRows(database.state.scopeStatuses)), nil
	case strings.Contains(query, "FROM scope_generations") && strings.Contains(query, "GROUP BY status"):
		return newProofRows(proofGenerationCountRows(database.state.generations)), nil
	case query == producerActivityQuery:
		return newProofRows([][]any{{false, nil}}), nil
	case strings.Contains(query, "JOIN ingestion_scopes") && strings.Contains(query, "current_active_generation_id"):
		return newProofRows(
			proofGenerationTransitionRows(database.state.generations, database.state.activeGenerations, database.now),
		), nil
	case strings.Contains(query, "FROM fact_work_items") && strings.Contains(query, "GROUP BY stage, status"):
		return newProofRows(proofStageCountRows(database.state.workItems)), nil
	case strings.Contains(query, "GROUP BY domain") && strings.Contains(query, "oldest_outstanding_age_seconds"):
		if len(args) != 1 {
			return nil, fmt.Errorf("domain backlog args = %d, want 1", len(args))
		}
		return newProofRows(
			proofDomainBacklogRows(database.state.workItems, args[0].(time.Time)),
		), nil
	case strings.Contains(query, "AS total_count"):
		if len(args) != 1 {
			return nil, fmt.Errorf("queue snapshot args = %d, want 1", len(args))
		}
		return newProofRows([][]any{
			proofQueueSnapshotRow(database.state.workItems, args[0].(time.Time)),
		}), nil
	case strings.Contains(query, "oldest_blocked_age_seconds"):
		return newProofRows(nil), nil
	case strings.Contains(query, "COALESCE(failure_details, '') AS failure_details"):
		return newProofRows(nil), nil
	case isTerraformStateAdminQuery(query):
		// tfstate admin status queries are best-effort observability data and
		// not exercised by the proof harness; return empty rows so the wider
		// status snapshot can still resolve.
		return newProofRows(nil), nil
	case query == semanticstore.SemanticExtractionObservabilityQuery:
		return newProofRows(nil), nil
	case isInfraInventoryStatusQuery(query):
		return newProofRows([][]any{{int64(0), float64(0)}}), nil
	case query == vulnerabilitystore.VulnerabilitySourceStatusQuery:
		return newProofRows(nil), nil
	case query == registryMetadataTargetStatusQuery:
		return newProofRows(nil), nil
	case query == supplyChainImpactStuckPartialStatusQuery:
		// The #10389 stuck-partial status read: the proof domain never
		// records a partial pass, so no scope is stuck and the snapshot
		// resolves over zero rows.
		return newProofRows(nil), nil
	case query == listActiveRepositoryFactsQuery:
		// Supersession-only active read: visible iff the fact's generation is
		// the scope's active generation and that generation is active. No
		// is_tombstone predicate, matching the concrete query.
		return newProofRows(
			proofActiveGenerationFactRows(database.state, false, proofActiveRepositoryFactKind),
		), nil
	case query == listActiveContainerImageIdentityFactsQuery:
		// Supersession plus is_tombstone = FALSE: an active-generation
		// tombstone is still excluded here, unlike the repository read.
		return newProofRows(
			proofActiveGenerationFactRows(database.state, true, nil),
		), nil
	case query == collectorFactEvidenceQuery:
		// Collector fact evidence is observability-only data the proof harness
		// does not exercise; return empty rows so the wider status snapshot can
		// still resolve. This case must precede the generic "FROM fact_records"
		// branch because the per-scope LATERAL aggregate (issue #3375) selects
		// FROM fact_records inside its subquery.
		return newProofRows(nil), nil
	case query == awsCloudScanStatusQuery:
		// awsCloudScanStatusQuery joins a LATERAL aggregate over fact_records for
		// aws_warning summaries, so it must precede the generic "FROM fact_records"
		// branch just like collectorFactEvidenceQuery above.
		return newProofRows(nil), nil
	case strings.Contains(query, "FROM fact_records") && strings.Contains(query, "fact_kind = 'repository'"):
		// The repository catalog now loads through the store's base connection
		// (issue #3481 shared cache) instead of the per-commit transaction, so
		// the outer harness connection must serve the catalog read too.
		return newProofRows(proofRepositoryCatalogRows(database.state.facts)), nil
	case query == backfill.ListKeyedUnconditionalMarkerCandidateKeysQuery:
		return newProofRows(nil), nil
	case query == backfill.ListKeyedCatalogAnchorCandidateKeysQuery:
		rows := proofLatestRelationshipFactRows(database.state)
		keys := make([][]any, 0, len(rows))
		for _, row := range rows {
			keys = append(keys, []any{row[0], row[1], row[2]})
		}
		return newProofRows(keys), nil
	case query == backfill.HydratePartitionRelationshipFactRecordsQuery:
		return newProofRows(proofLatestRelationshipFactRows(database.state)), nil
	case isProofLatestRelationshipFactQuery(query):
		// The per-commit backfill load and discovery run on the base
		// connection outside any long-lived transaction (issue #11460), so
		// the outer harness connection must serve the anchor-scoped read
		// exactly as the transaction did: the latest-generation
		// content/file facts, unfiltered by anchor.
		return newProofRows(proofLatestRelationshipFactRows(database.state)), nil
	case query == deltaUnionTargetQuery:
		// Delta-base union target read (#7797 / v2 fast path): serve the
		// generation's delta identity, status, and live active generation from
		// harness state. Proof generations are full, so the union never
		// engages past this read; the route exists so the read resolves
		// instead of failing the script.
		if len(args) != 2 {
			return nil, fmt.Errorf("union target args = %d, want 2", len(args))
		}
		scopeID, _ := args[0].(string)
		generationID, _ := args[1].(string)
		activeGenID := ""
		if sc, ok := database.state.scopes[scopeID]; ok {
			activeGenID = sc.ActiveGenerationID
		}
		for id, generation := range database.state.generations {
			if id == generationID && generation.ScopeID == scopeID {
				return newProofRows([][]any{{
					generation.IsDelta,
					generation.DeltaBaselineCommitSHA,
					generation.DeltaUnionBaseCommitSHA,
					false,
					string(generation.Status),
					activeGenID,
				}}), nil
			}
		}
		return newProofRows(nil), nil
	case query == pgshared.SuccessorGuardCountQuery:
		// The destructive-successor guard's prior counts (#8750): collector
		// rows (reducer_ kinds excluded), all rows, and file rows. Matched by identity
		// with the production constant for the same reason as countFactsQuery
		// below.
		if len(args) != 2 {
			return nil, fmt.Errorf("guard count args = %d, want 2", len(args))
		}
		scopeID, ok := args[0].(string)
		if !ok {
			return nil, fmt.Errorf("guard count scope_id type = %T, want string", args[0])
		}
		generationID, ok := args[1].(string)
		if !ok {
			return nil, fmt.Errorf("guard count generation_id type = %T, want string", args[1])
		}
		collector, total, files := proofGuardFactCounts(database.state.facts, scopeID, generationID)
		return newProofRows([][]any{{collector, total, files}}), nil
	case query == countFactsQuery:
		// The destructive-successor guard's prior fact count (#7926):
		// matched by identity with the production constant so it cannot
		// fall through to the generic fact-listing branch below, whose
		// 16-column rows do not scan into a count.
		if len(args) != 2 {
			return nil, fmt.Errorf("count facts args = %d, want 2", len(args))
		}
		scopeID, ok := args[0].(string)
		if !ok {
			return nil, fmt.Errorf("count facts scope_id type = %T, want string", args[0])
		}
		generationID, ok := args[1].(string)
		if !ok {
			return nil, fmt.Errorf("count facts generation_id type = %T, want string", args[1])
		}
		return newProofRows([][]any{{proofFactCount(database.state.facts, scopeID, generationID)}}), nil
	case strings.Contains(query, "FROM fact_records"):
		if len(args) != 2 {
			return nil, fmt.Errorf("list facts args = %d, want 2", len(args))
		}
		scopeID, _ := args[0].(string)
		generationID, _ := args[1].(string)
		return newProofRows(proofFactRows(database.state.facts, scopeID, generationID)), nil
	// #10879 phase 1: terminal statements report the main-table match
	// count through QueryContext instead of ExecContext. They carry the
	// same arg vectors as the Exec arms above, so they apply the same
	// state transitions and report matched=1. These arms precede the
	// claim arm: terminal statements also name the reducer stage.
	case strings.Contains(query, "stage = 'reducer'") && strings.Contains(query, "SET status = 'succeeded'") && strings.Contains(query, "AS matched"):
		if len(args) != 4 {
			return nil, fmt.Errorf("reducer ack args = %d, want 4", len(args))
		}
		if _, err := database.updateWorkItemStatusByID(args[1].(string), args[2].(string), "succeeded"); err != nil {
			return nil, err
		}
		return newProofRows([][]any{{int64(1)}}), nil
	case strings.Contains(query, "stage = 'reducer'") && strings.Contains(query, "SET status = 'retrying'") && strings.Contains(query, "AS matched"):
		if len(args) != 8 {
			return nil, fmt.Errorf("reducer retry args = %d, want 8", len(args))
		}
		if _, err := database.retryReducerWork(args[5].(string), args[6].(string), args[4].(time.Time)); err != nil {
			return nil, err
		}
		return newProofRows([][]any{{int64(1)}}), nil
	case strings.Contains(query, "stage = 'reducer'") && strings.Contains(query, "SET status = 'dead_letter'") && strings.Contains(query, "AS matched"):
		if len(args) != 7 {
			return nil, fmt.Errorf("reducer fail args = %d, want 7", len(args))
		}
		if _, err := database.updateWorkItemStatusByID(args[4].(string), args[5].(string), "dead_letter"); err != nil {
			return nil, err
		}
		return newProofRows([][]any{{int64(1)}}), nil
	case query == pgshared.SourceClaimableSignalQuery || query == pgshared.SourceBackpressureLatchQuery:
		// The proof domain seeds no source pacing state (#10882): the
		// status section reads as absent. This arm precedes the claim arm
		// because the signal query also names the reducer stage.
		return newProofRows(nil), nil
	case strings.Contains(query, "stage = 'reducer'"):
		// Since #12918 every reducer claim runs the batch statement:
		// $1 now, $2 domains, $3 lease owner, $4 claim_until, $5 limit.
		if len(args) != 5 {
			return nil, fmt.Errorf("reducer claim args = %d, want 5", len(args))
		}
		return database.claimReducerWork(args[0].(time.Time), args[2].(string), args[3].(time.Time))
	case strings.Contains(query, "stage = 'projector'"):
		if len(args) != 4 {
			return nil, fmt.Errorf("projector claim args = %d, want 4", len(args))
		}
		sourceSystem, _ := args[3].(string)
		return database.claimProjectorWork(args[0].(time.Time), args[1].(string), args[2].(time.Time), sourceSystem)
	case strings.Contains(query, "FROM repository_selection_observations"):
		// The proof domain seeds no selection observations (#8454): the
		// counts read serves the zero section, which renders as absent.
		return newProofRows(nil), nil
	default:
		if isWorkflowCoordinatorStatusQuery(query) {
			return newProofRows(nil), nil
		}
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
}

func (database *proofDomainDB) claimProjectorWork(
	now time.Time,
	leaseOwner string,
	claimUntil time.Time,
	sourceSystem string,
) (db.Rows, error) {
	for key, item := range database.state.workItems {
		if item.stage != "projector" || (item.status != "pending" && item.status != "retrying") {
			continue
		}
		if !item.visibleAt.IsZero() && item.visibleAt.After(now) {
			continue
		}
		scopeRow, ok := database.state.scopes[item.scopeID]
		if !ok {
			return nil, fmt.Errorf("scope %q not found", item.scopeID)
		}
		if sourceSystem != "" && scopeRow.SourceSystem != sourceSystem {
			continue
		}
		item.status = "claimed"
		item.attemptCount++
		item.leaseOwner = leaseOwner
		item.claimUntil = claimUntil
		item.updatedAt = now
		database.state.workItems[key] = item

		generationRow, ok := database.state.generations[item.generationID]
		if !ok {
			return nil, fmt.Errorf("generation %q not found", item.generationID)
		}

		return newProofRows([][]any{{
			scopeRow.ScopeID,
			scopeRow.SourceSystem,
			string(scopeRow.ScopeKind),
			scopeRow.ParentScopeID,
			database.state.activeGenerations[scopeRow.ScopeID],
			proofPreviousGenerationExists(database.state.generations, scopeRow.ScopeID, generationRow.GenerationID),
			string(scopeRow.CollectorKind),
			scopeRow.PartitionKey,
			generationRow.GenerationID,
			item.attemptCount,
			item.admissionWaitAttempts,
			item.sourcePacedWaits,
			// replay_attempt_baseline (#11182): this harness never replays
			// a projector row, so the baseline stays at its default 0.
			0,
			generationRow.ObservedAt,
			generationRow.IngestedAt,
			string(generationRow.Status),
			string(generationRow.TriggerKind),
			generationRow.FreshnessHint,
			mustMarshalProofMetadata(scopeRow.Metadata),
			// claimed.work_item_id (#11185), the row the claim fences on.
			item.workItemID,
		}}), nil
	}

	return newProofRows(nil), nil
}

func proofPreviousGenerationExists(
	generations map[string]scope.ScopeGeneration,
	scopeID string,
	currentGenerationID string,
) bool {
	for generationID, generation := range generations {
		if generationID != currentGenerationID && generation.ScopeID == scopeID {
			return true
		}
	}
	return false
}

func (database *proofDomainDB) claimReducerWork(now time.Time, leaseOwner string, claimUntil time.Time) (db.Rows, error) {
	for key, item := range database.state.workItems {
		if item.stage != "reducer" || (item.status != "pending" && item.status != "retrying") {
			continue
		}
		if !item.visibleAt.IsZero() && item.visibleAt.After(now) {
			continue
		}
		item.status = "claimed"
		item.attemptCount++
		item.leaseOwner = leaseOwner
		item.claimUntil = claimUntil
		item.updatedAt = now
		database.state.workItems[key] = item
		database.reducerClaims++
		return newProofRows([][]any{{
			item.workItemID,
			item.scopeID,
			item.generationID,
			item.domain,
			item.attemptCount,
			// replay_attempt_baseline: this harness never replays dead letters,
			// so the baseline stays 0.
			int64(0),
			// container_image_identity_claim_epoch: this harness never
			// exercises the container_image_identity domain, so the epoch
			// stays at its zero opt-out value.
			int64(0),
			item.createdAt,
			item.visibleAt,
			// cycle_started_at: this harness never exercises reopen, so it
			// always equals created_at, matching COALESCE(reopened_at,
			// created_at) with reopened_at NULL.
			item.createdAt,
			// claimed_at: the claim lands now.
			now,
			// #11075: failure evidence rides the claim; the proof domain
			// never produces a prior verdict, so all three stay empty.
			"",
			"",
			"",
			// #11615: the proof domain never requeues, so the reason stays
			// NULL and reads as legacy_unclassified.
			nil,
			item.payload,
		}}), nil
	}

	return newProofRows(nil), nil
}

func TestProofDomainHarnessCountFactsRejectsNonStringArgs(t *testing.T) {
	t.Parallel()

	database := newProofDomainDB(t, time.Now())
	if _, err := database.QueryContext(context.Background(), countFactsQuery, 123, 456); err == nil {
		t.Fatal("QueryContext(countFactsQuery, non-string args) error = nil, want a type error: silent empty strings would read as an empty prior")
	}
}

// proofUnchangedGenerationCandidateRows answers the duplicate-check candidate
// read from state: the scope's active generation, the only candidate the
// proof domain models.
func proofUnchangedGenerationCandidateRows(state proofState, args []any) (db.Rows, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("active generation freshness args = %d, want 1", len(args))
	}
	activeGenerationID := state.activeGenerations[args[0].(string)]
	if activeGenerationID == "" {
		return newProofRows(nil), nil
	}
	generation, ok := state.generations[activeGenerationID]
	if !ok {
		return newProofRows(nil), nil
	}
	return newProofRows([][]any{{
		generation.GenerationID,
		generation.FreshnessHint,
		generation.SourceCommitSHA,
		string(generation.Status),
		false, // stream_dropped
		true,
	}}), nil
}

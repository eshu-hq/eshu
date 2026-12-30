// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

type proofDomainTx struct {
	database *proofDomainDB
	state    proofState
}

func (tx *proofDomainTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	_ = ctx
	switch {
	case strings.Contains(query, "pg_advisory_xact_lock"):
		return proofResult{}, nil
	case strings.Contains(query, "UPDATE scope_generations") && strings.Contains(query, "status = 'superseded'"):
		scopeID := args[1].(string)
		generationID := args[2].(string)
		for key, generation := range tx.state.generations {
			if generation.ScopeID != scopeID || generation.GenerationID == generationID {
				continue
			}
			if generation.Status != scope.GenerationStatusActive {
				continue
			}
			generation.Status = scope.GenerationStatusSuperseded
			tx.state.generations[key] = generation
		}
		return proofResult{}, nil
	case strings.Contains(query, "UPDATE scope_generations") && strings.Contains(query, "activated_at = COALESCE"):
		scopeID := args[1].(string)
		generationID := args[2].(string)
		for key, generation := range tx.state.generations {
			if generation.ScopeID != scopeID || generation.GenerationID != generationID {
				continue
			}
			generation.Status = scope.GenerationStatusActive
			tx.state.generations[key] = generation
		}
		return proofResult{}, nil
	case strings.Contains(query, "UPDATE ingestion_scopes") && strings.Contains(query, "active_generation_id = $3"):
		scopeID := args[1].(string)
		generationID := args[2].(string)
		tx.state.activeGenerations[scopeID] = generationID
		tx.state.scopeStatuses[scopeID] = string(scope.GenerationStatusActive)
		return proofResult{}, nil
	case strings.Contains(query, "WHERE stage = 'projector'") && strings.Contains(query, "status = 'succeeded'"):
		for key, item := range tx.state.workItems {
			if item.stage != "projector" || item.scopeID != args[1].(string) || item.generationID != args[2].(string) ||
				item.leaseOwner != args[3].(string) || item.attemptCount != args[4].(int) {
				continue
			}
			item.status = "succeeded"
			item.updatedAt = tx.database.now
			item.leaseOwner = ""
			item.claimUntil = time.Time{}
			tx.state.workItems[key] = item
			return proofResult{}, nil
		}
		return nil, fmt.Errorf("projector work item not found for scope=%s generation=%s", args[1].(string), args[2].(string))
	case strings.Contains(query, "INSERT INTO ingestion_scopes"):
		proofApplyIngestionScopeUpsert(tx.state, args)
		return proofResult{}, nil
	case strings.Contains(query, "INSERT INTO scope_generations"):
		generation := scope.ScopeGeneration{
			GenerationID:    args[0].(string),
			ScopeID:         args[1].(string),
			TriggerKind:     scope.TriggerKind(args[2].(string)),
			FreshnessHint:   stringFromAny(args[3]),
			SourceCommitSHA: stringFromAny(args[4]),
			IsDelta:         args[5].(bool),
			ObservedAt:      args[6].(time.Time).UTC(),
			IngestedAt:      args[7].(time.Time).UTC(),
			Status:          scope.GenerationStatus(args[8].(string)),
		}
		if existing, ok := tx.state.generations[generation.GenerationID]; ok && existing.Status == scope.GenerationStatusActive && generation.Status == scope.GenerationStatusPending && existing.FreshnessHint == generation.FreshnessHint {
			generation.Status = existing.Status
			generation.ObservedAt = existing.ObservedAt
			generation.IngestedAt = existing.IngestedAt
		}
		tx.state.generations[generation.GenerationID] = generation
		return proofResult{}, nil
	case strings.Contains(query, "INSERT INTO fact_work_items") && strings.Contains(query, "'projector'"):
		workItemID := args[0].(string)
		if _, exists := tx.state.workItems[workItemID]; exists {
			return proofResult{}, nil
		}
		workItem := proofWorkItem{
			workItemID:   workItemID,
			stage:        "projector",
			domain:       args[3].(string),
			status:       "pending",
			attemptCount: 0,
			scopeID:      args[1].(string),
			generationID: args[2].(string),
			visibleAt:    args[4].(time.Time).UTC(),
			createdAt:    args[4].(time.Time).UTC(),
			updatedAt:    args[4].(time.Time).UTC(),
		}
		tx.state.workItems[workItem.workItemID] = workItem
		return proofResult{}, nil
	case strings.Contains(query, "DELETE FROM relationship_reference_candidate_keys"):
		return proofResult{}, nil
	case strings.Contains(query, "INSERT INTO activation_obligations"):
		// #7584: Ack's one-row obligation insert; the proof-domain flows do
		// not consume obligations.
		return proofResult{}, nil
	case strings.Contains(query, "INSERT INTO producer_activation_obligations"):
		// #7635: Ack's producer obligation insert; the proof-domain flows
		// do not consume obligations.
		return proofResult{}, nil
	case strings.Contains(query, "set_config('lock_timeout'"):
		return proofResult{}, nil
	case query == projectorqueue.BumpProjectorMarkerFenceQuery:
		// #7819: the proof domain models no claim fence and no concurrent
		// claimer, so the marker's fence bump is a no-op.
		return proofResult{}, nil
	case strings.Contains(query, "set_config('eshu.package_manifest_consumption_keys_writer'"):
		return proofResult{}, nil
	case strings.Contains(query, "DELETE FROM package_manifest_consumption_keys"):
		return proofResult{}, nil
	case strings.Contains(query, "INSERT INTO package_manifest_consumption_keys"):
		return proofResult{}, nil
	case strings.Contains(query, "DELETE FROM package_registry_identity_keys"):
		return proofResult{}, nil
	case strings.Contains(query, "INSERT INTO package_registry_identity_keys"):
		return proofResult{}, nil
	case strings.Contains(query, "INSERT INTO relationship_reference_candidate_keys"):
		return proofResult{}, nil
	// #10875: the commit path refreshes the security-alert key sidecar in
	// the same transaction. The proof domain never reads the keyed reader,
	// so both statements are no-ops here, mirroring the manifest/registry
	// key pairs above.
	case strings.Contains(query, "DELETE FROM security_alert_reconciliation_keys"):
		return proofResult{}, nil
	case strings.Contains(query, "INSERT INTO security_alert_reconciliation_keys"):
		return proofResult{}, nil
	case strings.Contains(query, "INSERT INTO argocd_manifest_scope_index"):
		return proofResult{}, nil
	case strings.Contains(query, "INSERT INTO relationship_evidence_facts"):
		details := parseJSONBytes(args[10])
		tx.state.evidenceFacts[args[0].(string)] = evidenceRecord{
			generationID:   args[1].(string),
			evidenceKind:   args[2].(string),
			relType:        args[3].(string),
			sourceRepoID:   nullableToString(args[4]),
			targetRepoID:   nullableToString(args[5]),
			sourceEntityID: nullableToString(args[6]),
			targetEntityID: nullableToString(args[7]),
			confidence:     args[8].(float64),
			rationale:      args[9].(string),
			details:        details,
		}
		return proofResult{}, nil
	case strings.Contains(query, "pg_notify"):
		return proofResult{}, nil
	default:
		return nil, fmt.Errorf("unexpected tx exec query: %s", query)
	}
}

func (tx *proofDomainTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	switch {
	// #10876: the activation reopens parked waits in the same transaction.
	// No waits are parked in the proof domain, so the wake is a no-op
	// (0, 0). Matched by the waiting-table name plus the reopen CTE so a
	// genuinely unknown statement still falls through to the error below.
	case strings.Contains(query, "reducer_waiting_items") && strings.Contains(query, "reopened"):
		return newProofRows([][]any{{int64(0), int64(0)}}), nil
	// #11016: the in-tx terminal-wait probe lists parked generation_active
	// waits on terminal generations. No waits are parked in the proof
	// domain, so it answers zero keys; exact constant so a genuinely
	// unknown statement still falls through to the error below.
	case query == reducerqueue.TerminalGenerationActiveWaitKeysQuery:
		return newProofRows(nil), nil
	case query == setGenerationFetchTimeoutQuery:
		// #11432 per-page statement timeout: the loader closes the returned
		// row without scanning.
		return newProofRows(nil), nil
	case query == projectorqueue.DeltaBaselineFenceQuery:
		return newProofRows(proofDeltaBaselineFenceRows(tx.state, args)), nil
	case query == unchangedGenerationCandidateQuery:
		// The guard's in-tx recheck (#8750 window) reads the transaction's
		// own view, which holds the same committed state as the base.
		return proofUnchangedGenerationCandidateRows(tx.state, args)
	case query == projectorqueue.MarkProjectionWriteStartedQuery:
		return newProofRows(proofMarkProjectionWriteStartedRows(tx.state, args)), nil
	case query == projectorqueue.LockProjectorMarkerFenceQuery:
		// #7819: the proof domain models no claim fence and no concurrent
		// claimer, so the marker's fence lock always finds its row.
		return newProofRows([][]any{{int64(0)}}), nil
	case query == backfill.ListKeyedUnconditionalMarkerCandidateKeysQuery:
		return newProofRows(nil), nil
	case query == backfill.ListKeyedCatalogAnchorCandidateKeysQuery:
		rows := proofLatestRelationshipFactRows(tx.state)
		keys := make([][]any, 0, len(rows))
		for _, row := range rows {
			keys = append(keys, []any{row[0], row[1], row[2]})
		}
		return newProofRows(keys), nil
	case query == backfill.HydratePartitionRelationshipFactRecordsQuery:
		return newProofRows(proofLatestRelationshipFactRows(tx.state)), nil
	case isProofLatestRelationshipFactQuery(query):
		return newProofRows(proofLatestRelationshipFactRows(tx.state)), nil
	case strings.Contains(query, "FROM fact_records") && strings.Contains(query, "fact_kind = 'repository'"):
		return newProofRows(proofRepositoryCatalogRows(tx.state.facts)), nil
	case strings.Contains(query, "INSERT INTO fact_records") && strings.Contains(query, "RETURNING fact_id"):
		accepted, err := proofUpsertFactRecordsReturningAccepted(tx.state.facts, args)
		if err != nil {
			return nil, err
		}
		return newProofRows(accepted), nil
	case query == listActiveContainerImageIdentityFactsQuery:
		// #12035/#13184: streaming container-image identity reads run inside a
		// REPEATABLE READ READ ONLY snapshot, so serve active non-tombstone
		// facts from the transaction's snapshot state.
		return newProofRows(
			proofActiveGenerationFactRows(tx.state, true, nil),
		), nil
	case strings.Contains(query, "FROM fact_records"):
		// #11432 keyset generation-fact pages: the loader pages on the
		// read-only snapshot, so the transaction's own view serves the
		// first page (scope, generation, limit) and cursor pages (scope,
		// generation, observed_at, fact_id, limit). This case stays after
		// the repository-catalog arm above so the catalog keeps its
		// two-column shape.
		rows, err := proofFactPageRows(tx.state.facts, args)
		if err != nil {
			return nil, err
		}
		return newProofRows(rows), nil
	case strings.Contains(query, "WITH gate AS") && strings.Contains(query, "INSERT INTO ingestion_scopes"):
		// The proof domain models no retirement tombstone, so the folded
		// marker gate always admits (#7766). The scope write rides along:
		// apply it to the proof state exactly as the pre-gate exec did.
		proofApplyIngestionScopeUpsert(tx.state, args)
		return newProofRows([][]any{{nil, nil}}), nil
	default:
		return nil, errors.New("unexpected query in transaction")
	}
}

// proofApplyIngestionScopeUpsert applies the scope upsert's write to the
// proof state, exactly as the pre-gate exec did. Both the legacy exec case
// and the folded gate query case call it: the statement moved from Exec to
// Query when #7766 folded the retirement marker gate into it, but the write
// it carries is unchanged.
func proofApplyIngestionScopeUpsert(state proofState, args []any) {
	metadata := map[string]string{}
	if payload, err := payloadstore.UnmarshalPayload(args[11].([]byte)); err == nil {
		for key, value := range payload {
			if text, ok := value.(string); ok && text != "" {
				metadata[key] = text
			}
		}
	}
	scopeID := args[0].(string)
	incomingStatus := args[9].(string)
	incomingActiveGenerationID := stringFromAny(args[10])
	if existingActiveGenerationID := state.activeGenerations[scopeID]; existingActiveGenerationID != "" && incomingActiveGenerationID == "" && incomingStatus == "pending" {
		incomingStatus = state.scopeStatuses[scopeID]
		incomingActiveGenerationID = existingActiveGenerationID
	}
	scopeValue := scope.IngestionScope{
		ScopeID:       scopeID,
		ScopeKind:     scope.ScopeKind(args[1].(string)),
		SourceSystem:  args[2].(string),
		ParentScopeID: stringFromAny(args[4]),
		CollectorKind: scope.CollectorKind(args[5].(string)),
		PartitionKey:  args[6].(string),
		Metadata:      metadata,
	}
	state.scopes[scopeValue.ScopeID] = scopeValue
	state.scopeStatuses[scopeValue.ScopeID] = incomingStatus
	if incomingActiveGenerationID != "" {
		state.activeGenerations[scopeValue.ScopeID] = incomingActiveGenerationID
	}
}

// proofUpsertFactRecordsReturningAccepted simulates the production
// upsertFactBatchSuffixReturningFactID upsert against the in-memory proof
// state: a fact_id is accepted (returned) when it is new or its incoming
// fencing_token is >= the currently stored token, mirroring
// "WHERE fact_records.fencing_token <= EXCLUDED.fencing_token" (issue #4444).
// A fenced-out fact_id is neither written to state.facts nor returned, so
// callers that filter afterBatch by the returned set see the same
// derived-evidence behavior the real guarded UPSERT produces.
func proofUpsertFactRecordsReturningAccepted(state map[string]facts.Envelope, args []any) ([][]any, error) {
	if len(args)%columnsPerFactRow != 0 {
		return nil, fmt.Errorf("fact batch args = %d, not a multiple of %d", len(args), columnsPerFactRow)
	}

	var accepted [][]any
	for off := 0; off < len(args); off += columnsPerFactRow {
		a := args[off : off+columnsPerFactRow]
		payload, err := payloadstore.UnmarshalPayload(a[16].([]byte))
		if err != nil {
			return nil, err
		}
		envelope := facts.Envelope{
			FactID:           a[0].(string),
			ScopeID:          a[1].(string),
			GenerationID:     a[2].(string),
			FactKind:         a[3].(string),
			StableFactKey:    a[4].(string),
			SchemaVersion:    a[5].(string),
			CollectorKind:    a[6].(string),
			FencingToken:     a[7].(int64),
			SourceConfidence: a[8].(string),
			ObservedAt:       a[13].(time.Time).UTC(),
			IsTombstone:      a[15].(bool),
			Payload:          payload,
			SourceRef: facts.Ref{
				SourceSystem:   a[9].(string),
				ScopeID:        a[1].(string),
				GenerationID:   a[2].(string),
				FactKey:        a[10].(string),
				SourceURI:      stringFromAny(a[11]),
				SourceRecordID: stringFromAny(a[12]),
			},
		}

		if existing, ok := state[envelope.FactID]; ok && existing.FencingToken > envelope.FencingToken {
			continue // fenced out: stale fencing_token loses the WHERE guard
		}
		state[envelope.FactID] = envelope
		accepted = append(accepted, []any{envelope.FactID})
	}

	return accepted, nil
}

func (tx *proofDomainTx) Commit() error {
	tx.database.state = tx.state
	return nil
}

// proofFactPageRows serves one #11432 generation-fact page from harness
// state: the first page carries (scope_id, generation_id, limit) and cursor
// pages carry (scope_id, generation_id, observed_at, fact_id, limit). Rows
// come back in (observed_at, fact_id) order like the production ORDER BY so
// the loader's cursor advances exactly as it does on Postgres.
func proofFactPageRows(input map[string]facts.Envelope, args []any) ([][]any, error) {
	if len(args) != 3 && len(args) != 5 {
		return nil, fmt.Errorf("list facts page args = %d, want 3 or 5", len(args))
	}
	scopeID, ok := args[0].(string)
	if !ok {
		return nil, fmt.Errorf("list facts page scope_id type = %T, want string", args[0])
	}
	generationID, ok := args[1].(string)
	if !ok {
		return nil, fmt.Errorf("list facts page generation_id type = %T, want string", args[1])
	}
	var cursorObserved time.Time
	var cursorFactID string
	limitArg := args[2]
	if len(args) == 5 {
		cursorObserved, ok = args[2].(time.Time)
		if !ok {
			return nil, fmt.Errorf("list facts page observed_at type = %T, want time.Time", args[2])
		}
		cursorFactID, ok = args[3].(string)
		if !ok {
			return nil, fmt.Errorf("list facts page fact_id type = %T, want string", args[3])
		}
		limitArg = args[4]
	}
	limit, ok := limitArg.(int)
	if !ok {
		return nil, fmt.Errorf("list facts page limit type = %T, want int", limitArg)
	}
	matched := make([]facts.Envelope, 0, len(input))
	for _, envelope := range input {
		if envelope.ScopeID != scopeID || envelope.GenerationID != generationID {
			continue
		}
		if len(args) == 5 && !afterFactCursor(envelope, cursorObserved, cursorFactID) {
			continue
		}
		matched = append(matched, envelope)
	}
	slices.SortFunc(matched, func(a, b facts.Envelope) int {
		if a.ObservedAt.Equal(b.ObservedAt) {
			return strings.Compare(a.FactID, b.FactID)
		}
		if a.ObservedAt.Before(b.ObservedAt) {
			return -1
		}
		return 1
	})
	if len(matched) > limit {
		matched = matched[:limit]
	}
	rows := make([][]any, 0, len(matched))
	for _, envelope := range matched {
		payload, _ := json.Marshal(envelope.Payload)
		rows = append(rows, proofFactEnvelopeRow(envelope, payload))
	}
	return rows, nil
}

// afterFactCursor reports whether the envelope sorts strictly after the
// (observed_at, fact_id) page cursor.
func afterFactCursor(envelope facts.Envelope, cursorObserved time.Time, cursorFactID string) bool {
	if envelope.ObservedAt.After(cursorObserved) {
		return true
	}
	return envelope.ObservedAt.Equal(cursorObserved) && envelope.FactID > cursorFactID
}

func (tx *proofDomainTx) Rollback() error { return nil }

// isProofLatestRelationshipFactQuery matches the latest-generation
// content/file/relationship fact reads served by proofLatestRelationshipFactRows,
// covering both the #11986 scope-bounded LATERAL statements and any remaining
// LatestGenerationCTE-based queries. Routing on stable query-structure tokens
// rather than exact full-text equality avoids silently falling through to the
// generic FROM fact_records fallback if whitespace or projection formatting shifts.
func isProofLatestRelationshipFactQuery(query string) bool {
	if strings.Contains(query, "WITH latest_generations AS") {
		return true
	}
	return strings.Contains(query, "fact_records AS fact") &&
		strings.Contains(query, "JOIN LATERAL (") &&
		strings.Contains(query, "latest_gen.generation_id") &&
		!strings.Contains(query, "fact_kind = 'repository'")
}

// isFakeTxDefaultLatestGenerationQuery matches the latest-generation read
// queries that fakeTx answers with an empty row set when no explicit staged
// response is present.
func isFakeTxDefaultLatestGenerationQuery(query string) bool {
	if isProofLatestRelationshipFactQuery(query) {
		return true
	}
	switch query {
	case backfill.ActiveScopeGenerationPartitionsQuery,
		backfill.ActiveRepositoryGenerationsQuery,
		resolveRepoActiveGenerationsQuery,
		repositoryFreshnessResolveQuery:
		return true
	default:
		return false
	}
}

func TestProofLatestRelationshipFactQueryRouting(t *testing.T) {
	t.Parallel()
	for name, query := range map[string]string{
		"anchor_unpaged":  backfill.ListOnboardedRepoScopedRelationshipFactRecordsQuery,
		"anchor_first":    backfill.ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery,
		"anchor_cursor":   backfill.ListOnboardedRepoScopedRelationshipFactRecordsCursorPageQuery,
		"argocd_unpaged":  backfill.ListArgoCDGeneratorConfigFactRecordsQuery,
		"argocd_first":    backfill.ListArgoCDGeneratorConfigFactRecordsFirstPageQuery,
		"argocd_cursor":   backfill.ListArgoCDGeneratorConfigFactRecordsCursorPageQuery,
		"whitespace_edit": "\n" + backfill.ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery + "  \n",
	} {
		if !isProofLatestRelationshipFactQuery(query) {
			t.Fatalf("%s must route to isProofLatestRelationshipFactQuery", name)
		}
	}
	for name, query := range map[string]string{
		"repo_resolver":  resolveRepoActiveGenerationsQuery,
		"repo_freshness": repositoryFreshnessResolveQuery,
		"generic_fact":   "SELECT fact_id FROM fact_records WHERE scope_id = $1 AND generation_id = $2",
		"active_repo":    listActiveRepositoryFactsQuery,
	} {
		if isProofLatestRelationshipFactQuery(query) {
			t.Fatalf("%s must not route to isProofLatestRelationshipFactQuery", name)
		}
	}
}

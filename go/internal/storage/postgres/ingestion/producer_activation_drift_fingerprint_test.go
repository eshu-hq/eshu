// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/activation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type producerSettleFakeResult int64

func (r producerSettleFakeResult) LastInsertId() (int64, error) { return 0, nil }
func (r producerSettleFakeResult) RowsAffected() (int64, error) { return int64(r), nil }

type producerSettleFakeRows struct {
	rows  [][]any
	index int
}

func (r *producerSettleFakeRows) Next() bool { return r.index < len(r.rows) }

func (r *producerSettleFakeRows) Scan(dest ...any) error {
	if r.index >= len(r.rows) {
		return errors.New("scan called past end")
	}
	row := r.rows[r.index]
	r.index++
	if len(dest) != len(row) {
		return errors.New("destination count mismatch")
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *sql.NullString:
			*target = row[i].(sql.NullString)
		case *string:
			*target = row[i].(string)
		case *int64:
			*target = row[i].(int64)
		case *bool:
			*target = row[i].(bool)
		default:
			return errors.New("unsupported scan target")
		}
	}
	return nil
}

func (r *producerSettleFakeRows) Err() error   { return nil }
func (r *producerSettleFakeRows) Close() error { return nil }

type producerSettleExecCall struct {
	query string
	args  []any
}

type producerSettleFakeTx struct {
	activeGeneration      string
	obligation            activation.ProducerObligation
	carriesEvidence       *bool
	leaseExpired          bool
	dependentsByDom       map[string][]string
	driftConfigDependents []string
	configDependentsByDom map[string][]string
	reopenRows            map[string]int64
	deleteErr             error

	queryCalls []string
	execCalls  []producerSettleExecCall
	committed  bool
	rolledBack bool
}

func (tx *producerSettleFakeTx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	tx.queryCalls = append(tx.queryCalls, query)
	if strings.Contains(query, "fact_records") || strings.Contains(query, "scope_replay_floor") {
		return nil, errors.New("forbidden fact_records/scope_replay_floor scan inside settle write tx: " + query)
	}
	switch {
	case strings.Contains(query, "FROM ingestion_scopes") && strings.Contains(query, "FOR NO KEY UPDATE"):
		return &producerSettleFakeRows{rows: [][]any{{sql.NullString{String: tx.activeGeneration, Valid: true}}}}, nil
	case strings.Contains(query, "SELECT EXISTS") && strings.Contains(query, "FROM producer_activation_obligations"):
		return &producerSettleFakeRows{rows: [][]any{{!tx.leaseExpired}}}, nil
	case strings.Contains(query, "FROM producer_activation_obligations") && strings.Contains(query, "FOR NO KEY UPDATE"):
		return &producerSettleFakeRows{rows: [][]any{{
			tx.obligation.LeaseToken, tx.obligation.LeaseOwner, string(activation.StateLeased), !tx.leaseExpired,
		}}}, nil
	default:
		return nil, errors.New("unexpected tx query: " + query)
	}
}

func (tx *producerSettleFakeTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	tx.execCalls = append(tx.execCalls, producerSettleExecCall{query: query, args: append([]any(nil), args...)})
	switch {
	case strings.Contains(query, "set_config('lock_timeout'"):
		return producerSettleFakeResult(1), nil
	case strings.Contains(query, "UPDATE fact_work_items"):
		id, _ := args[1].(string)
		return producerSettleFakeResult(tx.reopenRows[id]), nil
	case strings.Contains(query, "DELETE FROM aws_drift_reopen_fingerprints"):
		if tx.deleteErr != nil {
			return nil, tx.deleteErr
		}
		return producerSettleFakeResult(1), nil
	case strings.Contains(query, "UPDATE producer_activation_obligations"):
		return producerSettleFakeResult(1), nil
	case strings.Contains(query, "pg_notify"):
		return producerSettleFakeResult(1), nil
	default:
		return nil, errors.New("unexpected exec: " + query)
	}
}

func (tx *producerSettleFakeTx) Commit() error {
	tx.committed = true
	return nil
}

func (tx *producerSettleFakeTx) Rollback() error {
	tx.rolledBack = true
	return nil
}

type producerSettleFakeDB struct {
	tx         *producerSettleFakeTx
	beginCalls int
	queries    []string
}

func (f *producerSettleFakeDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	if f.beginCalls > 0 {
		return nil, errors.New("Phase 1 read query ran after BeginProducerSettle: " + query)
	}
	f.queries = append(f.queries, query)
	switch {
	case strings.Contains(query, "AND work.domain = $1"):
		domain, _ := args[0].(string)
		if strings.Contains(query, "split_part(state_fact.scope_id") {
			ids := f.tx.configDependentsByDom[domain]
			if len(ids) == 0 && domain == string(reducer.DomainAWSCloudRuntimeDrift) {
				ids = f.tx.driftConfigDependents
			}
			out := make([][]any, 0, len(ids))
			for _, id := range ids {
				out = append(out, []any{id})
			}
			return &producerSettleFakeRows{rows: out}, nil
		}
		ids := f.tx.dependentsByDom[domain]
		out := make([][]any, 0, len(ids))
		for _, id := range ids {
			out = append(out, []any{id})
		}
		return &producerSettleFakeRows{rows: out}, nil
	case strings.Contains(query, "SELECT EXISTS") && strings.Contains(query, "FROM fact_records AS fact"):
		carries := true
		if f.tx.carriesEvidence != nil {
			carries = *f.tx.carriesEvidence
		}
		return &producerSettleFakeRows{rows: [][]any{{carries}}}, nil
	case strings.Contains(query, "SELECT keys.repo_key, keys.tag, keys.digest"):
		return &producerSettleFakeRows{}, nil
	case strings.Contains(query, "SELECT DISTINCT state_fact.payload->'attributes'->>'arn'"):
		return &producerSettleFakeRows{rows: [][]any{{sql.NullString{String: "arn:aws:ec2:us-east-1:123456789012:instance/i-1", Valid: true}}}}, nil
	case strings.Contains(query, "backend.value->>'backend_kind'"):
		return &producerSettleFakeRows{}, nil
	default:
		return nil, errors.New("unexpected non-tx query: " + query)
	}
}

func (f *producerSettleFakeDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected non-tx exec")
}

func (f *producerSettleFakeDB) Begin(context.Context) (db.Transaction, error) {
	f.beginCalls++
	return f.tx, nil
}

func assertNoFactScansInProducerSettleTx(t *testing.T, txQueries []string) {
	t.Helper()
	for _, query := range txQueries {
		if strings.Contains(query, "fact_records") || strings.Contains(query, "scope_replay_floor") {
			t.Fatalf("settle write tx ran read-only scan inside BeginProducerSettle:\n%s", query)
		}
	}
}

func deletedFingerprintWorkItemIDs(calls []producerSettleExecCall) []string {
	var ids []string
	for _, call := range calls {
		if strings.Contains(call.query, "DELETE FROM aws_drift_reopen_fingerprints") && len(call.args) == 1 {
			if id, ok := call.args[0].(string); ok {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// TestSettleClaimedProducerActivationClearsAWSDriftReopenFingerprint pins the
// #7635 + #10878 interaction: reopening a succeeded aws_cloud_runtime_drift
// work item on Terraform state activation must delete its
// aws_drift_reopen_fingerprints row inside the settle transaction so
// AWSDriftIncrementalPlanner cannot skip the reopened run as input_unchanged.
// Non-drift domains and un-reopened drift items must not issue a delete.
func TestSettleClaimedProducerActivationClearsAWSDriftReopenFingerprint(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.November, 24, 12, 0, 0, 0, time.UTC)
	work := activation.ProducerObligation{
		ScopeID:      "state_snapshot:s3:prod",
		GenerationID: "gen-state-2",
		LeaseOwner:   "test-owner",
		LeaseToken:   7,
		LeaseUntil:   now.Add(time.Minute),
		CreatedAt:    now,
	}

	t.Run("reopened drift item clears fingerprint; non-drift domain does not", func(t *testing.T) {
		t.Parallel()
		tx := &producerSettleFakeTx{
			activeGeneration: work.GenerationID,
			obligation:       work,
			dependentsByDom: map[string][]string{
				string(reducer.DomainKubernetesCorrelationMaterialization): {"work-k8s-1"},
				string(reducer.DomainAWSCloudRuntimeDrift):                 {"work-aws-drift-1"},
			},
			reopenRows: map[string]int64{
				"work-k8s-1":       1,
				"work-aws-drift-1": 1,
			},
		}
		store := NewIngestionStore(&producerSettleFakeDB{tx: tx})
		store.Now = func() time.Time { return now }

		counts, outcome, err := store.SettleClaimedProducerActivation(t.Context(), work)
		if err != nil {
			t.Fatalf("SettleClaimedProducerActivation() error = %v, want nil", err)
		}
		if outcome != activation.ProducerCompleted {
			t.Fatalf("outcome = %q, want completed", outcome)
		}
		if !tx.committed {
			t.Fatal("tx.committed = false, want true")
		}
		if counts[string(reducer.DomainAWSCloudRuntimeDrift)] != 1 || counts[string(reducer.DomainKubernetesCorrelationMaterialization)] != 1 {
			t.Fatalf("counts = %v, want 1 drift + 1 k8s reopened", counts)
		}
		deleted := deletedFingerprintWorkItemIDs(tx.execCalls)
		if len(deleted) != 1 || deleted[0] != "work-aws-drift-1" {
			t.Fatalf("deleted aws_drift_reopen_fingerprints work_item_ids = %v, want [work-aws-drift-1]", deleted)
		}
	})

	t.Run("not-reopened drift item does not clear fingerprint", func(t *testing.T) {
		t.Parallel()
		tx := &producerSettleFakeTx{
			activeGeneration: work.GenerationID,
			obligation:       work,
			dependentsByDom: map[string][]string{
				string(reducer.DomainAWSCloudRuntimeDrift): {"work-aws-drift-already-open"},
			},
			reopenRows: map[string]int64{
				"work-aws-drift-already-open": 0,
			},
		}
		store := NewIngestionStore(&producerSettleFakeDB{tx: tx})
		store.Now = func() time.Time { return now }

		counts, outcome, err := store.SettleClaimedProducerActivation(t.Context(), work)
		if err != nil {
			t.Fatalf("SettleClaimedProducerActivation() error = %v, want nil", err)
		}
		if outcome != activation.ProducerCompleted {
			t.Fatalf("outcome = %q, want completed", outcome)
		}
		if counts[string(reducer.DomainAWSCloudRuntimeDrift)] != 0 {
			t.Fatalf("counts = %v, want 0 drift reopened", counts)
		}
		if deleted := deletedFingerprintWorkItemIDs(tx.execCalls); len(deleted) != 0 {
			t.Fatalf("deleted aws_drift_reopen_fingerprints work_item_ids = %v, want none when reopened=false", deleted)
		}
	})

	t.Run("delete error rolls back settle transaction", func(t *testing.T) {
		t.Parallel()
		tx := &producerSettleFakeTx{
			activeGeneration: work.GenerationID,
			obligation:       work,
			dependentsByDom: map[string][]string{
				string(reducer.DomainAWSCloudRuntimeDrift): {"work-aws-drift-err"},
			},
			reopenRows: map[string]int64{
				"work-aws-drift-err": 1,
			},
			deleteErr: errors.New("fingerprint delete failed"),
		}
		store := NewIngestionStore(&producerSettleFakeDB{tx: tx})
		store.Now = func() time.Time { return now }

		if _, _, err := store.SettleClaimedProducerActivation(t.Context(), work); err == nil {
			t.Fatal("SettleClaimedProducerActivation() error = nil, want delete error")
		}
		if tx.committed {
			t.Fatal("tx.committed = true, want false on delete error")
		}
		if !tx.rolledBack {
			t.Fatal("tx.rolledBack = false, want true on delete error")
		}
	})
}

func reopenedWorkItemIDsFromCalls(calls []producerSettleExecCall) []string {
	var ids []string
	for _, call := range calls {
		if strings.Contains(call.query, "UPDATE fact_work_items") && len(call.args) >= 2 {
			if id, ok := call.args[1].(string); ok {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// TestSettleClaimedProducerActivationLockOrderL1L2 pins lock-order rules L1
// and L2 (#11923) for SettleClaimedProducerActivation:
//   - L2: shared domains reopen in canonical CrossScopeCorrelationReopenDomains()
//     order (kubernetes_correlation_materialization ->
//     container_image_identity -> aws_cloud_runtime_drift), followed by
//     producer-only cloud_inventory_admission (which is excluded from
//     CrossScopeCorrelationReopenDomains()).
//   - L1: within each domain, candidate work_item_ids are merged, sorted in
//     ascending byte order (Postgres COLLATE "C"), and deduplicated before
//     issuing fact_work_items updates.
//   - Drift state + config legs merge before locking, and DELETE FROM
//     aws_drift_reopen_fingerprints is hoisted strictly after all drift
//     fact_work_items reopens, in ascending work_item_id order, only for
//     aws_cloud_runtime_drift rows that actually transitioned.
func TestSettleClaimedProducerActivationLockOrderL1L2(t *testing.T) {
	t.Parallel()

	wantDomainOrder := []string{
		string(reducer.DomainKubernetesCorrelationMaterialization),
		string(reducer.DomainContainerImageIdentity),
		string(reducer.DomainAWSCloudRuntimeDrift),
	}
	var gotCrossScopeOrder []string
	for _, domain := range CrossScopeCorrelationReopenDomains() {
		if domain == string(reducer.DomainCloudInventoryAdmission) {
			t.Fatalf("CrossScopeCorrelationReopenDomains() must exclude producer-only %s", domain)
		}
		for _, want := range wantDomainOrder {
			if domain == want {
				gotCrossScopeOrder = append(gotCrossScopeOrder, domain)
			}
		}
	}
	if !reflect.DeepEqual(gotCrossScopeOrder, wantDomainOrder) {
		t.Fatalf("CrossScopeCorrelationReopenDomains() producer subsequence = %v, want %v",
			gotCrossScopeOrder, wantDomainOrder)
	}

	now := time.Date(2026, time.December, 6, 12, 0, 0, 0, time.UTC)
	work := activation.ProducerObligation{
		ScopeID:      "git:mixed-producer",
		GenerationID: "gen-mixed-2",
		LeaseOwner:   "test-owner",
		LeaseToken:   11,
		LeaseUntil:   now.Add(time.Minute),
		CreatedAt:    now,
	}

	tx := &producerSettleFakeTx{
		activeGeneration: work.GenerationID,
		obligation:       work,
		dependentsByDom: map[string][]string{
			string(reducer.DomainContainerImageIdentity):               {"work-id-2", "work-id-1"},
			string(reducer.DomainKubernetesCorrelationMaterialization): {"work-k8s-2", "work-k8s-1"},
			string(reducer.DomainAWSCloudRuntimeDrift):                 {"work-drift-3", "work-drift-2"},
			string(reducer.DomainCloudInventoryAdmission):              {"work-adm-2", "work-adm-1"},
		},
		driftConfigDependents: []string{"work-drift-2", "work-drift-1", "work-drift-0"},
		configDependentsByDom: map[string][]string{
			string(reducer.DomainCloudInventoryAdmission): {"work-adm-1", "work-adm-0"},
		},
		reopenRows: map[string]int64{
			"work-k8s-1":   1,
			"work-k8s-2":   1,
			"work-id-1":    1,
			"work-id-2":    1,
			"work-drift-0": 0, // already reopened concurrently; must not delete fingerprint
			"work-drift-1": 1,
			"work-drift-2": 1,
			"work-drift-3": 1,
			"work-adm-0":   1,
			"work-adm-1":   1,
			"work-adm-2":   1,
		},
	}
	store := NewIngestionStore(&producerSettleFakeDB{tx: tx})
	store.Now = func() time.Time { return now }

	counts, outcome, err := store.SettleClaimedProducerActivation(t.Context(), work)
	if err != nil {
		t.Fatalf("SettleClaimedProducerActivation() error = %v, want nil", err)
	}
	if outcome != activation.ProducerCompleted {
		t.Fatalf("outcome = %q, want completed", outcome)
	}
	if !tx.committed {
		t.Fatal("tx.committed = false, want true")
	}

	wantCounts := map[string]int{
		string(reducer.DomainKubernetesCorrelationMaterialization): 2,
		string(reducer.DomainContainerImageIdentity):               2,
		string(reducer.DomainAWSCloudRuntimeDrift):                 3,
		string(reducer.DomainCloudInventoryAdmission):              3,
	}
	if !reflect.DeepEqual(counts, wantCounts) {
		t.Fatalf("counts = %v, want %v", counts, wantCounts)
	}

	wantReopenOrder := []string{
		"work-k8s-1",
		"work-k8s-2",
		"work-id-1",
		"work-id-2",
		"work-drift-0",
		"work-drift-1",
		"work-drift-2",
		"work-drift-3",
		"work-adm-0",
		"work-adm-1",
		"work-adm-2",
	}
	if got := reopenedWorkItemIDsFromCalls(tx.execCalls); !reflect.DeepEqual(got, wantReopenOrder) {
		t.Fatalf("reopen UPDATE order = %v, want %v (L2 domain order + L1 ascending deduped work_item_id)",
			got, wantReopenOrder)
	}

	wantDeleted := []string{"work-drift-1", "work-drift-2", "work-drift-3"}
	if got := deletedFingerprintWorkItemIDs(tx.execCalls); !reflect.DeepEqual(got, wantDeleted) {
		t.Fatalf("deleted aws_drift_reopen_fingerprints = %v, want %v (ascending transitioned-only)",
			got, wantDeleted)
	}

	lastDriftUpdateIdx := -1
	firstDeleteIdx := -1
	for i, call := range tx.execCalls {
		if strings.Contains(call.query, "UPDATE fact_work_items") && len(call.args) >= 2 {
			if id, ok := call.args[1].(string); ok && strings.HasPrefix(id, "work-drift-") {
				lastDriftUpdateIdx = i
			}
		}
		if strings.Contains(call.query, "DELETE FROM aws_drift_reopen_fingerprints") && firstDeleteIdx == -1 {
			firstDeleteIdx = i
		}
	}
	if lastDriftUpdateIdx < 0 || firstDeleteIdx < 0 {
		t.Fatalf("missing expected exec calls: lastDriftUpdateIdx=%d firstDeleteIdx=%d", lastDriftUpdateIdx, firstDeleteIdx)
	}
	if firstDeleteIdx <= lastDriftUpdateIdx {
		t.Fatalf("fingerprint DELETE (exec idx %d) ran before final drift fact_work_items UPDATE (exec idx %d); must hoist after all drift reopens",
			firstDeleteIdx, lastDriftUpdateIdx)
	}
	assertNoFactScansInProducerSettleTx(t, tx.queryCalls)
}

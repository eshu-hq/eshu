// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannerimage

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

// TestCoreQueriesContainZeroWorkflowOrCollectorInstanceReferences pins the
// ADR-0001 boundary invariant: no SQL statement in storage/postgres/scannerimage
// may reference collector_instances, workflow_runs, workflow_work_items, or
// workflow_claims.
func TestCoreQueriesContainZeroWorkflowOrCollectorInstanceReferences(t *testing.T) {
	t.Parallel()
	queries := map[string]string{
		"cursor":                scannerDiscoveryCursorQuery,
		"upper":                 scannerDiscoveryUpperQuery,
		"candidates":            scannerDiscoveryCandidatesQueryCore(257),
		"skip_exhausted":        scannerDiscoverySkipCountsQueryCore(true),
		"skip_non_exhausted":    scannerDiscoverySkipCountsQueryCore(false),
		"authorize":             scannerDiscoveryAuthorizeQuery,
		"advance":               scannerDiscoveryAdvanceQuery,
		"proof_v2":              scannerCanonicalSourceProofV2Query,
		"target_insert":         scannerTargetInsertQuery,
		"binding_insert":        scannerBindingInsertQuery,
		"target_closed":         scannerTargetClosedCoreQuery,
		"attempt_insert":        scannerAttemptInsertQuery,
		"sync_instance_epoch":   scannerSyncInstanceEpochQuery,
		"list_pending_attempts": scannerListPendingAttemptsQuery,
		"record_status":         scannerRecordAttemptStatusQuery,
		"authorize_attempt_v2":  scannerAuthorizeAttemptV2Query,
		"record_scan_result_v1": scannerRecordScanResultV1Query,
	}
	forbidden := []string{
		"collector_instances",
		"workflow_runs",
		"workflow_work_items",
		"workflow_claims",
	}
	for name, sqlText := range queries {
		lower := strings.ToLower(sqlText)
		for _, table := range forbidden {
			if strings.Contains(lower, table) {
				t.Errorf("query %q references forbidden split-plane table %q", name, table)
			}
		}
	}
}

func TestInstanceAuthorityValidate(t *testing.T) {
	t.Parallel()
	if err := (InstanceAuthority{}).Validate(); err == nil {
		t.Fatal("empty registry_domains validated, want error")
	}
	if err := (InstanceAuthority{RegistryDomainsJSON: []byte(`{"not":"array"}`)}).Validate(); err == nil {
		t.Fatal("object registry_domains validated, want error")
	}
	if err := (InstanceAuthority{RegistryDomainsJSON: []byte(`[]`)}).Validate(); err != nil {
		t.Fatalf("empty array registry_domains error = %v, want nil", err)
	}
}

func TestNormalizedProducersDeduplicatesAndSorts(t *testing.T) {
	t.Parallel()
	got := normalizedProducers([]string{" aws:p2 ", "kubernetes_live:k1", "", "aws:p2"})
	if len(got) != 2 || got[0] != "aws:p2" || got[1] != "kubernetes_live:k1" {
		t.Fatalf("normalizedProducers = %v, want [aws:p2 kubernetes_live:k1]", got)
	}
}

func TestStoreFailClosedValidation(t *testing.T) {
	t.Parallel()
	var nilStore *Store
	if _, err := nilStore.ListAuthorizedRunningImageObservationsPage(
		context.Background(), vulnconfig.RunningImageDiscoveryRequest{}, InstanceAuthority{},
	); err == nil {
		t.Fatal("nil store discovery succeeded, want error")
	}
	if _, err := nilStore.PreparePage(
		context.Background(), workflow.Run{}, nil, nil,
		vulnconfig.RunningImageDiscoveryRequest{}, InstanceAuthority{},
		vulnconfig.RunningImageDiscoveryCursor{}, vulnconfig.RunningImageDiscoveryCursor{}, nil,
	); err == nil {
		t.Fatal("nil store PreparePage succeeded, want error")
	}
	if err := nilStore.AdvanceCursor(
		context.Background(), vulnconfig.RunningImageDiscoveryRequest{},
		vulnconfig.RunningImageDiscoveryCursor{}, vulnconfig.RunningImageDiscoveryCursor{},
	); err == nil {
		t.Fatal("nil store AdvanceCursor succeeded, want error")
	}
	if err := nilStore.SyncInstanceAuthorityEpochs(
		context.Background(), 1, "00000000-0000-0000-0000-000000000001",
		[]InstanceEpochState{{InstanceID: "k8s-1", Active: true}},
	); err == nil {
		t.Fatal("nil store SyncInstanceAuthorityEpochs succeeded, want error")
	}
	if _, err := nilStore.ListPendingAttempts(context.Background(), "scanner-1", 10); err == nil {
		t.Fatal("nil store ListPendingAttempts succeeded, want error")
	}
	if _, err := nilStore.RecordAttemptStatus(
		context.Background(), "w-1", "completed", 1, "00000000-0000-0000-0000-000000000001",
	); err == nil {
		t.Fatal("nil store RecordAttemptStatus succeeded, want error")
	}
	if _, err := nilStore.LookupAuthorizedTarget(context.Background(), LookupTargetRequest{}); err == nil {
		t.Fatal("nil store LookupAuthorizedTarget succeeded, want error")
	}
	if _, err := nilStore.RecordScanResult(context.Background(), RecordScanResultRequest{}); err == nil {
		t.Fatal("nil store RecordScanResult succeeded, want error")
	}
}

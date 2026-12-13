// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// lockOrderTx answers the three listings of one targeted reopen in the order
// Postgres returns them: ORDER BY work.updated_at ASC, work.work_item_id ASC
// (backfill.ScopeReplayFloorBound). Each listing is seeded so its updated_at
// order is the reverse of its work item id order, which is the shape a real
// fleet produces whenever a lower id succeeded later.
func lockOrderTx() *reopenProofTx {
	return &reopenProofTx{responses: []*reopenProofRows{
		{data: [][]string{
			{"wi-dm-c", "scope-c", "gen-c"},
			{"wi-dm-b", "scope-b", "gen-b"},
			{"wi-dm-a", "scope-a", "gen-a"},
		}},
		{data: [][]string{
			{"wi-ci-b", "scope-b", "gen-b"},
			{"wi-ci-a", "scope-a", "gen-a"},
		}},
		{data: [][]string{{"wi-corr-b"}, {"wi-corr-a"}}},
	}}
}

// TestTargetedReopenLocksRelationshipItemsInWorkItemIDOrder pins the
// fact_work_items lock order of the targeted reopen transaction against the
// whole pass's (#11728 family 1b, rule L1). The whole pass reopens each
// relationship domain's admitted items sorted by work item id
// (planMaintenanceReopenWave in the root ingestion_reopen_owed_wave.go) and
// each correlation domain's items sorted by work item id
// (reopenCorrelationDomain in the root ingestion_reopen_correlation.go), one
// single-row UPDATE per id, so its row locks are taken in id order. The
// targeted pass shares those rows, so it must update every domain in the same
// order: listing order (updated_at) against id order, or two concurrent passes
// observing opposite updated_at snapshots on two shared rows, is a two-row
// lock cycle, 40P01. Each reopen call here is one UPDATE statement on the
// reopen transaction, so the event order is the statement order.
func TestTargetedReopenLocksRelationshipItemsInWorkItemIDOrder(t *testing.T) {
	affected := []backfill.ScopeGenerationPartition{
		{ScopeID: "scope-a", GenerationID: "gen-a"},
		{ScopeID: "scope-b", GenerationID: "gen-b"},
		{ScopeID: "scope-c", GenerationID: "gen-c"},
	}
	tx := lockOrderTx()
	var events []string
	store := owedOrderStore(tx, &events, nil)
	store.ClearReopenOwed = nil
	store.FlagInFlightReplay = nil
	reopened, err := store.ReopenTargetedMaintenanceWorkItems(context.Background(), nil, nil, affected, map[backfill.ScopeGenerationPartition]struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"reopen wi-dm-a", "reopen wi-dm-b", "reopen wi-dm-c",
		"reopen wi-ci-a", "reopen wi-ci-b",
		"reopen wi-corr-a", "reopen wi-corr-b",
	}
	if !reflect.DeepEqual(events, want) || !tx.committed {
		t.Fatalf("reopen statement order = %v (committed=%t), want %v", events, tx.committed, want)
	}
	if reopened["deployment_mapping"] != 3 || reopened["code_import_repo_edge"] != 2 || reopened["correlation-a"] != 2 {
		t.Fatalf("reopened counts = %v, want deployment_mapping=3 code_import_repo_edge=2 correlation-a=2", reopened)
	}
}

// TestTargetedReopenLocksGatedCorrelationItemsInWorkItemIDOrder pins rule L1
// for changed-evidence-gated correlation domains (deployable_unit_correlation,
// workload_materialization, service_catalog_correlation) when the listing
// returns changed candidates in reverse work item id order.
func TestTargetedReopenLocksGatedCorrelationItemsInWorkItemIDOrder(t *testing.T) {
	affected := []backfill.ScopeGenerationPartition{
		{ScopeID: "scope-a", GenerationID: "gen-a"},
		{ScopeID: "scope-b", GenerationID: "gen-b"},
		{ScopeID: "scope-c", GenerationID: "gen-c"},
	}
	tx := &reopenProofTx{responses: []*reopenProofRows{
		{},
		{},
		{data: [][]string{
			{"wi-du-c", "true"},
			{"wi-du-skip", "false"},
			{"wi-du-b", "true"},
			{"wi-du-a", "true"},
		}},
	}}
	var events []string
	store := owedOrderStore(tx, &events, nil)
	store.ClearReopenOwed = nil
	store.FlagInFlightReplay = nil
	store.CorrelationDomains = []string{"deployable_unit_correlation"}
	reopened, err := store.ReopenTargetedMaintenanceWorkItems(context.Background(), nil, nil, affected, map[backfill.ScopeGenerationPartition]struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"reopen wi-du-a", "reopen wi-du-b", "reopen wi-du-c"}
	if !reflect.DeepEqual(events, want) || !tx.committed {
		t.Fatalf("gated correlation reopen order = %v (committed=%t), want %v", events, tx.committed, want)
	}
	if reopened["deployable_unit_correlation"] != 3 {
		t.Fatalf("reopened[deployable_unit_correlation] = %d, want 3", reopened["deployable_unit_correlation"])
	}
}

// TestTargetedReopenBatchCallbackPreservesLockOrderAndClearOrdering pins Stage 2A:
// when ReopenSucceededBatch is configured (production wiring), each domain issues
// ONE batch call with sorted ascending work_item_id slice BEFORE ClearReopenOwed.
func TestTargetedReopenBatchCallbackPreservesLockOrderAndClearOrdering(t *testing.T) {
	affected := []backfill.ScopeGenerationPartition{
		{ScopeID: "scope-a", GenerationID: "gen-a"},
		{ScopeID: "scope-b", GenerationID: "gen-b"},
		{ScopeID: "scope-c", GenerationID: "gen-c"},
	}
	tx := lockOrderTx()
	var events []string
	store := owedOrderStore(tx, &events, nil)
	store.ReopenSucceeded = nil
	store.ReopenSucceededBatch = func(_ context.Context, _ db.Transaction, ids []string) (int64, error) {
		events = append(events, "batch:"+strings.Join(ids, ","))
		return int64(len(ids)), nil
	}
	reopened, err := store.ReopenTargetedMaintenanceWorkItems(context.Background(), nil, nil, affected, map[backfill.ScopeGenerationPartition]struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"flag deployment_mapping [{scope-a gen-a} {scope-b gen-b} {scope-c gen-c}]",
		"batch:wi-dm-a,wi-dm-b,wi-dm-c",
		"clear deployment_mapping [{scope-a gen-a} {scope-b gen-b} {scope-c gen-c}]",
		"flag code_import_repo_edge [{scope-a gen-a} {scope-b gen-b} {scope-c gen-c}]",
		"batch:wi-ci-a,wi-ci-b",
		"clear code_import_repo_edge [{scope-a gen-a} {scope-b gen-b} {scope-c gen-c}]",
		"batch:wi-corr-a,wi-corr-b",
	}
	if !reflect.DeepEqual(events, want) || !tx.committed {
		t.Fatalf("batch reopen event order = %v (committed=%t), want %v", events, tx.committed, want)
	}
	if reopened["deployment_mapping"] != 3 || reopened["code_import_repo_edge"] != 2 || reopened["correlation-a"] != 2 {
		t.Fatalf("reopened counts = %v, want dm=3 ci=2 corr=2", reopened)
	}
}

// TestTargetedReopenLocksGatedAWSAndContainerItemsInWorkItemIDOrder pins the
// Stage 2B changed-evidence gate and Lock-Order Rule L1 for both
// aws_cloud_runtime_drift and container_image_identity.
func TestTargetedReopenLocksGatedAWSAndContainerItemsInWorkItemIDOrder(t *testing.T) {
	affected := []backfill.ScopeGenerationPartition{
		{ScopeID: "scope-a", GenerationID: "gen-a"},
		{ScopeID: "scope-b", GenerationID: "gen-b"},
		{ScopeID: "scope-c", GenerationID: "gen-c"},
	}
	tx := &reopenProofTx{responses: []*reopenProofRows{
		{},
		{},
		{data: [][]string{
			{"wi-aws-c", "true"},
			{"wi-aws-skip", "false"},
			{"wi-aws-b", "true"},
			{"wi-aws-a", "true"},
		}},
		{data: [][]string{
			{"wi-cii-c", "true"},
			{"wi-cii-skip", "false"},
			{"wi-cii-b", "true"},
			{"wi-cii-a", "true"},
		}},
	}}
	var events []string
	store := owedOrderStore(tx, &events, nil)
	store.ClearReopenOwed = nil
	store.FlagInFlightReplay = nil
	store.Queries.ContainerImageIdentity = "mock-container-image-identity-query"
	store.CorrelationDomains = []string{
		string(reducer.DomainAWSCloudRuntimeDrift),
		string(reducer.DomainContainerImageIdentity),
	}
	reopened, err := store.ReopenTargetedMaintenanceWorkItems(context.Background(), nil, nil, affected, map[backfill.ScopeGenerationPartition]struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"reopen wi-aws-a", "reopen wi-aws-b", "reopen wi-aws-c",
		"reopen wi-cii-a", "reopen wi-cii-b", "reopen wi-cii-c",
	}
	if !reflect.DeepEqual(events, want) || !tx.committed {
		t.Fatalf("gated aws/container reopen order = %v (committed=%t), want %v", events, tx.committed, want)
	}
	if reopened[string(reducer.DomainAWSCloudRuntimeDrift)] != 3 || reopened[string(reducer.DomainContainerImageIdentity)] != 3 {
		t.Fatalf("reopened = %v, want aws=3 container=3", reopened)
	}
}

// TestTargetedReopenGatesKubernetesCorrelationOnOCIEpoch pins the #12231 OCI
// epoch gate on the partition-scoped pass: with the gated listing wired,
// kubernetes_correlation_materialization leaves unchanged items succeeded and
// reopens the rest in work_item_id order.
func TestTargetedReopenGatesKubernetesCorrelationOnOCIEpoch(t *testing.T) {
	affected := []backfill.ScopeGenerationPartition{{ScopeID: "scope-a", GenerationID: "gen-a"}}
	tx := &reopenProofTx{responses: []*reopenProofRows{
		{},
		{},
		{data: [][]string{
			{"wi-k8s-b", "true"},
			{"wi-k8s-quiet", "false"},
			{"wi-k8s-a", "true"},
		}},
	}}
	var events []string
	store := owedOrderStore(tx, &events, nil)
	store.ClearReopenOwed = nil
	store.FlagInFlightReplay = nil
	store.Queries.KubernetesCorrelationMaterialization = "mock-kubernetes-correlation-query"
	store.CorrelationDomains = []string{string(reducer.DomainKubernetesCorrelationMaterialization)}
	reopened, err := store.ReopenTargetedMaintenanceWorkItems(context.Background(), nil, nil, affected, map[backfill.ScopeGenerationPartition]struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"reopen wi-k8s-a", "reopen wi-k8s-b"}
	if !reflect.DeepEqual(events, want) || !tx.committed {
		t.Fatalf("gated kubernetes correlation reopen = %v (committed=%t), want %v", events, tx.committed, want)
	}
	if reopened[string(reducer.DomainKubernetesCorrelationMaterialization)] != 2 {
		t.Fatalf("reopened = %v, want kubernetes_correlation_materialization=2", reopened)
	}
}

// TestTargetedReopenGatesKubernetesTopologyOnBridgeEpoch pins the #12231
// bridge-epoch gate on the partition-scoped pass: with the gated listing wired,
// kubernetes_topology_materialization leaves unchanged items succeeded and
// reopens the rest in work_item_id order instead of falling to the ungated
// per-domain listing.
func TestTargetedReopenGatesKubernetesTopologyOnBridgeEpoch(t *testing.T) {
	affected := []backfill.ScopeGenerationPartition{{ScopeID: "scope-a", GenerationID: "gen-a"}}
	tx := &reopenProofTx{responses: []*reopenProofRows{
		{},
		{},
		{data: [][]string{
			{"wi-topo-b", "true"},
			{"wi-topo-quiet", "false"},
			{"wi-topo-a", "true"},
		}},
	}}
	var events []string
	store := owedOrderStore(tx, &events, nil)
	store.ClearReopenOwed = nil
	store.FlagInFlightReplay = nil
	store.Queries.KubernetesTopologyMaterialization = "mock-kubernetes-topology-query"
	store.CorrelationDomains = []string{string(reducer.DomainKubernetesTopologyMaterialization)}
	reopened, err := store.ReopenTargetedMaintenanceWorkItems(context.Background(), nil, nil, affected, map[backfill.ScopeGenerationPartition]struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"reopen wi-topo-a", "reopen wi-topo-b"}
	if !reflect.DeepEqual(events, want) || !tx.committed {
		t.Fatalf("gated kubernetes topology reopen = %v (committed=%t), want %v", events, tx.committed, want)
	}
	if reopened[string(reducer.DomainKubernetesTopologyMaterialization)] != 2 {
		t.Fatalf("reopened = %v, want kubernetes_topology_materialization=2", reopened)
	}
}

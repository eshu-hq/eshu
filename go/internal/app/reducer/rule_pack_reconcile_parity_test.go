// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/phase"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/bundled"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine/admission/decision"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
	pgrulepack "github.com/eshu-hq/eshu/go/internal/storage/postgres/rulepack"
)

type noopGenericWriter struct{}

func (noopGenericWriter) WriteNodesCounted(context.Context, generic.NodeWriteSpec, []map[string]any, generic.Provenance) (int64, error) {
	return 0, nil
}

func (noopGenericWriter) RetractNodesByScope(context.Context, generic.NodeRetractSpec) error {
	return nil
}

func (noopGenericWriter) WriteEdges(context.Context, generic.EdgeWriteSpec, []map[string]any, generic.Provenance) error {
	return nil
}

func (noopGenericWriter) RetractEdges(context.Context, generic.EdgeRetractSpec) error {
	return nil
}

func (noopGenericWriter) WriteNodePropertiesCounted(context.Context, generic.NodePropertyWriteSpec, []map[string]any, generic.Provenance) (int64, error) {
	return 0, nil
}

func (noopGenericWriter) RetractNodeProperties(context.Context, generic.NodePropertyRetractSpec) error {
	return nil
}

type emptyFactReader struct{}

func (emptyFactReader) ListFactsByKind(context.Context, string, string, []string) ([]facts.Envelope, error) {
	return nil, nil
}

func (emptyFactReader) ListActiveFactsByKinds(context.Context, []string) ([]facts.Envelope, error) {
	return nil, nil
}

type emptySnapshotReader struct{}

func (emptySnapshotReader) WithSnapshot(_ context.Context, read func(rulepack.FactReader) error) error {
	return read(emptyFactReader{})
}

type noopAdmissionWriter struct{}

func (noopAdmissionWriter) WriteAdmissionDecisions(context.Context, []decision.AdmissionDecisionWrite) error {
	return nil
}

type noopPhasePublisher struct{}

func (noopPhasePublisher) PublishGraphProjectionPhases(context.Context, []phase.PhaseState) error {
	return nil
}

func TestReconcileRulePackEntityKeysPassBundledHandlerReadiness(t *testing.T) {
	t.Parallel()

	packs, err := rulepack.LoadEmbedded(bundled.FS)
	if err != nil {
		t.Fatalf("rulepack.LoadEmbedded(bundled.FS) error = %v", err)
	}
	const (
		scopeID = "aws:123456789012:us-east-1:ec2"
		genID   = "gen-1"
	)

	// Publish ONLY the canonical projector acceptance-unit readiness keys that
	// production AWS projectors write. Every readiness-gated bundled pack must
	// pass Handler.Handle without returning NodesNotReadyError when fed the
	// EntityKey produced by reconcileEntityKey.
	readyKeys := map[phase.PhaseKey]bool{
		{
			ScopeID:          scopeID,
			AcceptanceUnitID: "aws_resource_materialization:" + scopeID,
			SourceRunID:      genID,
			GenerationID:     genID,
			Keyspace:         phase.KeyspaceCloudResourceUID,
		}: true,
		{
			ScopeID:          scopeID,
			AcceptanceUnitID: "ec2_instance_node_materialization:" + scopeID,
			SourceRunID:      genID,
			GenerationID:     genID,
			Keyspace:         phase.KeyspaceCloudResourceUID,
		}: true,
	}

	wantEntityKeys := map[reducercontract.Domain]string{
		reducercontract.DomainEC2InstanceIdentityMaterialization:      "ec2_instance_node_materialization:" + scopeID,
		reducercontract.DomainIAMInstanceProfileRoleMaterialization:   "aws_resource_materialization:" + scopeID,
		reducercontract.DomainS3ExternalPrincipalGrantMaterialization: "aws_resource_materialization:" + scopeID,
		reducercontract.DomainS3LogsToMaterialization:                 "aws_resource_materialization:" + scopeID,
		reducercontract.DomainIAMCanAssumeMaterialization:             "aws_resource_materialization:" + scopeID,
		reducercontract.DomainRDSPostureMaterialization:               "aws_resource_materialization:" + scopeID,
		reducercontract.DomainS3InternetExposureMaterialization:       "aws_resource_materialization:" + scopeID,
		reducercontract.DomainSecurityGroupCidrMaterialization:        "aws_resource_materialization:" + scopeID,
		reducercontract.DomainSecurityGroupRuleMaterialization:        "aws_resource_materialization:" + scopeID,
	}

	for _, cp := range packs {
		gotKey := reconcileEntityKey(cp, scopeID)
		if wantKey, pinned := wantEntityKeys[cp.Domain]; pinned && gotKey != wantKey {
			t.Errorf("reconcileEntityKey(%s) = %q, want %q", cp.Domain, gotKey, wantKey)
		}

		if cp.ReadinessPhase == "" {
			continue
		}
		h := rulepack.Handler{
			Pack:            cp,
			Reader:          emptySnapshotReader{},
			Nodes:           noopGenericWriter{},
			Edges:           noopGenericWriter{},
			Properties:      noopGenericWriter{},
			AdmissionWriter: noopAdmissionWriter{},
			PhasePublisher:  noopPhasePublisher{},
			ReadinessLookup: func(key phase.PhaseKey, p phase.Phase) (bool, bool) {
				if p != phase.PhaseCanonicalNodesCommitted {
					return false, false
				}
				ready, ok := readyKeys[key]
				return ready, ok
			},
			PriorGenerationCheck: func(context.Context, string, string) (bool, error) {
				return false, nil
			},
		}
		intent := reducercontract.Intent{
			IntentID:     "reconcile-" + string(cp.Domain),
			ScopeID:      scopeID,
			GenerationID: genID,
			Domain:       cp.Domain,
			EntityKeys:   []string{gotKey},
			AttemptCount: 1,
		}
		if _, err := h.Handle(context.Background(), intent); err != nil {
			t.Fatalf("bundled pack %s (domain=%s, entityKey=%q) failed readiness/handle: %v",
				cp.Pack.Metadata.Name, cp.Domain, gotKey, err)
		}
	}
}

func TestReconcileRulePackRegistryMidLoopQueueFailureRetriesOnNextStartup(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 15, 20, 0, 0, 0, time.UTC)
	oldPack := testCompiledPack("pack_crash", "1.0.0", "sha256:v1", rulepack.SourceEmbedded)
	newPack := testCompiledPack("pack_crash", "1.1.0", "sha256:v2", rulepack.SourceEmbedded)

	store := &fakeRulePackRegistryStore{
		records: []pgrulepack.Record{compiledPackToRegistryRecord(oldPack, now.Add(-time.Hour))},
		activeScopes: []pgrulepack.ActiveScope{
			{ScopeID: "scope-1", ActiveGenerationID: "gen-1"},
			{ScopeID: "scope-2", ActiveGenerationID: "gen-2"},
		},
	}
	sentinel := errors.New("queue transient failure")
	failingQueue := &fakeReconcileQueue{
		eventLog:    &store.eventLog,
		failOnScope: "scope-2",
		replayErr:   sentinel,
	}
	rec := &recordingRetracter{eventLog: &store.eventLog}

	_, err := reconcileRulePackRegistry(
		context.Background(),
		[]rulepack.CompiledPack{newPack},
		nil,
		store,
		failingQueue,
		rulePackRetracter{Edges: rec, Properties: rec, Nodes: rec},
		now,
		nil,
	)
	if !errors.Is(err, sentinel) {
		t.Fatalf("first reconcile error = %v, want wrapped %v", err, sentinel)
	}
	if len(store.upserted) != 0 {
		t.Fatalf("UpsertActive must NOT commit before reprojection finishes; got %+v", store.upserted)
	}

	// Next startup retries cleanly because rule_pack_registry still holds sha256:v1.
	healthyQueue := &fakeReconcileQueue{eventLog: &store.eventLog}
	summary, err := reconcileRulePackRegistry(
		context.Background(),
		[]rulepack.CompiledPack{newPack},
		nil,
		store,
		healthyQueue,
		rulePackRetracter{Edges: rec, Properties: rec, Nodes: rec},
		now.Add(time.Minute),
		nil,
	)
	if err != nil {
		t.Fatalf("retry reconcile error = %v", err)
	}
	if summary.Changed != 1 || summary.Enqueued != 2 || len(store.upserted) != 1 {
		t.Fatalf("retry summary=%+v upserted=%d, want Changed=1 Enqueued=2 upserted=1", summary, len(store.upserted))
	}
	// Verify scheduling completed BEFORE UpsertActive on the retry run.
	wantTail := []string{
		"schedule:pack_crash_domain:scope-1",
		"schedule:pack_crash_domain:scope-2",
		"upsert:pack_crash",
	}
	gotTail := store.eventLog[len(store.eventLog)-len(wantTail):]
	if !slices.Equal(gotTail, wantTail) {
		t.Fatalf("event order tail = %v, want %v", gotTail, wantTail)
	}
}

func TestReconcileRulePackRegistryPackRenameSharingDomainRetiresBeforeUpsert(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 15, 21, 0, 0, 0, time.UTC)
	oldPack := testCompiledPack("pack_old_name", "1.0.0", "sha256:old", rulepack.SourceExternal)
	oldPack.Domain = reducercontract.Domain("shared_domain")
	newPack := testCompiledPack("pack_new_name", "1.0.0", "sha256:new", rulepack.SourceExternal)
	newPack.Domain = reducercontract.Domain("shared_domain")

	store := &fakeRulePackRegistryStore{
		records: []pgrulepack.Record{compiledPackToRegistryRecord(oldPack, now.Add(-time.Hour))},
		activeScopes: []pgrulepack.ActiveScope{
			{ScopeID: "scope-1", ActiveGenerationID: "gen-1"},
		},
	}
	queue := &fakeReconcileQueue{eventLog: &store.eventLog}
	rec := &recordingRetracter{eventLog: &store.eventLog}

	summary, err := reconcileRulePackRegistry(
		context.Background(),
		[]rulepack.CompiledPack{newPack},
		nil,
		store,
		queue,
		rulePackRetracter{Edges: rec, Properties: rec, Nodes: rec},
		now,
		nil,
	)
	if err != nil {
		t.Fatalf("reconcileRulePackRegistry(rename) error = %v", err)
	}
	if summary.Retired != 1 || summary.Added != 1 || summary.Enqueued != 1 {
		t.Fatalf("summary = %+v, want Retired=1 Added=1 Enqueued=1", summary)
	}
	wantOrder := []string{
		"retract_edge:LOGS_TO",
		"retract_node_properties:CloudResource",
		"retract_node:ExternalPrincipal",
		"mark_retired:pack_old_name",
		"schedule:shared_domain:scope-1",
		"upsert:pack_new_name",
	}
	if !slices.Equal(store.eventLog, wantOrder) {
		t.Fatalf("rename event order = %v, want %v", store.eventLog, wantOrder)
	}
}

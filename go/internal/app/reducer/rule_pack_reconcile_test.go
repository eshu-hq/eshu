// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/phase"
	projectorcontract "github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	pgrulepack "github.com/eshu-hq/eshu/go/internal/storage/postgres/rulepack"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type fakeRulePackRegistryStore struct {
	records                 []pgrulepack.Record
	activeScopes            []pgrulepack.ActiveScope
	scopesByFactKind        map[string][]pgrulepack.ActiveScope
	upserted                []pgrulepack.Record
	retiredNames            []string
	retiredAt               map[string]time.Time
	listScopesCalls         int
	listScopesForKindsCalls [][]string
	eventLog                []string
	listErr                 error
	upsertErr               error
	markRetiredErr          error
	listScopesErr           error
	listScopesForKindsErr   error
}

func (f *fakeRulePackRegistryStore) List(context.Context) ([]pgrulepack.Record, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return slices.Clone(f.records), nil
}

func (f *fakeRulePackRegistryStore) UpsertActive(_ context.Context, rec pgrulepack.Record) error {
	if f.upsertErr != nil {
		return f.upsertErr
	}
	f.upserted = append(f.upserted, rec)
	f.eventLog = append(f.eventLog, "upsert:"+rec.Name)
	return nil
}

func (f *fakeRulePackRegistryStore) MarkRetired(_ context.Context, name string, at time.Time) error {
	if f.markRetiredErr != nil {
		return f.markRetiredErr
	}
	f.retiredNames = append(f.retiredNames, name)
	if f.retiredAt == nil {
		f.retiredAt = map[string]time.Time{}
	}
	f.retiredAt[name] = at
	f.eventLog = append(f.eventLog, "mark_retired:"+name)
	return nil
}

func (f *fakeRulePackRegistryStore) ListActiveScopes(context.Context) ([]pgrulepack.ActiveScope, error) {
	f.listScopesCalls++
	if f.listScopesErr != nil {
		return nil, f.listScopesErr
	}
	return slices.Clone(f.activeScopes), nil
}

func (f *fakeRulePackRegistryStore) ListActiveScopesForFactKinds(_ context.Context, factKinds []string) ([]pgrulepack.ActiveScope, error) {
	f.listScopesForKindsCalls = append(f.listScopesForKindsCalls, slices.Clone(factKinds))
	if f.listScopesForKindsErr != nil {
		return nil, f.listScopesForKindsErr
	}
	if f.scopesByFactKind == nil {
		return slices.Clone(f.activeScopes), nil
	}
	seen := make(map[string]struct{})
	out := make([]pgrulepack.ActiveScope, 0)
	for _, kind := range factKinds {
		for _, sc := range f.scopesByFactKind[kind] {
			if _, ok := seen[sc.ScopeID]; ok {
				continue
			}
			seen[sc.ScopeID] = struct{}{}
			out = append(out, sc)
		}
	}
	slices.SortFunc(out, func(a, b pgrulepack.ActiveScope) int {
		return strings.Compare(a.ScopeID, b.ScopeID)
	})
	return out, nil
}

type replayCall struct {
	scopeID      string
	generationID string
	domain       reducercontract.Domain
	entityKey    string
	reason       telemetry.RequeueReason
}

type fakeReconcileQueue struct {
	replayResults   map[string]bool // key: scopeID|generationID|domain
	skippedTerminal map[string]bool // key: scopeID|generationID|domain
	replays         []replayCall
	enqueued        []projectorcontract.ReducerIntent[reducercontract.Domain]
	eventLog        *[]string
	failOnScope     string
	replayErr       error
	enqueueErr      error
}

func (f *fakeReconcileQueue) ScheduleRulePackReplay(
	_ context.Context,
	intent projectorcontract.ReducerIntent[reducercontract.Domain],
	reason telemetry.RequeueReason,
) (bool, int, bool, error) {
	f.replays = append(f.replays, replayCall{
		scopeID:      intent.ScopeID,
		generationID: intent.GenerationID,
		domain:       intent.Domain,
		entityKey:    intent.EntityKey,
		reason:       reason,
	})
	if f.eventLog != nil {
		*f.eventLog = append(*f.eventLog, "schedule:"+string(intent.Domain)+":"+intent.ScopeID)
	}
	if f.failOnScope != "" && intent.ScopeID == f.failOnScope {
		return false, 0, false, f.replayErr
	}
	if f.replayErr != nil && f.failOnScope == "" {
		return false, 0, false, f.replayErr
	}
	key := intent.ScopeID + "|" + intent.GenerationID + "|" + string(intent.Domain)
	if f.skippedTerminal[key] {
		return false, 0, true, nil
	}
	if f.replayResults[key] {
		return true, 0, false, nil
	}
	if f.enqueueErr != nil {
		return false, 0, false, f.enqueueErr
	}
	f.enqueued = append(f.enqueued, intent)
	return false, 1, false, nil
}

type recordingRetracter struct {
	eventLog  *[]string
	edgeSpecs []generic.EdgeRetractSpec
	propSpecs []generic.NodePropertyRetractSpec
	nodeSpecs []generic.NodeRetractSpec
	edgeErr   error
	propErr   error
	nodeErr   error
}

func (r *recordingRetracter) RetractEdges(_ context.Context, spec generic.EdgeRetractSpec) error {
	r.edgeSpecs = append(r.edgeSpecs, spec)
	*r.eventLog = append(*r.eventLog, "retract_edge:"+strings.Join(spec.EdgeTypes, ","))
	return r.edgeErr
}

func (r *recordingRetracter) RetractNodeProperties(_ context.Context, spec generic.NodePropertyRetractSpec) error {
	r.propSpecs = append(r.propSpecs, spec)
	*r.eventLog = append(*r.eventLog, "retract_node_properties:"+spec.Label)
	return r.propErr
}

func (r *recordingRetracter) RetractNodesByScope(_ context.Context, spec generic.NodeRetractSpec) error {
	r.nodeSpecs = append(r.nodeSpecs, spec)
	*r.eventLog = append(*r.eventLog, "retract_node:"+spec.Label)
	return r.nodeErr
}

func testCompiledPack(name, version, digest string, src rulepack.Source) rulepack.CompiledPack {
	return rulepack.CompiledPack{
		Pack: pack.Pack{
			Metadata: pack.Metadata{
				Name:        name,
				Version:     version,
				Domain:      name + "_domain",
				Description: "Test pack " + name,
			},
			Inputs: []pack.Input{
				{Name: "res", FactKind: "aws_resource", Scope: pack.ScopeMode("scope")},
			},
			Rules: []pack.Rule{
				{Name: "match_rule", Kind: pack.RuleKindMatch},
				{Name: "emit_rule", Kind: pack.RuleKindDerive},
			},
			Outputs: []pack.Output{
				{
					Name:  "out_edge",
					Kind:  pack.OutputEdge,
					Label: "LOGS_TO",
				},
				{
					Name:         "out_props",
					Kind:         pack.OutputNodeProperties,
					Label:        "CloudResource",
					IdentityKeys: []string{"uid"},
					Properties: map[string]pack.Expr{
						"uid":      {Ref: "x.uid"},
						"posture":  {Ref: "x.posture"},
						"severity": {Ref: "x.severity"},
					},
				},
				{
					Name:         "out_node",
					Kind:         pack.OutputNode,
					Label:        "ExternalPrincipal",
					IdentityKeys: []string{"uid"},
				},
			},
		},
		Digest:           digest,
		Source:           src,
		Domain:           reducercontract.Domain(name + "_domain"),
		WorkerLane:       "reducer-cloud-infra",
		ReadinessPhase:   phase.PhaseCanonicalNodesCommitted,
		ProvenancePrefix: "test_pack_",
		EvidenceSource:   "reducer/rule-pack/" + name,
		Edges: map[string]rulepack.EdgeBinding{
			"LOGS_TO": {
				SourceLabel: "CloudResource",
				SourceKey:   "uid",
				TargetLabel: "CloudResource",
				TargetKey:   "uid",
			},
		},
		RetractNodes:     true,
		AdoptLegacyOwner: src == rulepack.SourceEmbedded,
	}
}

func TestReconcileRulePackRegistryUnchangedIsNoOp(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 15, 10, 0, 0, 0, time.UTC)
	cp := testCompiledPack("pack_a", "1.0.0", "sha256:aaa", rulepack.SourceEmbedded)
	existing := compiledPackToRegistryRecord(cp, now.Add(-time.Hour))

	store := &fakeRulePackRegistryStore{
		records: []pgrulepack.Record{existing},
		activeScopes: []pgrulepack.ActiveScope{
			{ScopeID: "scope-1", ActiveGenerationID: "gen-1"},
		},
	}
	queue := &fakeReconcileQueue{}
	rec := &recordingRetracter{eventLog: &store.eventLog}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))

	summary, err := reconcileRulePackRegistry(
		context.Background(),
		[]rulepack.CompiledPack{cp},
		nil,
		store,
		queue,
		rulePackRetracter{Edges: rec, Properties: rec, Nodes: rec},
		now,
		logger,
	)
	if err != nil {
		t.Fatalf("reconcileRulePackRegistry() error = %v", err)
	}
	if summary != (rulePackReconcileSummary{}) {
		t.Fatalf("summary = %+v, want all zeros", summary)
	}
	if len(store.upserted) != 0 || len(store.retiredNames) != 0 || store.listScopesCalls != 0 || len(store.listScopesForKindsCalls) != 0 {
		t.Fatalf("unexpected store mutations: upserted=%d retired=%d listScopes=%d listScopesForKinds=%d",
			len(store.upserted), len(store.retiredNames), store.listScopesCalls, len(store.listScopesForKindsCalls))
	}
	if len(queue.replays) != 0 || len(queue.enqueued) != 0 {
		t.Fatalf("unexpected queue calls: replays=%d enqueued=%d", len(queue.replays), len(queue.enqueued))
	}
	if len(rec.edgeSpecs) != 0 || len(rec.propSpecs) != 0 || len(rec.nodeSpecs) != 0 {
		t.Fatalf("unexpected retract calls: edges=%d props=%d nodes=%d",
			len(rec.edgeSpecs), len(rec.propSpecs), len(rec.nodeSpecs))
	}
	if !strings.Contains(logBuf.String(), "rule_pack_registry_reconciled") {
		t.Fatalf("expected structured reconcile log, got: %s", logBuf.String())
	}
}

func TestReconcileRulePackRegistryDigestChangeUpsertsAndReopensActiveScopes(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 15, 11, 0, 0, 0, time.UTC)
	oldPack := testCompiledPack("pack_upgrade", "1.0.0", "sha256:v1", rulepack.SourceEmbedded)
	newPack := testCompiledPack("pack_upgrade", "1.1.0", "sha256:v2", rulepack.SourceEmbedded)

	store := &fakeRulePackRegistryStore{
		records: []pgrulepack.Record{compiledPackToRegistryRecord(oldPack, now.Add(-time.Hour))},
		activeScopes: []pgrulepack.ActiveScope{
			{ScopeID: "scope-1", ActiveGenerationID: "gen-1"},
			{ScopeID: "scope-2", ActiveGenerationID: "gen-2"},
		},
	}
	queue := &fakeReconcileQueue{
		replayResults: map[string]bool{
			"scope-1|gen-1|pack_upgrade_domain": true,
			"scope-2|gen-2|pack_upgrade_domain": true,
		},
	}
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
		t.Fatalf("reconcileRulePackRegistry() error = %v", err)
	}
	if summary.Changed != 1 || summary.Reopened != 2 || summary.Enqueued != 0 || summary.Added != 0 || summary.Retired != 0 {
		t.Fatalf("summary = %+v, want Changed=1 Reopened=2", summary)
	}
	if len(store.upserted) != 1 || store.upserted[0].PackDigest != "sha256:v2" || store.upserted[0].Version != "1.1.0" {
		t.Fatalf("upserted = %+v", store.upserted)
	}
	if len(queue.replays) != 2 {
		t.Fatalf("replays len = %d, want 2", len(queue.replays))
	}
	for _, call := range queue.replays {
		if call.reason != telemetry.RequeueReasonMaintenanceReopen || call.domain != newPack.Domain {
			t.Fatalf("unexpected replay call: %+v", call)
		}
	}
	if len(queue.enqueued) != 0 {
		t.Fatalf("enqueued = %+v, want none when all scopes reopened", queue.enqueued)
	}
}

func TestReconcileRulePackRegistryNewlyAddedPackUpsertsAndEnqueuesActiveScopes(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 15, 12, 0, 0, 0, time.UTC)
	addedPack := testCompiledPack("pack_new", "1.0.0", "sha256:new", rulepack.SourceExternal)

	store := &fakeRulePackRegistryStore{
		activeScopes: []pgrulepack.ActiveScope{
			{ScopeID: "scope-a", ActiveGenerationID: "gen-a"},
			{ScopeID: "scope-b", ActiveGenerationID: "gen-b"},
		},
	}
	queue := &fakeReconcileQueue{}
	rec := &recordingRetracter{eventLog: &store.eventLog}

	summary, err := reconcileRulePackRegistry(
		context.Background(),
		[]rulepack.CompiledPack{addedPack},
		nil,
		store,
		queue,
		rulePackRetracter{Edges: rec, Properties: rec, Nodes: rec},
		now,
		nil,
	)
	if err != nil {
		t.Fatalf("reconcileRulePackRegistry() error = %v", err)
	}
	if summary.Added != 1 || summary.Enqueued != 2 || summary.Reopened != 0 {
		t.Fatalf("summary = %+v, want Added=1 Enqueued=2", summary)
	}
	if len(store.upserted) != 1 {
		t.Fatalf("upserted len = %d, want 1", len(store.upserted))
	}
	up := store.upserted[0]
	if up.Source != pgrulepack.SourceExternal || up.GrantedOutputs.AdoptLegacyOwner {
		t.Fatalf("external pack must not adopt legacy owner: %+v", up)
	}
	if up.PackMetadata.Description != "Test pack pack_new" ||
		up.PackMetadata.ReadinessPhase != string(phase.PhaseCanonicalNodesCommitted) ||
		len(up.PackMetadata.Inputs) != 1 || len(up.PackMetadata.Rules) != 2 {
		t.Fatalf("pack_metadata not populated: %+v", up.PackMetadata)
	}
	if len(queue.enqueued) != 2 {
		t.Fatalf("enqueued len = %d, want 2", len(queue.enqueued))
	}
	if queue.enqueued[0].ScopeID != "scope-a" || queue.enqueued[0].GenerationID != "gen-a" || queue.enqueued[0].Domain != addedPack.Domain {
		t.Fatalf("enqueued[0] = %+v", queue.enqueued[0])
	}
}

func TestReconcileRulePackRegistryRemovedPackRetractsInStrictOrderBeforeMarkRetired(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 15, 13, 0, 0, 0, time.UTC)
	removed := compiledPackToRegistryRecord(
		testCompiledPack("pack_removed", "1.0.0", "sha256:rem", rulepack.SourceExternal),
		now.Add(-time.Hour),
	)

	store := &fakeRulePackRegistryStore{
		records: []pgrulepack.Record{removed},
		activeScopes: []pgrulepack.ActiveScope{
			{ScopeID: "scope-2", ActiveGenerationID: "gen-2"},
			{ScopeID: "scope-1", ActiveGenerationID: "gen-1"},
		},
	}
	queue := &fakeReconcileQueue{}
	rec := &recordingRetracter{eventLog: &store.eventLog}

	summary, err := reconcileRulePackRegistry(
		context.Background(),
		nil,
		nil,
		store,
		queue,
		rulePackRetracter{Edges: rec, Properties: rec, Nodes: rec},
		now,
		nil,
	)
	if err != nil {
		t.Fatalf("reconcileRulePackRegistry() error = %v", err)
	}
	if summary.Retired != 1 || summary.Retracted != 3 {
		t.Fatalf("summary = %+v, want Retired=1 Retracted=3", summary)
	}
	wantOrder := []string{
		"retract_edge:LOGS_TO",
		"retract_node_properties:CloudResource",
		"retract_node:ExternalPrincipal",
		"mark_retired:pack_removed",
	}
	if !slices.Equal(store.eventLog, wantOrder) {
		t.Fatalf("event order = %v, want %v", store.eventLog, wantOrder)
	}
	if len(rec.edgeSpecs) != 1 || !slices.Equal(rec.edgeSpecs[0].ScopeIDs, []string{"scope-1", "scope-2"}) ||
		rec.edgeSpecs[0].RulePack != "pack_removed" || rec.edgeSpecs[0].AdoptLegacyUnpackedOwner {
		t.Fatalf("edgeSpec = %+v", rec.edgeSpecs)
	}
	if len(rec.propSpecs) != 1 || rec.propSpecs[0].ProvenancePrefix != "test_pack_" ||
		!slices.Equal(rec.propSpecs[0].Properties, []string{"posture", "severity"}) {
		t.Fatalf("propSpec = %+v", rec.propSpecs)
	}
	if len(rec.nodeSpecs) != 1 || !rec.nodeSpecs[0].OrphanOnly ||
		!slices.Equal(rec.nodeSpecs[0].IdentityKeys, []string{"uid"}) {
		t.Fatalf("nodeSpec = %+v, want OrphanOnly=true", rec.nodeSpecs)
	}
	if !store.retiredAt["pack_removed"].Equal(now) {
		t.Fatalf("retiredAt = %v, want %v", store.retiredAt["pack_removed"], now)
	}
}

func TestReconcileRulePackRegistryRemovedPackSkipsNodeRetractWhenRetractNodesFalse(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 15, 14, 0, 0, 0, time.UTC)
	cp := testCompiledPack("pack_shared_nodes", "1.0.0", "sha256:shared", rulepack.SourceEmbedded)
	cp.RetractNodes = false
	removed := compiledPackToRegistryRecord(cp, now.Add(-time.Hour))

	store := &fakeRulePackRegistryStore{
		records: []pgrulepack.Record{removed},
		activeScopes: []pgrulepack.ActiveScope{
			{ScopeID: "scope-1", ActiveGenerationID: "gen-1"},
		},
	}
	queue := &fakeReconcileQueue{}
	rec := &recordingRetracter{eventLog: &store.eventLog}

	summary, err := reconcileRulePackRegistry(
		context.Background(),
		nil,
		nil,
		store,
		queue,
		rulePackRetracter{Edges: rec, Properties: rec, Nodes: rec},
		now,
		nil,
	)
	if err != nil {
		t.Fatalf("reconcileRulePackRegistry() error = %v", err)
	}
	if summary.Retired != 1 || summary.Retracted != 2 {
		t.Fatalf("summary = %+v, want Retired=1 Retracted=2", summary)
	}
	if len(rec.nodeSpecs) != 0 {
		t.Fatalf("expected zero node retract calls when retract_nodes=false, got %+v", rec.nodeSpecs)
	}
	wantOrder := []string{
		"retract_edge:LOGS_TO",
		"retract_node_properties:CloudResource",
		"mark_retired:pack_shared_nodes",
	}
	if !slices.Equal(store.eventLog, wantOrder) {
		t.Fatalf("event order = %v, want %v", store.eventLog, wantOrder)
	}
}

func TestReconcileRulePackRegistryRetractionFailureFailsClosedWithoutMarkRetired(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 15, 15, 0, 0, 0, time.UTC)
	removed := compiledPackToRegistryRecord(
		testCompiledPack("pack_fail_retract", "1.0.0", "sha256:fail", rulepack.SourceExternal),
		now.Add(-time.Hour),
	)

	store := &fakeRulePackRegistryStore{
		records: []pgrulepack.Record{removed},
		activeScopes: []pgrulepack.ActiveScope{
			{ScopeID: "scope-1", ActiveGenerationID: "gen-1"},
		},
	}
	sentinel := errors.New("neo4j unavailable")
	rec := &recordingRetracter{
		eventLog: &store.eventLog,
		propErr:  sentinel,
	}

	_, err := reconcileRulePackRegistry(
		context.Background(),
		nil,
		nil,
		store,
		&fakeReconcileQueue{},
		rulePackRetracter{Edges: rec, Properties: rec, Nodes: rec},
		now,
		nil,
	)
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want wrapped %v", err, sentinel)
	}
	if len(store.retiredNames) != 0 {
		t.Fatalf("MarkRetired must not be called after retract failure, got %v", store.retiredNames)
	}
	if len(rec.nodeSpecs) != 0 {
		t.Fatalf("node retract must not run after property retract failure, got %+v", rec.nodeSpecs)
	}
}

func TestReconcileRulePackRegistryMetadataOnlyChangeSkipsScopeReproject(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 15, 16, 0, 0, 0, time.UTC)
	oldPack := testCompiledPack("pack_meta", "1.0.0", "sha256:same", rulepack.SourceEmbedded)
	newPack := testCompiledPack("pack_meta", "1.0.0", "sha256:same", rulepack.SourceEmbedded)
	newPack.Pack.Metadata.Description = "Updated description only"

	store := &fakeRulePackRegistryStore{
		records: []pgrulepack.Record{compiledPackToRegistryRecord(oldPack, now.Add(-time.Hour))},
		activeScopes: []pgrulepack.ActiveScope{
			{ScopeID: "scope-1", ActiveGenerationID: "gen-1"},
		},
	}
	queue := &fakeReconcileQueue{}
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
		t.Fatalf("reconcileRulePackRegistry() error = %v", err)
	}
	if summary.Changed != 1 || summary.Reopened != 0 || summary.Enqueued != 0 || store.listScopesCalls != 0 || len(store.listScopesForKindsCalls) != 0 {
		t.Fatalf("summary=%+v listScopes=%d listScopesForKinds=%d, want Changed=1 with zero scope reproject",
			summary, store.listScopesCalls, len(store.listScopesForKindsCalls))
	}
	if len(store.upserted) != 1 || store.upserted[0].PackMetadata.Description != "Updated description only" {
		t.Fatalf("upserted = %+v", store.upserted)
	}
}

func TestReconcileRulePackRegistryReactivatedPackReprojectsAndAlreadyRetiredIgnored(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 15, 17, 0, 0, 0, time.UTC)
	cp := testCompiledPack("pack_return", "1.0.0", "sha256:ret", rulepack.SourceExternal)
	priorRetired := compiledPackToRegistryRecord(cp, now.Add(-2*time.Hour))
	priorRetired.Status = pgrulepack.StatusRetired
	retiredAt := now.Add(-time.Hour)
	priorRetired.RetiredAt = &retiredAt

	stillRetired := compiledPackToRegistryRecord(
		testCompiledPack("pack_stay_retired", "1.0.0", "sha256:old", rulepack.SourceExternal),
		now.Add(-2*time.Hour),
	)
	stillRetired.Status = pgrulepack.StatusRetired
	stillRetired.RetiredAt = &retiredAt

	store := &fakeRulePackRegistryStore{
		records: []pgrulepack.Record{priorRetired, stillRetired},
		activeScopes: []pgrulepack.ActiveScope{
			{ScopeID: "scope-1", ActiveGenerationID: "gen-1"},
		},
	}
	queue := &fakeReconcileQueue{}
	rec := &recordingRetracter{eventLog: &store.eventLog}

	summary, err := reconcileRulePackRegistry(
		context.Background(),
		[]rulepack.CompiledPack{cp},
		nil,
		store,
		queue,
		rulePackRetracter{Edges: rec, Properties: rec, Nodes: rec},
		now,
		nil,
	)
	if err != nil {
		t.Fatalf("reconcileRulePackRegistry() error = %v", err)
	}
	if summary.Changed != 1 || summary.Enqueued != 1 || summary.Retired != 0 || summary.Retracted != 0 {
		t.Fatalf("summary = %+v, want Changed=1 Enqueued=1 Retired=0 Retracted=0", summary)
	}
	if len(store.retiredNames) != 0 {
		t.Fatalf("already-retired pack must not be retired again: %v", store.retiredNames)
	}
}

type failingRulePackRegistryDB struct {
	fakeReducerTransactionalDB
	err error
}

func (f *failingRulePackRegistryDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if strings.Contains(query, "FROM rule_pack_registry") {
		return nil, f.err
	}
	return f.fakeReducerTransactionalDB.QueryContext(ctx, query, args...)
}

func TestBuildReducerServiceReconcilesRulePackRegistryAndFailsClosed(t *testing.T) {
	t.Parallel()

	database := &fakeReducerTransactionalDB{}
	if _, err := buildReducerService(
		context.Background(),
		database,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(database),
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(string) string { return "" }),
		nil,
		nil,
		nil,
		nil,
	); err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	upserts := 0
	for _, call := range database.execs {
		if strings.Contains(call.query, "INSERT INTO rule_pack_registry") {
			upserts++
		}
	}
	if upserts == 0 {
		t.Fatal("buildReducerService() issued zero INSERT INTO rule_pack_registry statements for bundled packs")
	}

	sentinel := errors.New("registry table unreachable")
	failDB := &failingRulePackRegistryDB{err: sentinel}
	_, err := buildReducerService(
		context.Background(),
		failDB,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(failDB),
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(string) string { return "" }),
		nil,
		nil,
		nil,
		nil,
	)
	if !errors.Is(err, sentinel) {
		t.Fatalf("buildReducerService() error = %v, want wrapped %v", err, sentinel)
	}
}

func TestReconcileRulePackRegistryClaimDomainsFilterSkipsUnclaimedPacks(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 15, 18, 0, 0, 0, time.UTC)
	claimedAdded := testCompiledPack("pack_claimed", "1.0.0", "sha256:c1", rulepack.SourceExternal)
	unclaimedAdded := testCompiledPack("pack_unclaimed", "1.0.0", "sha256:u1", rulepack.SourceExternal)
	claimedRemoved := compiledPackToRegistryRecord(
		testCompiledPack("pack_claimed_removed", "1.0.0", "sha256:cr", rulepack.SourceExternal),
		now.Add(-time.Hour),
	)
	unclaimedRemoved := compiledPackToRegistryRecord(
		testCompiledPack("pack_unclaimed_removed", "1.0.0", "sha256:ur", rulepack.SourceExternal),
		now.Add(-time.Hour),
	)

	store := &fakeRulePackRegistryStore{
		records: []pgrulepack.Record{claimedRemoved, unclaimedRemoved},
		activeScopes: []pgrulepack.ActiveScope{
			{ScopeID: "scope-aws", ActiveGenerationID: "gen-aws"},
		},
	}
	queue := &fakeReconcileQueue{}
	rec := &recordingRetracter{eventLog: &store.eventLog}

	claimDomains := []reducercontract.Domain{
		claimedAdded.Domain,
		reducercontract.Domain(claimedRemoved.Domain),
	}

	summary, err := reconcileRulePackRegistry(
		context.Background(),
		[]rulepack.CompiledPack{claimedAdded, unclaimedAdded},
		claimDomains,
		store,
		queue,
		rulePackRetracter{Edges: rec, Properties: rec, Nodes: rec},
		now,
		nil,
	)
	if err != nil {
		t.Fatalf("reconcileRulePackRegistry() error = %v", err)
	}
	if summary.Added != 1 || summary.Enqueued != 1 || summary.Retired != 1 {
		t.Fatalf("summary = %+v, want Added=1 Enqueued=1 Retired=1", summary)
	}
	if len(store.upserted) != 1 || store.upserted[0].Name != "pack_claimed" {
		t.Fatalf("upserted = %+v, want only pack_claimed", store.upserted)
	}
	if len(queue.enqueued) != 1 || queue.enqueued[0].Domain != claimedAdded.Domain {
		t.Fatalf("enqueued = %+v, want only claimed domain", queue.enqueued)
	}
	if !slices.Equal(store.retiredNames, []string{"pack_claimed_removed"}) {
		t.Fatalf("retiredNames = %v, want [pack_claimed_removed]", store.retiredNames)
	}
}

func TestReconcileRulePackRegistryScopesReprojectToMatchingFactKinds(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.April, 15, 19, 0, 0, 0, time.UTC)
	cp := testCompiledPack("pack_s3", "1.0.0", "sha256:s3", rulepack.SourceEmbedded)
	cp.Pack.Inputs = []pack.Input{
		{Name: "posture", FactKind: "s3_bucket_posture", Scope: pack.ScopeMode("scope")},
		{Name: "res", FactKind: "aws_resource", Scope: pack.ScopeMode("scope")},
		{Name: "dup_res", FactKind: "aws_resource", Scope: pack.ScopeMode("scope")},
	}

	store := &fakeRulePackRegistryStore{
		activeScopes: []pgrulepack.ActiveScope{
			{ScopeID: "scope-git", ActiveGenerationID: "gen-git"},
			{ScopeID: "scope-aws", ActiveGenerationID: "gen-aws"},
			{ScopeID: "scope-s3", ActiveGenerationID: "gen-s3"},
		},
		scopesByFactKind: map[string][]pgrulepack.ActiveScope{
			"aws_resource":      {{ScopeID: "scope-aws", ActiveGenerationID: "gen-aws"}},
			"s3_bucket_posture": {{ScopeID: "scope-s3", ActiveGenerationID: "gen-s3"}},
		},
	}
	queue := &fakeReconcileQueue{}
	rec := &recordingRetracter{eventLog: &store.eventLog}

	summary, err := reconcileRulePackRegistry(
		context.Background(),
		[]rulepack.CompiledPack{cp},
		nil,
		store,
		queue,
		rulePackRetracter{Edges: rec, Properties: rec, Nodes: rec},
		now,
		nil,
	)
	if err != nil {
		t.Fatalf("reconcileRulePackRegistry() error = %v", err)
	}
	if summary.Added != 1 || summary.Enqueued != 2 || summary.Reopened != 0 {
		t.Fatalf("summary = %+v, want Added=1 Enqueued=2", summary)
	}
	if store.listScopesCalls != 0 {
		t.Fatalf("ListActiveScopes calls = %d, want 0 for reproject", store.listScopesCalls)
	}
	if len(store.listScopesForKindsCalls) != 1 || !slices.Equal(store.listScopesForKindsCalls[0], []string{"aws_resource", "s3_bucket_posture"}) {
		t.Fatalf("ListActiveScopesForFactKinds calls = %v, want [[aws_resource s3_bucket_posture]]", store.listScopesForKindsCalls)
	}
	gotScopes := make([]string, 0, len(queue.enqueued))
	for _, intent := range queue.enqueued {
		gotScopes = append(gotScopes, intent.ScopeID)
	}
	if !slices.Equal(gotScopes, []string{"scope-aws", "scope-s3"}) {
		t.Fatalf("enqueued scopes = %v, want [scope-aws scope-s3] (excluding scope-git)", gotScopes)
	}
}

func TestBuildReducerServiceSkipsUnclaimedRulePacksDuringStartupReconcile(t *testing.T) {
	t.Parallel()

	unclaimedDB := &fakeReducerTransactionalDB{}
	if _, err := buildReducerService(
		context.Background(),
		unclaimedDB,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(unclaimedDB),
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(key string) string {
			if key == reducerClaimDomainsEnv {
				return string(reducercontract.Domain("sql_relationship_materialization"))
			}
			return ""
		}),
		nil,
		nil,
		nil,
		nil,
	); err != nil {
		t.Fatalf("buildReducerService(unclaimed domain) error = %v", err)
	}
	for _, call := range unclaimedDB.execs {
		if strings.Contains(call.query, "INSERT INTO rule_pack_registry") {
			t.Fatalf("unexpected rule_pack_registry upsert for unclaimed domain: args=%v", call.args)
		}
	}

	claimedDB := &fakeReducerTransactionalDB{}
	if _, err := buildReducerService(
		context.Background(),
		claimedDB,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(claimedDB),
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(key string) string {
			if key == reducerClaimDomainsEnv {
				return string(reducercontract.Domain("s3_logs_to_materialization"))
			}
			return ""
		}),
		nil,
		nil,
		nil,
		nil,
	); err != nil {
		t.Fatalf("buildReducerService(claimed pack domain) error = %v", err)
	}
	upserts := 0
	for _, call := range claimedDB.execs {
		if strings.Contains(call.query, "INSERT INTO rule_pack_registry") {
			upserts++
			if len(call.args) < 2 || call.args[1] != "s3_logs_to_materialization" {
				t.Fatalf("unexpected upserted pack domain: args=%v", call.args)
			}
		}
	}
	if upserts != 1 {
		t.Fatalf("upserts for single claimed pack domain = %d, want 1", upserts)
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
)

type recordingAlertGraphProjector struct {
	inputs []graphmodel.SecurityAlertInput
	err    error
}

func (p *recordingAlertGraphProjector) ProjectSecurityAlerts(_ context.Context, in graphmodel.SecurityAlertInput) (graphmodel.WriteStats, error) {
	p.inputs = append(p.inputs, in)
	return graphmodel.WriteStats{}, p.err
}

// TestSecurityAlertReconciliationProjectsAlertGraph proves the handler loads
// all three alert kinds and projects them into the graph once per
// generation, never on a later partition, and fails the intent on a graph
// error.
func TestSecurityAlertReconciliationProjectsAlertGraph(t *testing.T) {
	t.Parallel()

	const scopeID, genID = "security-alert://github/example-org", "gen-1"
	dep := facts.Envelope{
		FactID: "dep-1", ScopeID: scopeID, GenerationID: genID, FactKind: facts.SecurityAlertRepositoryAlertFactKind,
		Payload: map[string]any{"repository_id": "repository:r1"},
	}
	code := facts.Envelope{
		FactID: "code-1", ScopeID: scopeID, GenerationID: genID, FactKind: facts.SecurityAlertCodeScanningAlertFactKind,
		Payload: map[string]any{"repository_id": "repository:r1", "rule_id": "js/xss"},
	}
	other := facts.Envelope{FactID: "other", ScopeID: scopeID, GenerationID: genID, FactKind: "unrelated.kind"}
	noop := func([]ProviderSecurityAlert, []facts.Envelope) []SecurityAlertConsumption { return nil }
	intent := func(payload map[string]any) reducercontract.Intent {
		return reducercontract.Intent{
			IntentID: "intent-graph", ScopeID: scopeID, GenerationID: genID,
			Domain: reducercontract.DomainSecurityAlertReconciliation, AttemptCount: 1, Payload: payload,
		}
	}
	for _, tc := range []struct {
		name    string
		payload map[string]any
		want    int
	}{
		{"unpartitioned", nil, 1},
		{"later partition", map[string]any{"partition_index": 1, "partition_count": 2, "partition_repository_ids": []any{"repository:r2"}, "include_unscoped_alerts": false}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			projector := &recordingAlertGraphProjector{}
			handler := SecurityAlertReconciliationHandler{
				FactLoader:                  &kindFilteringAlertLoader{scopeFacts: []facts.Envelope{dep, code, other}},
				Writer:                      &recordingSecurityAlertReconciliationWriter{},
				ExtractManifestConsumptions: noop,
				GraphProjector:              projector,
			}
			if _, err := handler.Handle(context.Background(), intent(tc.payload)); err != nil {
				t.Fatalf("Handle: %v", err)
			}
			if len(projector.inputs) != tc.want {
				t.Fatalf("graph calls = %d, want %d", len(projector.inputs), tc.want)
			}
			if tc.want == 1 && len(projector.inputs[0].Envelopes) != 2 {
				t.Fatalf("graph envelopes = %d, want the two alert facts", len(projector.inputs[0].Envelopes))
			}
		})
	}

	sentinel := errors.New("neo4j down")
	handler := SecurityAlertReconciliationHandler{
		FactLoader: &kindFilteringAlertLoader{scopeFacts: []facts.Envelope{dep}}, Writer: &recordingSecurityAlertReconciliationWriter{},
		ExtractManifestConsumptions: noop, GraphProjector: &recordingAlertGraphProjector{err: sentinel},
	}
	if _, err := handler.Handle(context.Background(), intent(nil)); !errors.Is(err, sentinel) {
		t.Fatalf("Handle error = %v, want the graph error wrapped", err)
	}
}

// graphKindFailingAlertLoader fails only the graph's own alert-kind load, so
// the handler's earlier loads succeed and the error comes from the graph path.
type graphKindFailingAlertLoader struct {
	kindFilteringAlertLoader
	err error
}

func (l *graphKindFailingAlertLoader) ListFactsByKind(ctx context.Context, scopeID, generationID string, kinds []string) ([]facts.Envelope, error) {
	if slices.Equal(kinds, graphmodel.SecurityAlertFactKinds()) {
		return nil, l.err
	}
	return l.kindFilteringAlertLoader.ListFactsByKind(ctx, scopeID, generationID, kinds)
}

// TestSecurityAlertReconciliationGraphFactLoadErrorFailsIntent proves a
// failed graph fact load fails the intent with the cause wrapped, before any
// graph write.
func TestSecurityAlertReconciliationGraphFactLoadErrorFailsIntent(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("fact store down")
	projector := &recordingAlertGraphProjector{}
	handler := SecurityAlertReconciliationHandler{
		FactLoader:                  &graphKindFailingAlertLoader{err: sentinel},
		Writer:                      &recordingSecurityAlertReconciliationWriter{},
		ExtractManifestConsumptions: func([]ProviderSecurityAlert, []facts.Envelope) []SecurityAlertConsumption { return nil },
		GraphProjector:              projector,
	}
	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "intent-graph-load", ScopeID: "security-alert://github/example-org", GenerationID: "gen-1",
		Domain: reducercontract.DomainSecurityAlertReconciliation, AttemptCount: 1,
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("Handle error = %v, want the graph fact load error wrapped", err)
	}
	if len(projector.inputs) != 0 {
		t.Fatalf("graph projector ran %d times after a failed fact load", len(projector.inputs))
	}
}

func activeRepositoryFact(id, name, fullName string) facts.Envelope {
	return facts.Envelope{
		FactID: "repo-" + id, ScopeID: "git://" + id, GenerationID: "g", FactKind: factload.FactKindRepository,
		Payload: map[string]any{"graph_id": id, "name": name, "full_name": fullName},
	}
}

// TestSecurityAlertGraphRepositoryResolver proves the graph's repository
// resolution over the active repository index: an already canonical id is
// kept, a provider-scoped id resolves through its org/repo slug or repository
// name to exactly one canonical repository, and an unmatched or ambiguous
// (two repositories) identity fails closed.
func TestSecurityAlertGraphRepositoryResolver(t *testing.T) {
	t.Parallel()

	resolve := newSecurityAlertGraphRepositoryResolver([]facts.Envelope{
		activeRepositoryFact("repository:r_api00001", "api", "example-org/api"),
		activeRepositoryFact("repository:r_web00001", "web", "example-org/web"),
		activeRepositoryFact("repository:r_web00002", "web", "other-org/web"),
		activeRepositoryFact("repository:r_lib00001", "lib", "example-org/lib"),
		activeRepositoryFact("repository:r_lib00002", "lib", "example-org/lib"),
	})
	for _, tc := range []struct {
		name, repoID, repoName string
		want                   graphmodel.RepositoryResolution
	}{
		{"canonical kept", "repository:r_api00001", "", graphmodel.RepositoryResolution{RepositoryID: "repository:r_api00001", Outcome: graphmodel.RepositoryResolved}},
		{"canonical kept even when not active", "repository:r_gone0001", "", graphmodel.RepositoryResolution{RepositoryID: "repository:r_gone0001", Outcome: graphmodel.RepositoryResolved}},
		{"provider slug", "security-alert:github:example-org/api", "", graphmodel.RepositoryResolution{RepositoryID: "repository:r_api00001", Outcome: graphmodel.RepositoryResolved}},
		{"slug case-insensitive", "security-alert:github:Example-Org/API", "", graphmodel.RepositoryResolution{RepositoryID: "repository:r_api00001", Outcome: graphmodel.RepositoryResolved}},
		{"slug disambiguates a shared name", "security-alert:github:other-org/web", "web", graphmodel.RepositoryResolution{RepositoryID: "repository:r_web00002", Outcome: graphmodel.RepositoryResolved}},
		{"short name only is ambiguous", "web", "web", graphmodel.RepositoryResolution{Outcome: graphmodel.RepositoryAmbiguous}},
		{"two repositories share a slug", "security-alert:github:example-org/lib", "", graphmodel.RepositoryResolution{Outcome: graphmodel.RepositoryAmbiguous}},
		{"unmatched", "security-alert:github:example-org/missing", "missing", graphmodel.RepositoryResolution{Outcome: graphmodel.RepositoryUnresolved}},
		{"blank", "", "", graphmodel.RepositoryResolution{Outcome: graphmodel.RepositoryUnresolved}},
	} {
		if got := resolve.resolve(tc.repoID, tc.repoName); got != tc.want {
			t.Errorf("%s: resolve(%q, %q) = %#v, want %#v", tc.name, tc.repoID, tc.repoName, got, tc.want)
		}
	}
	if got := resolve.summary(); got.resolved != 5 || got.ambiguous != 2 || got.unresolved != 2 {
		t.Fatalf("summary = %#v, want each distinct identity counted once", got)
	}
}

// repositoryAlertLoader adds the active repository catalog to the
// kind-filtering loader.
type repositoryAlertLoader struct {
	kindFilteringAlertLoader
	repositories []facts.Envelope
	calls        int
}

func (l *repositoryAlertLoader) ListActiveRepositoryFacts(context.Context) ([]facts.Envelope, error) {
	l.calls++
	return l.repositories, nil
}

// TestSecurityAlertReconciliationGraphResolvesCanonicalRepository proves the
// handler hands the graph projection a resolver over the active repository
// catalog, so a provider-scoped alert's FLAGS_REPOSITORY anchor is the
// canonical repository:r_<hex> id, and that a generation whose alerts are
// all canonical never loads the catalog.
func TestSecurityAlertReconciliationGraphResolvesCanonicalRepository(t *testing.T) {
	t.Parallel()

	const scopeID, genID = "security-alert://github/example-org", "gen-1"
	alert := facts.Envelope{
		FactID: "code-1", ScopeID: scopeID, GenerationID: genID, FactKind: facts.SecurityAlertCodeScanningAlertFactKind,
		Payload: map[string]any{"repository_id": "security-alert:github:example-org/api", "rule_id": "js/xss", "provider": "github", "provider_alert_id": "9"},
	}
	loader := &repositoryAlertLoader{
		kindFilteringAlertLoader: kindFilteringAlertLoader{scopeFacts: []facts.Envelope{alert}},
		repositories:             []facts.Envelope{activeRepositoryFact("repository:r_api00001", "api", "example-org/api")},
	}
	projector := graphmodel.NewProjector(&capturingGraphWriter{}, nil)
	recording := &recordingAlertGraphProjector{}
	handler := SecurityAlertReconciliationHandler{
		FactLoader: loader, Writer: &recordingSecurityAlertReconciliationWriter{},
		ExtractManifestConsumptions: func([]ProviderSecurityAlert, []facts.Envelope) []SecurityAlertConsumption { return nil },
		GraphProjector:              recording,
	}
	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "intent-graph-repo", ScopeID: scopeID, GenerationID: genID,
		Domain: reducercontract.DomainSecurityAlertReconciliation, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(recording.inputs) != 1 || recording.inputs[0].ResolveRepository == nil {
		t.Fatalf("graph inputs = %#v, want one input with a repository resolver", recording.inputs)
	}
	writer := &capturingGraphWriter{}
	projector.Writer = writer
	if _, err := projector.ProjectSecurityAlerts(context.Background(), recording.inputs[0]); err != nil {
		t.Fatal(err)
	}
	node := writer.write.Nodes[0]
	if node.Properties["repository_id"] != "repository:r_api00001" || len(node.Edges) != 1 ||
		node.Edges[0].Type != graphmodel.RelFlagsRepository || node.Edges[0].TargetKey != "repository:r_api00001" {
		t.Fatalf("node = %#v, want the canonical repository anchor", node)
	}

	canonical := alert
	canonical.Payload = map[string]any{"repository_id": "repository:r_api00001", "rule_id": "js/xss", "provider": "github", "provider_alert_id": "9"}
	loader = &repositoryAlertLoader{kindFilteringAlertLoader: kindFilteringAlertLoader{scopeFacts: []facts.Envelope{canonical}}}
	handler.FactLoader = loader
	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "intent-graph-canonical", ScopeID: scopeID, GenerationID: genID,
		Domain: reducercontract.DomainSecurityAlertReconciliation, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if loader.calls != 0 {
		t.Fatalf("catalog loads = %d, want none when every alert is canonical", loader.calls)
	}
}

// capturingGraphWriter records the security alert write.
type capturingGraphWriter struct{ write graphmodel.Write }

func (w *capturingGraphWriter) WriteSBOMAttestationGraph(context.Context, graphmodel.Write) (graphmodel.WriteStats, error) {
	return graphmodel.WriteStats{}, nil
}

func (w *capturingGraphWriter) WriteCICDGraph(context.Context, graphmodel.Write) (graphmodel.WriteStats, error) {
	return graphmodel.WriteStats{}, nil
}

func (w *capturingGraphWriter) WriteSecurityAlertGraph(_ context.Context, write graphmodel.Write) (graphmodel.WriteStats, error) {
	w.write = write
	return graphmodel.WriteStats{}, nil
}

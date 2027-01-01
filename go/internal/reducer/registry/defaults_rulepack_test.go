// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"context"
	"os"
	"slices"
	"testing"

	contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine/admission/decision"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

type stubEdges struct{}

func (stubEdges) WriteEdges(context.Context, generic.EdgeWriteSpec, []map[string]any, generic.Provenance) error {
	return nil
}
func (stubEdges) RetractEdges(context.Context, generic.EdgeRetractSpec) error { return nil }

type stubReader struct{}

func (stubReader) WithSnapshot(context.Context, func(rulepack.FactReader) error) error { return nil }

type stubAdmission struct{}

func (stubAdmission) WriteAdmissionDecisions(context.Context, []decision.AdmissionDecisionWrite) error {
	return nil
}

func compiledRulePack(t *testing.T, domain string) rulepack.CompiledPack {
	t.Helper()
	data, err := os.ReadFile("../../correlation/pack/testdata/aws/s3_logs_to.yaml")
	if err != nil {
		t.Fatal(err)
	}
	p, err := pack.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	cp, err := rulepack.Compile(p, rulepack.Entry{
		Domain: domain, WorkerLane: contractdomain.WorkerLaneCloudInfra,
		Grants: rulepack.Grants{Labels: []string{"CloudResource"}, EdgeTypes: []string{"LOGS_TO"}},
		Edges: map[string]rulepack.EdgeBinding{"LOGS_TO": {
			SourceLabel: "CloudResource", SourceKey: "uid", TargetLabel: "CloudResource", TargetKey: "uid",
		}},
	}, rulepack.SourceEmbedded)
	if err != nil {
		t.Fatal(err)
	}
	return cp
}

// TestRulePackDomainsRegisterThroughOneLoop proves a compiled pack becomes a
// registered domain with the shared handler and no per-domain wiring, and that
// a pack whose writer port is missing is not registered.
func TestRulePackDomainsRegisterThroughOneLoop(t *testing.T) {
	const domain = "rp_registry_test"
	cp := compiledRulePack(t, domain)
	undo, err := rulepack.RegisterDomains([]rulepack.CompiledPack{cp})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(undo)
	handlers := DefaultHandlers{
		RulePacks: []rulepack.CompiledPack{cp}, RulePackFactReader: stubReader{},
		RulePackEdgeWriter: stubEdges{}, AdmissionDecisionWriter: stubAdmission{},
	}
	defs := appendRulePackDomains(nil, handlers)
	if len(defs) != 1 || string(defs[0].Domain) != domain {
		t.Fatalf("definitions = %+v", defs)
	}
	if _, ok := defs[0].Handler.(rulepack.Handler); !ok {
		t.Fatalf("handler = %T, want rulepack.Handler", defs[0].Handler)
	}
	if err := defs[0].Validate(); err != nil {
		t.Fatal(err)
	}
	handlers.RulePackEdgeWriter = nil
	if got := appendRulePackDomains(nil, handlers); len(got) != 0 {
		t.Fatalf("registered %d packs without an edge writer", len(got))
	}
}

// TestRulePackDomainsRequireReaderAndAdmissionWriter proves each of the two
// mandatory ports independently gates registration.
func TestRulePackDomainsRequireReaderAndAdmissionWriter(t *testing.T) {
	const domain = "rp_registry_ports_test"
	cp := compiledRulePack(t, domain)
	base := DefaultHandlers{
		RulePacks: []rulepack.CompiledPack{cp}, RulePackFactReader: stubReader{},
		RulePackEdgeWriter: stubEdges{}, AdmissionDecisionWriter: stubAdmission{},
	}
	if got := appendRulePackDomains(nil, base); len(got) != 1 {
		t.Fatalf("fully wired registered %d packs, want 1", len(got))
	}
	noReader := base
	noReader.RulePackFactReader = nil
	if got := appendRulePackDomains(nil, noReader); len(got) != 0 {
		t.Fatalf("registered %d packs without a fact reader", len(got))
	}
	noAdmission := base
	noAdmission.AdmissionDecisionWriter = nil
	if got := appendRulePackDomains(nil, noAdmission); len(got) != 0 {
		t.Fatalf("registered %d packs without an admission writer", len(got))
	}
}

// TestRulePackWritersWiredPerOutputKind proves node and node_properties
// outputs each require their own writer port while findings need none.
func TestRulePackWritersWiredPerOutputKind(t *testing.T) {
	for _, tc := range []struct {
		kind   pack.OutputKind
		set    func(*DefaultHandlers)
		wantOK bool
	}{
		{pack.OutputNode, func(h *DefaultHandlers) {}, false},
		{pack.OutputNode, func(h *DefaultHandlers) { h.RulePackNodeWriter = stubNodes{} }, true},
		{pack.OutputNodeProperties, func(h *DefaultHandlers) {}, false},
		{pack.OutputNodeProperties, func(h *DefaultHandlers) { h.RulePackPropertyWriter = stubProps{} }, true},
		{pack.OutputFinding, func(h *DefaultHandlers) {}, true},
	} {
		var h DefaultHandlers
		tc.set(&h)
		p := pack.Pack{Outputs: []pack.Output{{Kind: tc.kind}}}
		if got := rulePackWritersWired(p, h); got != tc.wantOK {
			t.Errorf("kind %s wired=%v, want %v", tc.kind, got, tc.wantOK)
		}
	}
}

type stubNodes struct{ rulepack.NodeWriter }

type stubProps struct{ rulepack.PropertyWriter }

// TestMigratedCodeMetadataDomainsHaveNoLegacyDefaultHandler pins that
// codeowners_ownership and runtime_declaration_projection are absent from the
// static default catalog and from the handler catalog when no rule packs are
// wired, and register (as rulepack.Handler) only once the bundled packs and
// generic writers are wired.
func TestMigratedCodeMetadataDomainsHaveNoLegacyDefaultHandler(t *testing.T) {
	migrated := []reducercontract.Domain{
		reducercontract.DomainCodeownersOwnership,
		reducercontract.DomainRuntimeDeclarationProjection,
	}
	for _, def := range DefaultDomainDefinitions() {
		if slices.Contains(migrated, def.Domain) {
			t.Errorf("DefaultDomainDefinitions() still lists migrated domain %s", def.Domain)
		}
	}
	withoutPacks := implementedDefaultDomainDefinitions(DefaultHandlers{
		FactLoader:      &stubFactLoader{},
		ReadinessLookup: readyLookup(true, true),
	})
	for _, def := range withoutPacks {
		if slices.Contains(migrated, def.Domain) {
			t.Errorf("%s registered without compiled rule packs (handler %T)", def.Domain, def.Handler)
		}
	}

	packs := loadWave0BRulePacks(t)
	withPacks := implementedDefaultDomainDefinitions(wave0BRulePackHandlers(packs, &recordingGraphProjectionPhasePublisher{}))
	for _, domain := range migrated {
		idx := slices.IndexFunc(withPacks, func(d DomainDefinition) bool { return d.Domain == domain })
		if idx < 0 {
			t.Errorf("%s not registered after wiring bundled packs and generic writers", domain)
			continue
		}
		if _, ok := withPacks[idx].Handler.(rulepack.Handler); !ok {
			t.Errorf("%s handler = %T, want rulepack.Handler", domain, withPacks[idx].Handler)
		}
	}
}

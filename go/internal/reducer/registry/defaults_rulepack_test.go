// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"context"
	"os"
	"testing"

	contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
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

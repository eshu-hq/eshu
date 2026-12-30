// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/fanout"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

const manifestTriggerScope = "git-repo-checkout"

type stubManifestPort struct {
	*stubFanOut
	generations    []fanout.ManifestDependencyGeneration
	readErr        error
	reads          int
	stamps         []string
	markerInFlight []string
	nonMarkerReads int
}

func (p *stubManifestPort) FindInFlightNonMarkerScopes(_ context.Context, _ string) ([]string, error) {
	p.nonMarkerReads++
	p.stubFanOut.reads = append(p.stubFanOut.reads, "in-flight")
	if p.inFlightErr != nil {
		return nil, p.inFlightErr
	}
	var out []string
	for _, scope := range p.inFlight {
		if !slices.Contains(p.markerInFlight, scope) {
			out = append(out, scope)
		}
	}
	return out, nil
}

func (p *stubManifestPort) RecordManifestTriggerCompleted(_ context.Context, _ reducercontract.Intent, baselineGenerationID string) error {
	p.stamps = append(p.stamps, baselineGenerationID)
	if p.payload != nil {
		p.payload[fanout.PayloadKeyManifestTriggerCompleted] = map[string]any{"baseline_generation_id": baselineGenerationID}
	}
	return nil
}

func (p *stubManifestPort) ReadManifestDependencyGeneration(_ context.Context, _, _ string) (fanout.ManifestDependencyGeneration, error) {
	p.reads++
	if p.readErr != nil {
		return fanout.ManifestDependencyGeneration{}, p.readErr
	}
	index := min(p.reads-1, len(p.generations)-1)
	return p.generations[index], nil
}

type manifestTestRunner struct {
	runner fanout.FanoutRunner
}

func (r manifestTestRunner) Handle(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	res, handled, err := r.runner.HandleManifestTrigger(ctx, intent)
	if err == nil && !handled {
		return res, fmt.Errorf("HandleManifestTrigger returned handled=false for intent %q", intent.IntentID)
	}
	return res, err
}

func manifestHandler(_ *testing.T, port fanout.SupplyChainImpactFanOut, inst *telemetry.Instruments) (manifestTestRunner, struct{}) {
	return manifestTestRunner{runner: fanout.FanoutRunner{FanOut: port, Instruments: inst}}, struct{}{}
}

func manifestIntent(attempt int, payload map[string]any) reducercontract.Intent {
	merged := map[string]any{fanout.PayloadKeyTrigger: fanout.TriggerManifestDependency}
	for key, value := range payload {
		merged[key] = value
	}
	return reducercontract.Intent{
		IntentID:     "intent-manifest",
		ScopeID:      manifestTriggerScope,
		GenerationID: "gen-new",
		SourceSystem: "git",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "manifest dependency evidence observed",
		AttemptCount: attempt,
		Payload:      merged,
	}
}

func deltaRepositoryFact(changed, deleted []string) facts.Envelope {
	toAny := func(paths []string) []any {
		out := make([]any, 0, len(paths))
		for _, p := range paths {
			out = append(out, p)
		}
		return out
	}
	return facts.Envelope{
		FactID:   "repo-delta",
		FactKind: "repository",
		Payload: map[string]any{
			"delta_generation":             true,
			"path":                         "/repos/checkout",
			"delta_relative_paths":         toAny(changed),
			"delta_deleted_relative_paths": toAny(deleted),
		},
	}
}

func npmHolder(scope, name string) fanout.PackageHolderCandidate {
	return fanout.PackageHolderCandidate{
		ScopeID: scope, Ecosystem: "npm", PackageName: name,
		PURL: "pkg:npm/" + name, PackageID: "npm://registry.npmjs.org/" + name,
	}
}

func standardCandidates() []fanout.PackageHolderCandidate {
	return []fanout.PackageHolderCandidate{
		npmHolder("vuln-intel://osv/a", "lodash"),
		npmHolder("vuln-intel://osv/b", "lodash"),
		npmHolder("vuln-intel://osv/c", "left-pad"),
		npmHolder("vuln-intel://osv/d", "unrelated"),
		npmHolder(manifestTriggerScope, "lodash"),
	}
}

func activeFullChange() fanout.ManifestDependencyGeneration {
	return fanout.ManifestDependencyGeneration{
		Activation: fanout.ManifestGenerationActive,
		Current: fanout.ManifestDependencyView{Rows: []facts.Envelope{
			testutil.DepRow("new-lodash", "package-lock.json", "lodash", "4.17.21"),
			testutil.DepRow("new-react", "package-lock.json", "react", "18.0.0"),
		}},
		HasBaseline: true,
		Baseline: fanout.ManifestDependencyView{Rows: []facts.Envelope{
			testutil.DepRow("old-lodash", "package-lock.json", "lodash", "4.17.20"),
			testutil.DepRow("old-react", "package-lock.json", "react", "18.0.0"),
			testutil.DepRow("old-left-pad", "package-lock.json", "left-pad", "1.3.0"),
		}},
	}
}

func scopedStampPayload(cves ...string) map[string]any {
	ids := make([]any, 0, len(cves))
	for _, id := range cves {
		ids = append(ids, id)
	}
	return map[string]any{evidence.PayloadKeyFanOutOrigin: map[string]any{
		"scope_id": "scope:src", "generation_id": "gen-src", "intent_id": "intent-src",
		"cves": ids,
	}}
}

func fanOutCauseCount(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	out := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_fanout_total" {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				cause, _ := dp.Attributes.Value("cause")
				outcome, _ := dp.Attributes.Value("outcome")
				out[cause.AsString()+"/"+outcome.AsString()] += dp.Value
			}
		}
	}
	return out
}

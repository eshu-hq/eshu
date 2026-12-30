// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
)

func TestReachabilityBuilders(t *testing.T) {
	t.Parallel()

	goEnv := GoAffectedPackageEnvelopeWithRange(t, "GO-2026-0001", "example.com/mod",
		[]map[string]any{{"type": "SEMVER", "events": []map[string]any{{"introduced": "0"}, {"fixed": "v1.3.0"}}}},
		[]string{"v1.3.0"})
	if goEnv.FactKind != chain.VulnerabilityAffectedPackageFactKind {
		t.Fatalf("FactKind = %q, want affected-package kind", goEnv.FactKind)
	}
	if goEnv.FactID == "" || goEnv.Payload["module_path"] != "example.com/mod" {
		t.Fatalf("GoAffectedPackageEnvelopeWithRange = %+v", goEnv)
	}

	plain := GoAffectedPackageEnvelope(t, "GO-2026-0001", RealShapeModule)
	if plain.FactID == "" || plain.FactKind == "" {
		t.Fatalf("GoAffectedPackageEnvelope incomplete: %+v", plain)
	}
	module := GoModuleEvidenceEnvelope(t, RealShapeRepositoryID, "go.mod", RealShapeModule, RealShapeVersion, false, "", "")
	if module.FactID == "" || module.FactKind == "" {
		t.Fatalf("GoModuleEvidenceEnvelope incomplete: %+v", module)
	}
	reach := GoReachabilityEnvelope(t, RealShapeRepositoryID, "GO-2026-0001", RealShapeModule,
		RealShapeVersion, "example.com/mod/pkg", "Vulnerable", "function")
	if reach.FactID == "" || reach.FactKind == "" {
		t.Fatalf("GoReachabilityEnvelope incomplete: %+v", reach)
	}

	mustEnvelope(t, "JSTSPackageAPIFileFact",
		JSTSPackageAPIFileFact("jsts-1", RepositoryID, "src/index.ts", "typescript",
			[]map[string]any{}, []map[string]any{}, []map[string]any{}), "jsts-1")

	stream := LoadGovulncheckStream(t, "xtext_v0_3_5_symbol_source.jsonl")
	if len(stream.Findings) == 0 {
		t.Fatal("LoadGovulncheckStream decoded no findings")
	}
	impact := RealShapeImpactEnvelopes(t, stream, nil)
	if len(impact) == 0 {
		t.Fatal("RealShapeImpactEnvelopes returned no envelopes")
	}

	if !ContainsString([]string{"a", "b"}, "a") || ContainsString([]string{"a"}, "z") {
		t.Fatal("ContainsString misreported membership")
	}
}

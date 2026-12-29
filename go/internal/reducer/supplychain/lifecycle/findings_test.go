// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package lifecycle

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/env/eol"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

func TestStandalonePriorityAndAttachProvenanceMetadata(t *testing.T) {
	t.Parallel()

	risk := supplychainmodel.EOLRisk{
		Status:            eol.StatusEOL,
		Cycle:             "2.3",
		EOLDate:           "2016-06-30",
		MaintenanceStatus: eol.MaintenanceUnmaintained,
		Product:           "seam",
		Vendor:            "redhat",
		Reason:            "JBoss Seam retired and unmaintained",
	}
	score, bucket, reason := StandalonePriority(risk)
	if score != 70 || bucket != "high" || reason == "" {
		t.Fatalf("StandalonePriority = (%d, %q, %q), want (70, high, non-empty)", score, bucket, reason)
	}
	if advID := StandaloneAdvisoryID(risk); advID != "eol:seam:2.3" {
		t.Fatalf("StandaloneAdvisoryID = %q, want eol:seam:2.3", advID)
	}

	prov := AttachProvenanceMetadata(nil, FindingMetadata{
		EOLRisk:             &risk,
		SubjectKind:         "ami",
		SubjectID:           "ami-0legacy123",
		MatchConfidenceTier: "cpe_exact",
	})
	if prov["subject_kind"] != "ami" || prov["subject_id"] != "ami-0legacy123" || prov["match_confidence_tier"] != "cpe_exact" {
		t.Fatalf("provenance metadata = %+v", prov)
	}
	rawEOL, ok := prov["eol_risk"].(map[string]any)
	if !ok || rawEOL["status"] != eol.StatusEOL || rawEOL["eol_date"] != "2016-06-30" {
		t.Fatalf("provenance eol_risk = %+v", prov["eol_risk"])
	}
}

func TestResolveRuntimeDeclarationInvalidReturnsDecodeErrorAndValidResolves(t *testing.T) {
	t.Parallel()

	asOf := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)

	malformed := facts.Envelope{
		FactID:   "rt-bad",
		FactKind: facts.RuntimeDeclarationVersionFactKind,
		Payload:  map[string]any{"runtime": "java"},
	}
	if _, ok, err := ResolveRuntimeDeclaration(malformed, asOf); err == nil || ok {
		t.Fatalf("ResolveRuntimeDeclaration(malformed) = (ok=%v, err=%v), want decode error for quarantine", ok, err)
	}

	valid := facts.Envelope{
		FactID:   "rt-java7",
		FactKind: facts.RuntimeDeclarationVersionFactKind,
		Payload: map[string]any{
			"repo_id":       "repo:legacy-java",
			"relative_path": ".java-version",
			"scope_dir":     ".",
			"line_number":   1,
			"order_index":   0,
			"source_kind":   "java_version_file",
			"runtime":       "java",
			"raw_spec":      "1.7.0_80",
			"spec_kind":     "exact",
			"version_major": 7,
			"distribution":  "openjdk",
		},
	}
	spec, ok, err := ResolveRuntimeDeclaration(valid, asOf)
	if err != nil || !ok {
		t.Fatalf("ResolveRuntimeDeclaration(valid) = (ok=%v, err=%v), want actionable spec", ok, err)
	}
	if spec.EOLRisk.Product != "java" || spec.EOLRisk.Status != eol.StatusEOL {
		t.Fatalf("spec.EOLRisk = %+v, want eol java", spec.EOLRisk)
	}
}

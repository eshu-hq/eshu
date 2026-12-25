// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	query "github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/apicontract/packet"
	"github.com/eshu-hq/eshu/go/internal/cli/investigation"
)

func runExportWithDeps(t *testing.T, args []string, deps investigation.Deps) (string, error) {
	t.Helper()
	prev := investigationExportDepsValue
	investigationExportDepsValue = deps
	t.Cleanup(func() { investigationExportDepsValue = prev })

	cmd := newInvestigationExportCommand()
	out := &strBuf{}
	cmd.SetOut(out)
	cmd.SetErr(out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

type strBuf struct{ b []byte }

func (s *strBuf) Write(p []byte) (int, error) { s.b = append(s.b, p...); return len(p), nil }
func (s *strBuf) String() string              { return string(s.b) }

func TestInvestigationExportDeployableUnit(t *testing.T) {
	var gotParams url.Values
	deps := investigation.Deps{
		FetchAdmissionDecisions: func(_ investigation.Client, params url.Values) (investigation.AdmissionDecisionsEnvelope, error) {
			gotParams = params
			env := investigation.AdmissionDecisionsEnvelope{Truth: &query.TruthEnvelope{Level: query.TruthLevelExact, Basis: query.TruthBasisAuthoritativeGraph, Freshness: query.TruthFreshness{State: query.FreshnessFresh}}}
			env.Data.Decisions = []packet.AdmissionDecisionResult{
				{DecisionID: "d1", Domain: "deployable_unit_correlation", State: "admitted", ScopeID: "s1", GenerationID: "g1", AnchorKind: "repository", AnchorID: "repo-1", CandidateKind: "deployable_unit", CandidateID: "w1", CanonicalWrite: packet.AdmissionDecisionCanonicalWrite{Written: true, TargetKind: "CORRELATES_DEPLOYABLE_UNIT", TargetID: "w1"}},
			}
			return env, nil
		},
	}
	out, err := runExportWithDeps(t, []string{"--family", "deployable_unit", "--subject", "scope_id=s1", "--subject", "generation_id=g1", "--subject", "repository_id=repo-1", "--subject", "workload_id=w1", "--format", "json"}, deps)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if gotParams.Get("domain") != "deployable_unit_correlation" || gotParams.Get("scope_id") != "s1" || gotParams.Get("generation_id") != "g1" || gotParams.Get("anchor_kind") != "repository" || gotParams.Get("anchor_id") != "repo-1" {
		t.Errorf("params = %v, want persisted domain, scope, generation, and repository anchor set", gotParams)
	}
	var pkt packet.InvestigationEvidencePacket
	if err := json.Unmarshal([]byte(out), &pkt); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if pkt.Identity.Family != packet.InvestigationFamilyDeployableUnit || !pkt.Answer.Supported {
		t.Errorf("packet family/supported wrong: %q supported=%t", pkt.Identity.Family, pkt.Answer.Supported)
	}
}

func TestInvestigationExportDeployableUnitRequiresScopeAndGeneration(t *testing.T) {
	deps := investigation.Deps{
		FetchAdmissionDecisions: func(investigation.Client, url.Values) (investigation.AdmissionDecisionsEnvelope, error) {
			t.Fatal("fetch should not run without scope_id and generation_id")
			return investigation.AdmissionDecisionsEnvelope{}, nil
		},
	}
	for _, args := range [][]string{
		{"--family", "deployable_unit", "--subject", "workload_id=w1", "--subject", "generation_id=g1", "--format", "json"},
		{"--family", "deployable_unit", "--subject", "scope_id=s1", "--subject", "workload_id=w1", "--format", "json"},
	} {
		out, err := runExportWithDeps(t, args, deps)
		if err != nil {
			t.Fatalf("export: %v", err)
		}
		var pkt packet.InvestigationEvidencePacket
		if err := json.Unmarshal([]byte(out), &pkt); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if pkt.Refusal != packet.PacketRefusalScopeNotFound {
			t.Errorf("refusal = %q, want scope_not_found", pkt.Refusal)
		}
	}
}

func TestInvestigationExportDeployableUnitDoesNotUseUnsupportedWorkloadAnchor(t *testing.T) {
	var gotParams url.Values
	deps := investigation.Deps{
		FetchAdmissionDecisions: func(_ investigation.Client, params url.Values) (investigation.AdmissionDecisionsEnvelope, error) {
			gotParams = params
			return investigation.AdmissionDecisionsEnvelope{Truth: &query.TruthEnvelope{Level: query.TruthLevelExact, Basis: query.TruthBasisAuthoritativeGraph}}, nil
		},
	}
	if _, err := runExportWithDeps(t, []string{"--family", "deployable_unit", "--subject", "scope_id=s1", "--subject", "generation_id=g1", "--subject", "workload_id=w1", "--format", "json"}, deps); err != nil {
		t.Fatalf("export: %v", err)
	}
	if gotParams.Get("anchor_kind") != "" || gotParams.Get("anchor_id") != "" {
		t.Fatalf("params = %v, want no unsupported workload anchor filter", gotParams)
	}
}

func TestInvestigationExportDrift(t *testing.T) {
	var gotBody map[string]any
	deps := investigation.Deps{
		FetchDriftFindings: func(_ investigation.Client, body map[string]any) (investigation.DriftFindingsEnvelope, error) {
			gotBody = body
			env := investigation.DriftFindingsEnvelope{Truth: &query.TruthEnvelope{Level: query.TruthLevelExact, Basis: query.TruthBasisRuntimeState, Freshness: query.TruthFreshness{State: query.FreshnessFresh}}}
			env.Data.DriftFindings = []packet.CloudRuntimeDriftFindingView{
				{FactID: "f1", Provider: "aws", ScopeID: "acct1", CloudResourceUID: "aws:s3:b", FindingKind: "orphaned_cloud_resource", MatchedTerraformStateAddress: "aws_s3_bucket.b"},
			}
			return env, nil
		},
	}
	out, err := runExportWithDeps(t, []string{"--family", "drift", "--subject", "scope_id=acct1", "--subject", "provider=aws", "--format", "md"}, deps)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if gotBody["scope_id"] != "acct1" || gotBody["provider"] != "aws" {
		t.Errorf("body = %v, want scope_id/provider", gotBody)
	}
	if !strings.Contains(out, "Investigation Evidence Packet") || !strings.Contains(out, "drift") {
		t.Errorf("markdown output missing expected content:\n%s", out)
	}
}

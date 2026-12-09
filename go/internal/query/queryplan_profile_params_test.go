// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/codequery"
	"github.com/eshu-hq/eshu/go/internal/query/infra/fulltext"
	"github.com/eshu-hq/eshu/go/internal/query/language"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

var queryplanCypherParameterPattern = regexp.MustCompile(`\$([A-Za-z_][A-Za-z0-9_]*)`)

func TestQueryplanProfileParamsCoverFluxDeploymentBindingQueries(t *testing.T) {
	profileParams := queryplanProfileParams()
	production := captureFluxDeploymentBindingQueryplanRuns(t)
	tests := []struct {
		entryID string
		run     int
		params  map[string]string
	}{
		{
			entryID: "QP-IMPACT-FLUX-BINDINGS-FIRST-HOP",
			run:     0,
			params: map[string]string{
				"repo_id":         "string",
				"source_limit":    "int",
				"source_repo_ids": "[]string",
			},
		},
		{
			entryID: "QP-IMPACT-FLUX-BINDINGS-TARGET-EXPANSION",
			run:     1,
			params: map[string]string{
				"artifact_ids":    "[]string",
				"repo_id":         "string",
				"source_limit":    "int",
				"source_repo_ids": "[]string",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.entryID, func(t *testing.T) {
			for _, match := range queryplanCypherParameterPattern.FindAllStringSubmatch(production.cypher[tt.run], -1) {
				if _, ok := tt.params[match[1]]; !ok {
					t.Fatalf("captured production Cypher binds $%s without a profile parameter expectation", match[1])
				}
			}
			for name, wantType := range tt.params {
				productionValue, ok := production.params[tt.run][name]
				if !ok {
					t.Fatalf("captured production params missing %s", name)
				}
				profileValue, ok := profileParams[name]
				if !ok {
					t.Fatalf("profile params missing %s", name)
				}
				if !queryplanProfileParamMatchesType(productionValue, wantType) {
					t.Fatalf("captured production %s = %#v, want %s", name, productionValue, wantType)
				}
				if !queryplanProfileParamMatchesType(profileValue, wantType) {
					t.Fatalf("profile %s = %#v, want %s", name, profileValue, wantType)
				}
			}
		})
	}
}

func TestQueryplanProfileParamsCoverServiceRuntimeTopology(t *testing.T) {
	profileParams := queryplanProfileParams()
	cypher := legacyQueryplanProductionCypher(t)["QP-SVC-RUNTIME-TOPOLOGY"]
	wantParams := map[string]string{
		"instance_limit": "int",
		"repo_id":        "string",
		"workload_id":    "string",
	}
	for _, match := range queryplanCypherParameterPattern.FindAllStringSubmatch(cypher, -1) {
		if _, ok := wantParams[match[1]]; !ok {
			t.Fatalf("service runtime topology Cypher binds $%s without a profile parameter expectation", match[1])
		}
	}
	for name, wantType := range wantParams {
		value, ok := profileParams[name]
		if !ok {
			t.Fatalf("profile params missing %s", name)
		}
		if !queryplanProfileParamMatchesType(value, wantType) {
			t.Fatalf("profile %s = %#v, want %s", name, value, wantType)
		}
	}
}

func TestQueryplanProfileParamsCoverKubernetesRuntimeProbe(t *testing.T) {
	profileParams := queryplanProfileParams()
	cypher := handlerQueryplanProductionCypher()["QP-SUPPLY-CHAIN-KUBERNETES-RUNTIME"]
	wantParams := map[string]string{
		"evidence_source": "string",
		"limit":           "int",
		"resolution_mode": "string",
		"subject_digests": "[]string",
	}
	for _, match := range queryplanCypherParameterPattern.FindAllStringSubmatch(cypher, -1) {
		if _, ok := wantParams[match[1]]; !ok {
			t.Fatalf("Kubernetes runtime probe Cypher binds $%s without a profile parameter expectation", match[1])
		}
	}
	for name, wantType := range wantParams {
		value, ok := profileParams[name]
		if !ok {
			t.Fatalf("profile params missing %s", name)
		}
		if wantType == "int" {
			if value, ok := value.(int); !ok || value < 1 {
				t.Fatalf("profile %s = %#v, want positive int", name, value)
			}
			continue
		}
		if !queryplanProfileParamMatchesType(value, wantType) {
			t.Fatalf("profile %s = %#v, want %s", name, value, wantType)
		}
	}
}

// TestQueryplanProfileParamsCoverEveryProfiledStatement closes the hole that let
// the #6541 Directory statement reach the live Neo4j PROFILE gate with an
// unbound parameter.
//
// Every statement that gate profiles -- both manifest entries and the safe
// production variants -- is run with the one shared queryplanProfileParams()
// map. Neo4j refuses a statement whose parameters are not all supplied BEFORE
// it plans it, so a builder that starts binding a new name fails the gate with
// Neo.ClientError.Statement.ParameterMissing and no plan at all, which says
// nothing about whether the query is anchored. Only the three tests above
// checked that closure, each for one hand-listed entry, and the Directory
// language query was the first profiled statement to bind $languages: nothing
// caught it until a Neo4j container did. This test needs no backend.
func TestQueryplanProfileParamsCoverEveryProfiledStatement(t *testing.T) {
	profileParams := queryplanProfileParams()
	statements := make(map[string]string)
	for id, cypher := range handlerQueryplanProductionCypher() {
		statements["handler/"+id] = cypher
	}
	for id, cypher := range legacyQueryplanProductionCypher(t) {
		statements["legacy/"+id] = cypher
	}
	for name, cypher := range handlerQueryplanSafeCypherVariants() {
		statements["production-variant/"+name] = cypher
	}
	if len(statements) == 0 {
		t.Fatal("collected no profiled statements; this test would assert nothing")
	}
	for name, cypher := range statements {
		for _, match := range queryplanCypherParameterPattern.FindAllStringSubmatch(cypher, -1) {
			if _, ok := profileParams[match[1]]; ok {
				continue
			}
			t.Errorf("profiled statement %s binds $%s, which queryplanProfileParams() does not supply; "+
				"the live PROFILE gate fails such a statement with ParameterMissing before it plans it", name, match[1])
		}
	}
}

// TestQueryplanProfileParamsBindTheDirectoryLanguageSpellings keeps the shared
// $languages value equal to what the production Directory builder binds for the
// language the profiled variants are built with, so the gate plans the
// statement against the value shape production uses rather than a
// plausible-looking stand-in. graphLanguageSpellings is unexported, so the
// expected list is read back out of the builder's own params rather than
// restated here; TestGraphLanguageSpellings in package language pins the list
// itself.
func TestQueryplanProfileParamsBindTheDirectoryLanguageSpellings(t *testing.T) {
	_, production := language.BuildCypherWithSemanticFilter(
		"go", "Directory", "", "", 10, "", "",
		querycontract.RepositoryAccessFilter{AllScopes: true}, []string{"proof-repository"},
	)
	want, ok := production["languages"].([]string)
	if !ok {
		t.Fatalf("production Directory params languages = %#v, want []string", production["languages"])
	}
	got, ok := queryplanProfileParams()["languages"].([]string)
	if !ok {
		t.Fatalf("profile params languages = %#v, want []string", queryplanProfileParams()["languages"])
	}
	if !slices.Equal(got, want) {
		t.Fatalf("profile params languages = %v, want the production binding %v", got, want)
	}
}

func queryplanProfileParamMatchesType(value any, wantType string) bool {
	switch wantType {
	case "string":
		value, ok := value.(string)
		return ok && strings.TrimSpace(value) != ""
	case "int":
		value, ok := value.(int)
		return ok && value == 51
	case "[]string":
		value, ok := value.([]string)
		return ok && len(value) == 1 && strings.TrimSpace(value[0]) != ""
	default:
		return false
	}
}

func queryplanProfileParams() map[string]any {
	return map[string]any{
		"account_id":                   "proof-account",
		"repo_ids":                     []string{"proof-repository"},
		"after_id":                     "proof-id",
		"after_dependency_id":          "proof-dependency",
		"after_edge":                   "proof-edge",
		"after_name":                   "proof-name",
		"after_order_index":            -1,
		"after_pattern":                "",
		"after_ref":                    "",
		"after_resource_type":          "proof-type",
		"after_version_id":             "proof-version",
		"allowed_repository_ids":       []string{"proof-repository"},
		"allowed_scope_ids":            []string{"proof-scope"},
		"artifact_ids":                 []string{"proof-artifact"},
		"cycle_language":               "python",
		"infra_search_lucene":          fulltext.Lucene("proof"),
		"edge_scan_limit":              codequery.CallGraphMetricsEdgeScanLimit + 1,
		"rank_limit":                   graphSummaryMaxHotLimit + 1,
		"ecosystem":                    "proof-ecosystem",
		"entity_id":                    "proof-entity",
		"environment":                  "",
		"evidence_source":              supplyChainKubernetesRuntimeEvidenceSource,
		"from":                         "proof-repository",
		"from_id":                      "proof-repository",
		"group_limit":                  50001,
		"instance_limit":               contextStoryItemLimit + 1,
		"instance_ids":                 []string{"proof-instance"},
		"ids":                          []string{"proof-id"},
		"language":                     "go",
		"languages":                    []string{"go", "Go"},
		"limit":                        10,
		"name":                         "proof",
		"normalized_selector":          "proof",
		"offset":                       0,
		"package":                      "proof-package",
		"package_id":                   "proof-package",
		"platform_edge_limit":          workloadPlatformEdgeLimit + 1,
		"provider":                     "proof-provider",
		"q":                            "proof",
		"query":                        "proof",
		"region":                       "proof-region",
		"repo_id":                      "proof-repository",
		"resource_id":                  "proof-resource",
		"resource_uid":                 "proof-resource",
		"resource_arn":                 "arn:proof",
		"resource_type":                "proof-type",
		"resource_type_query":          "proof-type",
		"resolution_mode":              supplyChainKubernetesRuntimeResolutionMode,
		"scope_grants":                 []string{"proof-repository", "proof-scope"},
		"selector":                     "proof",
		"semantic_filter":              "proof",
		"service_id":                   "proof-service",
		"scan_limit":                   querycontract.ImportDependencyInternalScanLimit + 1,
		"source_file":                  "src/proof.py",
		"source_limit":                 51,
		"source_module":                "proof.source",
		"source_paths":                 []string{"/proof/src/proof.py"},
		"source_repo_ids":              []string{"proof-repository"},
		"source_tool":                  "proof-tool",
		"subject_digests":              []string{"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
		"target_file":                  "src/target.py",
		"target_id":                    "proof-target",
		"target_module":                "proof.target",
		"target_module_prefix":         "@scope/",
		"target_paths":                 []string{"/proof/src/target.py"},
		"type":                         "Function",
		"uids":                         []string{"proof-cloud-resource"},
		"version_id":                   "proof-version",
		"workload_id":                  "proof-workload",
		"graph_writer_evidence_source": "projector/tfstate",
	}
}

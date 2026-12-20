// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status

import (
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// statusReportNonNullGuarantees records every StatusReport field whose Go type
// could encode null (a slice, map, or pointer without omitempty) but which the
// builders behind RenderJSON(BuildReport(...)) never leave nil, so the schema
// documents it as non-nullable. Each entry names the guarantee. A field that
// loses its guarantee must become nullable in runtime-admin-v1.yaml instead.
var statusReportNonNullGuarantees = map[string]string{
	"flow":                                 "buildFlowSummaries always returns the collector, projector, and reducer lanes",
	"health.reasons":                       "evaluateHealth sets at least one reason on every branch",
	"scopes":                               "cloneCounts returns an empty map for no counts",
	"generations":                          "cloneCounts returns an empty map for no counts",
	"stages":                               "summarizeStages returns a non-nil slice and slices.Clone keeps it non-nil",
	"domains":                              "domainBacklogsJSON allocates with make",
	"queue_blockages":                      "queueBlockagesJSON allocates with make",
	"coordinator.collector_instances":      "coordinatorJSON allocates with make",
	"coordinator.run_status_counts":        "shared.NamedCountsJSON allocates with make",
	"coordinator.work_item_status_counts":  "shared.NamedCountsJSON allocates with make",
	"coordinator.completeness_counts":      "shared.NamedCountsJSON allocates with make",
	"collector_runtimes.evidence_sources":  "collector uniqueNonEmptyStrings allocates with make",
	"aws_freshness.status_counts":          "cloud.AWSFreshnessJSONFrom allocates with make",
	"semantic_extraction.supported_states": "semantic.ExtractionSupportedStates clones a non-empty vocabulary",
	"semantic_extraction.supported_provider_profile_states": "semantic.ProviderProfileSupportedStates clones a non-empty vocabulary",
	"answer_narration.supported_states":                     "AnswerNarrationSupportedStates clones a non-empty vocabulary",
	"answer_narration.supported_reasons":                    "AnswerNarrationSupportedReasons clones a non-empty vocabulary",
	"answer_narration.validator_reason_codes":               "AnswerNarrationValidatorReasonCodes clones a non-empty vocabulary",
	"repository_selection.states":                           "repositorySelectionJSONFrom uses cloneCounts",
	"repository_selection.classifications":                  "repositorySelectionJSONFrom uses cloneCounts",
	"terraform_state.last_serials":                          "tfstate.ReportJSONFrom allocates with make",
	"terraform_state.recent_warnings":                       "tfstate.ReportJSONFrom allocates with make",
	"terraform_state.warnings_by_kind":                      "tfstate.ReportJSONFrom allocates a map literal",
	"terraform_state.warning_summary":                       "tfstate.ReportJSONFrom allocates with make",
}

// runtimeAdminRoutes is every route the shared runtime admin mux can mount,
// with the methods its handler serves.
var runtimeAdminRoutes = map[string][]string{
	"/healthz":                            {"get", "head"},
	"/readyz":                             {"get", "head"},
	"/metrics":                            {"get", "head"},
	"/admin/status":                       {"get", "head"},
	"/admin/replay":                       {"post"},
	"/admin/refinalize":                   {"post"},
	"/admin/replay-collector-generations": {"post"},
	"/admin/retire-legacy-workloads":      {"post"},
}

// runtimeAdminRouteSources are the files that register runtime admin routes.
var runtimeAdminRouteSources = []string{
	"../runtime/admin.go",
	"../runtime/recovery_handler.go",
	"../runtime/legacy_workload_retirement_handler.go",
}

var muxRoutePattern = regexp.MustCompile(`mux\.Handle(?:Func)?\(\s*"([^"]+)"`)

func reportContractErrors(t *testing.T, errs []string) {
	t.Helper()
	sort.Strings(errs)
	for _, err := range errs {
		t.Error(err)
	}
}

// TestRuntimeAdminOpenAPIStatusReportMatchesGoWireType pins StatusReport to the
// Go type RenderJSON marshals: same keys, required exactly when the Go field is
// not omitempty, matching scalar types, and nullability that agrees with Go.
func TestRuntimeAdminOpenAPIStatusReportMatchesGoWireType(t *testing.T) {
	t.Parallel()

	doc := loadRuntimeAdminOpenAPI(t)
	checker := newGoWireChecker(doc, statusReportNonNullGuarantees)
	checker.compare(reflect.TypeOf(statusReportJSON{}), doc.component(t, "StatusReport"), "")
	for path := range statusReportNonNullGuarantees {
		if !checker.used[path] {
			checker.errs = append(checker.errs, path+": stale non-null guarantee; the field is omitempty, nullable, or gone")
		}
	}
	reportContractErrors(t, checker.errs)
}

// TestRuntimeAdminOpenAPIRenderJSONConformsToStatusReport validates rendered
// reports against StatusReport: the empty report (only always-present keys)
// and the max fixture (every optional section populated).
func TestRuntimeAdminOpenAPIRenderJSONConformsToStatusReport(t *testing.T) {
	t.Parallel()

	doc := loadRuntimeAdminOpenAPI(t)
	statusReport := doc.component(t, "StatusReport")
	fixtures := map[string]RawSnapshot{
		"empty": {},
		"max":   maxRawSnapshot(),
	}
	for name, raw := range fixtures {
		rendered, err := RenderJSON(BuildReport(raw, DefaultOptions()))
		if err != nil {
			t.Fatalf("%s: RenderJSON() error = %v", name, err)
		}
		var decoded any
		if err := json.Unmarshal(rendered, &decoded); err != nil {
			t.Fatalf("%s: RenderJSON() output is not JSON: %v", name, err)
		}
		var errs []string
		doc.validateInstance(statusReport, decoded, "", &errs)
		for index := range errs {
			errs[index] = name + " report: " + errs[index]
		}
		reportContractErrors(t, errs)
	}
}

// TestRuntimeAdminOpenAPIDocumentsEveryGoldenKeyPath resolves every key path
// locked by the RenderJSON key-path golden through the StatusReport schema.
func TestRuntimeAdminOpenAPIDocumentsEveryGoldenKeyPath(t *testing.T) {
	t.Parallel()

	doc := loadRuntimeAdminOpenAPI(t)
	raw, err := os.ReadFile(renderJSONKeyPathsGoldenPath)
	if err != nil {
		t.Fatalf("read %s: %v", renderJSONKeyPathsGoldenPath, err)
	}
	statusReport := doc.component(t, "StatusReport")
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if err := doc.lookupDottedPath(statusReport, line); err != nil {
			t.Errorf("golden key path %s: %v", line, err)
		}
	}
}

// TestRuntimeAdminOpenAPIHasNoBareOrOpenObjects rejects object schemas that
// say nothing about their members, and property-bearing objects that leave
// additionalProperties unstated.
func TestRuntimeAdminOpenAPIHasNoBareOrOpenObjects(t *testing.T) {
	t.Parallel()

	doc := loadRuntimeAdminOpenAPI(t)
	var errs []string
	walkSchemaNodes(doc.root, "#", func(pointer string, node map[string]any) {
		if !hasType(node, "object") {
			return
		}
		_, hasProps := node["properties"]
		_, hasExtra := node["additionalProperties"]
		described := hasProps || hasExtra
		for _, keyword := range []string{"$ref", "allOf", "oneOf", "anyOf", "patternProperties"} {
			if _, ok := node[keyword]; ok {
				described = true
			}
		}
		if !described {
			errs = append(errs, pointer+": bare object schema (no properties, additionalProperties, or combinator)")
		}
		if hasProps && !hasExtra {
			errs = append(errs, pointer+": object with properties must state additionalProperties")
		}
	})
	reportContractErrors(t, errs)
}

// TestRuntimeAdminOpenAPIDescribesEveryProperty requires a description on
// every property of every schema, inline or component.
func TestRuntimeAdminOpenAPIDescribesEveryProperty(t *testing.T) {
	t.Parallel()

	doc := loadRuntimeAdminOpenAPI(t)
	var errs []string
	walkSchemaNodes(doc.root, "#", func(pointer string, node map[string]any) {
		props, ok := node["properties"].(map[string]any)
		if !ok {
			return
		}
		for name, prop := range props {
			propNode, _ := prop.(map[string]any)
			description, _ := propNode["description"].(string)
			if strings.TrimSpace(description) == "" {
				errs = append(errs, pointer+"/properties/"+name+": property has no description")
			}
		}
	})
	reportContractErrors(t, errs)
}

// TestRuntimeAdminOpenAPIDocumentsEveryMountedRoute ties the paths object to
// the routes the runtime admin mux registers, in both directions, and checks
// the probe failure answer on both probes.
func TestRuntimeAdminOpenAPIDocumentsEveryMountedRoute(t *testing.T) {
	t.Parallel()

	mounted := map[string]bool{}
	for _, source := range runtimeAdminRouteSources {
		raw, err := os.ReadFile(source)
		if err != nil {
			t.Fatalf("read %s: %v", source, err)
		}
		for _, match := range muxRoutePattern.FindAllStringSubmatch(string(raw), -1) {
			mounted[match[1]] = true
		}
	}
	for route := range runtimeAdminRoutes {
		if !mounted[route] {
			t.Errorf("%s: expected route is not registered in %v", route, runtimeAdminRouteSources)
		}
	}
	for route := range mounted {
		if _, ok := runtimeAdminRoutes[route]; !ok {
			t.Errorf("%s: registered route is missing from runtimeAdminRoutes", route)
		}
	}

	doc := loadRuntimeAdminOpenAPI(t)
	paths, _ := doc.root["paths"].(map[string]any)
	for route, methods := range runtimeAdminRoutes {
		item, ok := paths[route].(map[string]any)
		if !ok {
			t.Errorf("%s: mounted route is not documented under paths", route)
			continue
		}
		for _, method := range methods {
			if _, ok := item[method].(map[string]any); !ok {
				t.Errorf("%s: method %s is not documented", route, method)
			}
		}
	}
	for route := range paths {
		if _, ok := runtimeAdminRoutes[route]; !ok {
			t.Errorf("%s: documented path is not mounted by the runtime admin mux", route)
		}
	}
	for _, probe := range []string{"/healthz", "/readyz"} {
		item, _ := paths[probe].(map[string]any)
		for _, method := range []string{"get", "head"} {
			operation, _ := item[method].(map[string]any)
			responses, _ := operation["responses"].(map[string]any)
			if _, ok := responses["503"]; !ok {
				t.Errorf("%s %s: the shared probe handler answers 503 on a failed check, but 503 is not documented", method, probe)
			}
		}
	}
}

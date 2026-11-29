// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// usedByHandlerCapability unions the stores every handler probe of one
// capability reads, from the SQL recorder and the graph recorder together.
func usedByHandlerCapability(t *testing.T, capability string) audit.Used {
	t.Helper()
	used := audit.Used{Stores: map[string]string{}}
	runs := registeredRunsOf(capability)
	for _, r := range runs {
		for store, evidence := range r.used.Stores {
			used.Stores[store] = evidence
		}
	}
	if len(runs) == 0 {
		t.Fatalf("no handler probe drives %s", capability)
	}
	return used
}

// TestAuditCatchesTheHandlerBatchDeclarations is the seeded RED/GREEN pair for
// the handler probe batch (#11212). Before it, the matrix declared these
// capabilities without a store their handler reads: the repository-selected
// code search reads the graph, the relationship, chain and path lookups resolve
// their entity through the content store, the package registry correlation and
// chain reads come from reducer facts, and the catalog, divergence, infra
// aggregate and relationship evidence reads use the stores named below. The
// audit fails on the old declaration (the matrix minus the added stores) for
// each added store, and passes on the corrected one.
func TestAuditCatchesTheHandlerBatchDeclarations(t *testing.T) {
	declared := declaredStores(t)
	cases := map[string][]string{
		"package_registry.correlations.list":       {audit.StoreFactRecordsReducer, audit.ReadTablePrefix + "collector_instances"},
		"package_registry.dependency_chains.list":  {audit.StoreFactRecordsReducer},
		"code_search.exact_symbol":                 {audit.StoreGraph},
		"code_search.fuzzy_symbol":                 {audit.StoreGraph},
		"code_search.variable_lookup":              {audit.StoreGraph},
		"call_graph.direct_callers":                {audit.StoreContentSearch},
		"call_graph.direct_callees":                {audit.StoreContentSearch},
		"call_graph.relationship_story":            {audit.StoreContentSearch},
		"call_graph.call_chain_path":               {audit.StoreContentSearch},
		"call_graph.compare_code_paths":            {audit.StoreContentSearch},
		"code_to_cloud.trace_exposure_path":        {audit.StoreContentSearch},
		"code_divergence.findings":                 {audit.StoreGraph, audit.ReadTablePrefix + "code_function_fingerprint"},
		"platform_impact.catalog":                  {audit.StoreGraph, audit.StoreFactRecordsReducer},
		"platform_impact.infra_resource_aggregate": {audit.ReadTablePrefix + "infra_resource_entity_backfill_markers", audit.ReadTablePrefix + "infra_resource_entity_dirty_repos", audit.ReadTablePrefix + "infra_resource_entities"},
		"relationship_evidence.drilldown":          {audit.ReadTablePrefix + "resolved_relationships", audit.ReadTablePrefix + "relationship_generations"},
		// The cases below are reached only past the first lookup: a found
		// entity or workload hydrates content metadata, a changed_paths request
		// lists repository entities, and the codeowners precedence resolver reads
		// the service catalog correlation facts before the graph (see
		// probes_handler_hit_test.go).
		"call_graph.transitive_callers":         {audit.StoreContentSearch},
		"call_graph.transitive_callees":         {audit.StoreContentSearch},
		"code_quality.complexity":               {audit.StoreContentSearch},
		"platform_impact.change_surface":        {audit.StoreContentSearch},
		"platform_impact.pre_change":            {audit.StoreContentSearch},
		"platform_impact.developer_change_plan": {audit.StoreContentSearch},
		"platform_impact.environment_compare":   {audit.StoreContentSearch},
		"codeowners.ownership.list":             {audit.StoreFactRecordsReducer},
		// The cases below are reached only once the probe wires every port
		// serve_router.go sets (probes_handler_wiring_test.go): the collector
		// readiness check behind an empty package registry page, the infra read
		// model readiness and table reads behind an unscoped IaC inventory page,
		// and the vector-ready watermark behind a hybrid semantic search.
		// A scoped grant (probes_handler_scoped_test.go) also makes the
		// packages, versions and dependencies routes anchor the package on its
		// consumption correlation facts before they answer.
		"package_registry.packages.list":     {audit.StoreFactRecordsReducer, audit.ReadTablePrefix + "collector_instances"},
		"package_registry.versions.list":     {audit.StoreFactRecordsReducer, audit.ReadTablePrefix + "collector_instances"},
		"package_registry.dependencies.list": {audit.StoreFactRecordsReducer, audit.ReadTablePrefix + "collector_instances"},
		"iac_inventory.resources.list": {
			audit.ReadTablePrefix + "infra_resource_entities",
			audit.ReadTablePrefix + "infra_resource_entity_backfill_markers",
			audit.ReadTablePrefix + "infra_resource_entity_dirty_repos",
		},
		"semantic_search.curated_retrieval": {audit.ReadTablePrefix + "search_vector_build_materialization"},
	}
	for capability, added := range cases {
		used := usedByHandlerCapability(t, capability)
		var old []string
		for _, store := range declared[capability] {
			if !slices.Contains(added, store) {
				old = append(old, store)
			}
		}
		red := map[string]bool{}
		for _, violation := range audit.Undeclared(old, used) {
			red[violation.Store] = true
		}
		for _, store := range added {
			if !red[store] {
				t.Errorf("RED: %s under the declaration without %s did not fail on it; got %v", capability, store, red)
			}
		}
		if got := audit.Undeclared(declared[capability], used); len(got) != 0 {
			t.Errorf("GREEN: %s still fails under the matrix declaration %v: %v", capability, declared[capability], got)
		}
	}
}

// TestEveryHandlerProbedCapabilityReadsAStore keeps a handler probe from passing
// by reading nothing the classifier counts: a handler that stops at a 400 reads
// no store, and one that reads only structural lifecycle tables classifies to
// none. Either would leave a capability with a probe and no proof.
func TestEveryHandlerProbedCapabilityReadsAStore(t *testing.T) {
	for _, problem := range storelessRunProblems(registeredProbeRuns(), noStoreCapabilities(), declaredStores(t)) {
		t.Error(problem)
	}
}

// storelessCapabilityProblems reports each capability whose every handler
// probe classifies to no store. noStore names the capabilities a no-store
// probe drives and declared holds each capability's matrix declaration;
// readsAStoreProblem exempts a no-store-probed capability that declares
// exactly [status_fixed] or [delegated], whose rule is the inverse (read
// nothing at all) and is enforced by handlerProbeProblems.
func storelessCapabilityProblems(probes []handlerProbe, noStore map[string]bool, declared map[string][]string) []string {
	return storelessRunProblems(runProbes(probes), noStore, declared)
}

// storelessRunProblems is storelessCapabilityProblems over probe runs already
// driven, so the guard reads registeredProbeRuns instead of driving the set.
func storelessRunProblems(runs []probeRun, noStore map[string]bool, declared map[string][]string) []string {
	byCapability := map[string][]probeRun{}
	for _, r := range runs {
		byCapability[r.probe.capability] = append(byCapability[r.probe.capability], r)
	}
	var problems []string
	for _, capability := range sortedKeys(byCapability) {
		capabilityRuns := byCapability[capability]
		used := func() audit.Used {
			union := audit.Used{Stores: map[string]string{}}
			for _, r := range capabilityRuns {
				for store, statement := range r.used.Stores {
					union.Stores[store] = statement
				}
			}
			return union
		}
		if problem := readsAStoreProblem(capability, declared[capability], noStore[capability], used); problem != "" {
			problems = append(problems, problem)
		}
	}
	return problems
}

// readsAStoreProblem is the reads-a-store rule for one capability. A capability
// that declares exactly [status_fixed] or [delegated] and is driven by a
// no-store probe is exempt: the no-store rule holds it to zero reads in every
// variant instead, which is its proof. Any other capability whose probes
// classify to no store fails.
func readsAStoreProblem(capability string, stores []string, noStoreProbed bool, used func() audit.Used) string {
	if noStoreProbed && noStoreToken(stores) != "" {
		return ""
	}
	if len(used().Stores) == 0 {
		return fmt.Sprintf("%s: every handler probe classifies to no store, so the audit proves nothing for it", capability)
	}
	return ""
}

// TestReadsAStoreExemptsOnlyNoStoreProbedCapabilities is the seeded pair for
// that exemption. RED: a store-declaring capability that reads nothing fails,
// and so does a [delegated] or [status_fixed] capability that no no-store probe
// drives. GREEN: a no-store-probed [delegated] or [status_fixed] capability
// passes with no reads, and a store-reading capability passes.
func TestReadsAStoreExemptsOnlyNoStoreProbedCapabilities(t *testing.T) {
	none := func() audit.Used { return audit.Used{Stores: map[string]string{}} }
	graph := func() audit.Used { return audit.Used{Stores: map[string]string{audit.StoreGraph: "MATCH"}} }
	if readsAStoreProblem("c", []string{audit.StoreGraph}, false, none) == "" {
		t.Error("RED: a graph capability whose probes read nothing passes")
	}
	for _, token := range []string{delegatedToken, statusFixed} {
		if readsAStoreProblem("c", []string{token}, false, none) == "" {
			t.Errorf("RED: a [%s] capability no no-store probe drives passes with no reads", token)
		}
		if got := readsAStoreProblem("c", []string{token}, true, none); got != "" {
			t.Errorf("GREEN: a no-store-probed [%s] capability fails: %s", token, got)
		}
	}
	if readsAStoreProblem("c", []string{audit.StoreGraph, statusFixed}, true, none) == "" {
		t.Error("RED: a mixed [graph, status_fixed] capability that reads nothing passes")
	}
	if got := readsAStoreProblem("c", []string{audit.StoreGraph}, false, graph); got != "" {
		t.Errorf("GREEN: a graph capability that reads the graph fails: %s", got)
	}
}

// TestHandlerProbeSeesAWrongDeclaration is the seeded violation for the
// handler harness itself: a probe whose capability is declared against a store
// the handler never reads must fail. The package registry list route reads the
// graph, the collector readiness table and, under a scoped grant, the reducer
// consumption correlation facts; declared as a content-only capability it must
// report all three.
func TestHandlerProbeSeesAWrongDeclaration(t *testing.T) {
	used := usedByHandlerCapability(t, "package_registry.packages.list")
	got := map[string]bool{}
	for _, violation := range audit.Undeclared([]string{audit.StoreContentSearch}, used) {
		got[violation.Store] = true
	}
	want := []string{audit.StoreGraph, audit.StoreFactRecordsReducer, audit.ReadTablePrefix + "collector_instances"}
	if len(got) != len(want) || !got[want[0]] || !got[want[1]] || !got[want[2]] {
		t.Fatalf("RED: a content-only declaration of the package list did not fail on exactly %v; got %v", want, got)
	}
	if got := audit.Undeclared(declaredStores(t)["package_registry.packages.list"], used); len(got) != 0 {
		t.Fatalf("GREEN: the matrix declaration of package_registry.packages.list fails: %v", got)
	}
}

// TestHandlerSecretsProbeReachesTheSideTable keeps the ready-branch secrets
// probe honest: the readiness recheck runs inside a snapshot, so a probe whose
// snapshot answers no row would fall back to the legacy content_files scan and
// never issue the content_file_secret_lines read. The classifier attributes
// every content_* table to content_search, so the audit cannot tell the side
// table from content_files by store token; this test pins the statement
// instead.
func TestHandlerSecretsProbeReachesTheSideTable(t *testing.T) {
	for _, r := range registeredRunsOf("security.hardcoded_secrets") {
		if r.probe.variant != "side table ready" {
			continue
		}
		for _, statement := range r.statements {
			if strings.Contains(statement.SQL, "FROM content_file_secret_lines s") {
				return
			}
		}
		t.Fatal("the ready-side-table secrets probe never read content_file_secret_lines")
	}
	t.Fatal("no ready-side-table secrets probe")
}

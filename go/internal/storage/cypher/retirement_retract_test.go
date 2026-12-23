// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"strings"
	"testing"
)

// TestBuildRetirementFileRetractStatement pins the G5f shape: a
// repo-anchored, evidence-scoped File DETACH DELETE that also fires when
// the Repository node is already gone (it never traverses from it). The
// statement must stay replay-safe: the runner replays a cursor step whose
// commit never persisted.
func TestBuildRetirementFileRetractStatement(t *testing.T) {
	t.Parallel()

	stmt, err := BuildRetirementFileRetractStatement("repo-retired")
	if err != nil {
		t.Fatalf("BuildRetirementFileRetractStatement: %v", err)
	}
	if stmt.Operation != OperationCanonicalRetract {
		t.Fatalf("Operation = %q, want %q", stmt.Operation, OperationCanonicalRetract)
	}
	for _, want := range []string{
		"MATCH (f:File)",
		"f.repo_id = $repo_id",
		"f.evidence_source = $evidence_source",
		"DETACH DELETE f",
	} {
		if !strings.Contains(stmt.Cypher, want) {
			t.Errorf("G5f Cypher missing %q:\n%s", want, stmt.Cypher)
		}
	}
	if stmt.Parameters["evidence_source"] != "projector/canonical" {
		t.Errorf("evidence_source = %v, want projector/canonical", stmt.Parameters["evidence_source"])
	}
	if strings.Contains(stmt.Cypher, "Repository") {
		t.Errorf("G5f Cypher must not anchor on the Repository node:\n%s", stmt.Cypher)
	}
	if stmt.Parameters["repo_id"] != "repo-retired" {
		t.Errorf("repo_id = %v, want repo-retired", stmt.Parameters["repo_id"])
	}
	if !isIdempotentRetractStatement(stmt) {
		t.Errorf("G5f must stay replay-safe (param-bound MATCH + DELETE only):\n%s", stmt.Cypher)
	}

	if _, err := BuildRetirementFileRetractStatement(""); err == nil {
		t.Error("empty repo_id must fail closed, not build a predicate that matches nothing by luck")
	}
}

// TestBuildRetirementParameterRetractStatement pins the G5p shape: a
// root-prefix Parameter DETACH DELETE that spares nested checkouts. The
// NOT term makes it non-replay-safe by construction (the same documented
// shape as the existing generation-scoped retracts), so the runner owns
// the retry through its cursor, never the group replay.
func TestBuildRetirementParameterRetractStatement(t *testing.T) {
	t.Parallel()

	stmt, err := BuildRetirementParameterRetractStatement("/repo/retired", []string{"/repo/retired/nested/"})
	if err != nil {
		t.Fatalf("BuildRetirementParameterRetractStatement: %v", err)
	}
	if stmt.Operation != OperationCanonicalRetract {
		t.Fatalf("Operation = %q, want %q", stmt.Operation, OperationCanonicalRetract)
	}
	for _, want := range []string{
		"MATCH (p:Parameter)",
		"p.path STARTS WITH $root_prefix",
		"p.evidence_source = 'projector/canonical'",
		"NOT any(",
		"DETACH DELETE p",
	} {
		if !strings.Contains(stmt.Cypher, want) {
			t.Errorf("G5p Cypher missing %q:\n%s", want, stmt.Cypher)
		}
	}
	if stmt.Parameters["root_prefix"] != "/repo/retired/" {
		t.Errorf("root_prefix = %v, want /repo/retired/ (trailing slash)", stmt.Parameters["root_prefix"])
	}
	nested, ok := stmt.Parameters["nested_root_prefixes"].([]string)
	if !ok || len(nested) != 1 || nested[0] != "/repo/retired/nested/" {
		t.Errorf("nested_root_prefixes = %v, want the nested root", stmt.Parameters["nested_root_prefixes"])
	}
	if isIdempotentRetractStatement(stmt) {
		t.Errorf("G5p must NOT classify replay-safe (NOT term): the runner cursor owns its retry:\n%s", stmt.Cypher)
	}

	if _, err := BuildRetirementParameterRetractStatement("", nil); err == nil {
		t.Error("empty root must fail closed: a bare prefix would match every Parameter")
	}
	if _, err := BuildRetirementParameterRetractStatement("  ", nil); err == nil {
		t.Error("blank root must fail closed")
	}
}

// TestRetirementNestedPrefixesNormalized pins the P1 slash rule: an
// un-slashed nested root ("/r/shared") must normalize to "/r/shared/",
// or STARTS WITH would also match the sibling "/r/shared-backup/x.go"
// and spare a retired Parameter invisibly to the census (which shares
// the list). Both the G5p builder and the census arm must agree.
func TestRetirementNestedPrefixesNormalized(t *testing.T) {
	t.Parallel()

	stmt, err := BuildRetirementParameterRetractStatement("/r/retired", []string{"/r/shared", "  ", "/", "/r/kept/"})
	if err != nil {
		t.Fatalf("BuildRetirementParameterRetractStatement: %v", err)
	}
	nested, ok := stmt.Parameters["nested_root_prefixes"].([]string)
	if !ok || len(nested) != 2 || nested[0] != "/r/shared/" || nested[1] != "/r/kept/" {
		t.Fatalf("nested_root_prefixes = %v, want [/r/shared/ /r/kept/] (blank and slash entries dropped)", stmt.Parameters["nested_root_prefixes"])
	}

	checks, err := BuildRetirementResidueCensus("repo-retired", "/r/retired", []string{"/r/shared"}, []string{"scope-a"}, true)
	if err != nil {
		t.Fatalf("BuildRetirementResidueCensus: %v", err)
	}
	for _, c := range checks {
		if c.Name != "parameter_residue" {
			continue
		}
		got, ok := c.Parameters["nested_root_prefixes"].([]string)
		if !ok || len(got) != 1 || got[0] != "/r/shared/" {
			t.Fatalf("census nested_root_prefixes = %v, want [/r/shared/]", c.Parameters["nested_root_prefixes"])
		}
		return
	}
	t.Fatal("parameter_residue arm missing with includeParameters=true")
}

// TestRetirementNestedRootsQueryNormalizes pins the P3-1 closure: the
// nested-root read slash-terminates its prefix itself, so an un-slashed
// root cannot smuggle "/r/shared-backup" into the spare list.
func TestRetirementNestedRootsQueryNormalizes(t *testing.T) {
	t.Parallel()

	for _, root := range []string{"/r/shared", "/r/shared/", "  /r/shared  "} {
		_, params, err := RetirementNestedRootsQuery("repo-x", root)
		if err != nil {
			t.Fatalf("RetirementNestedRootsQuery(%q): %v", root, err)
		}
		if params["root_prefix"] != "/r/shared/" {
			t.Errorf("RetirementNestedRootsQuery(%q) root_prefix = %v, want /r/shared/", root, params["root_prefix"])
		}
	}
	for _, root := range []string{"", "  ", "/"} {
		if _, _, err := RetirementNestedRootsQuery("repo-x", root); err == nil {
			t.Errorf("RetirementNestedRootsQuery(%q) must fail closed: a match-all prefix would report every repository as nested", root)
		}
	}
}

// TestRetirementFilesystemRootFailsClosed pins the P2-1 closure: a "/"
// root normalizes to "/" in every prefix builder and would match every
// path, so all three refuse it at the source.
func TestRetirementFilesystemRootFailsClosed(t *testing.T) {
	t.Parallel()

	if _, err := BuildRetirementParameterRetractStatement("/", nil); err == nil {
		t.Error("parameter retract on / must fail closed")
	}
	if _, _, err := RetirementNestedRootsQuery("repo-x", "/"); err == nil {
		t.Error("nested roots query on / must fail closed")
	}
	if _, err := BuildRetirementResidueCensus("repo-x", "/", nil, []string{"scope-a"}, true); err == nil {
		t.Error("residue census on / must fail closed")
	}
}

// TestRetirementCensusArmsOwnTheirParams pins the P2-5 closure: mutating
// one arm's parameter map must not retarget the others.
func TestRetirementCensusArmsOwnTheirParams(t *testing.T) {
	t.Parallel()

	checks, err := BuildRetirementResidueCensus("repo-x", "/r/retired", nil, []string{"scope-a"}, false)
	if err != nil {
		t.Fatalf("BuildRetirementResidueCensus: %v", err)
	}
	if len(checks) == 0 {
		t.Fatal("want at least one census arm")
	}
	checks[0].Parameters["repo_id"] = "repo-y"
	for _, c := range checks[1:] {
		if got, ok := c.Parameters["repo_id"]; ok && got != "repo-x" {
			t.Fatalf("arm %s shares its parameter map: repo_id = %v", c.Name, got)
		}
	}
	// The scope-owned arms carry no repo_id; each owns its scope_ids slice
	// too, so retargeting one arm's scopes cannot retarget another's.
	var scoped []RetirementResidueCheck
	for _, c := range checks {
		if _, ok := c.Parameters["scope_ids"]; ok {
			scoped = append(scoped, c)
		}
	}
	if len(scoped) < 2 {
		t.Fatalf("want at least two scope-owned census arms, got %d", len(scoped))
	}
	scoped[0].Parameters["scope_ids"].([]string)[0] = "scope-y"
	for _, c := range scoped[1:] {
		if got := c.Parameters["scope_ids"].([]string)[0]; got != "scope-a" {
			t.Fatalf("arm %s shares its scope_ids slice: scope_ids[0] = %v", c.Name, got)
		}
	}
}

// TestBuildRetirementRepositoryDemoteStatement pins the G6 shape: the
// Repository node is demoted, never deleted. Clearing path keeps the node
// out of the path-conflict cleanup; clearing scope and generation ids
// detaches it from liveness reads; incoming edges owned by other
// repositories stay until their owners retract them (contract A).
func TestBuildRetirementRepositoryDemoteStatement(t *testing.T) {
	t.Parallel()

	stmt, err := BuildRetirementRepositoryDemoteStatement("repo-retired", "rr_1")
	if err != nil {
		t.Fatalf("BuildRetirementRepositoryDemoteStatement: %v", err)
	}
	if stmt.Operation != OperationCanonicalRetract {
		t.Fatalf("Operation = %q, want %q", stmt.Operation, OperationCanonicalRetract)
	}
	for _, want := range []string{
		"MATCH (r:Repository {id: $repo_id})",
		"r.evidence_source = 'projector/canonical'",
		"r.evidence_source = 'retirement/repository'",
		"r.path = null",
		"r.local_path = null",
		"r.scope_id = null",
		"r.generation_id = $sentinel_generation_id",
	} {
		if !strings.Contains(stmt.Cypher, want) {
			t.Errorf("G6 Cypher missing %q:\n%s", want, stmt.Cypher)
		}
	}
	for _, forbidden := range []string{"DELETE", "REMOVE", "DETACH"} {
		if strings.Contains(stmt.Cypher, forbidden) {
			t.Errorf("G6 Cypher must not delete or remove anything (found %q):\n%s", forbidden, stmt.Cypher)
		}
	}
	if stmt.Parameters["sentinel_generation_id"] != "retired:rr_1" {
		t.Errorf("sentinel_generation_id = %v, want retired:rr_1", stmt.Parameters["sentinel_generation_id"])
	}

	if _, err := BuildRetirementRepositoryDemoteStatement("", "rr_1"); err == nil {
		t.Error("empty repo_id must fail closed")
	}
	if _, err := BuildRetirementRepositoryDemoteStatement("repo-retired", ""); err == nil {
		t.Error("empty retirement id must fail closed")
	}
}

// TestBuildRetirementResidueCensusPinsAnchoredArms pins the 2z runtime
// census: every arm seeks an index (P10'), and the Parameter arm is
// omitted exactly when the root is shared (the live repository's
// Parameters survive the skip).
func TestBuildRetirementResidueCensusPinsAnchoredArms(t *testing.T) {
	t.Parallel()

	checks, err := BuildRetirementResidueCensus("repo-retired", "/repo/retired", nil, []string{"scope-a"}, true)
	if err != nil {
		t.Fatalf("BuildRetirementResidueCensus: %v", err)
	}
	names := make([]string, 0, len(checks))
	for _, check := range checks {
		names = append(names, check.Name)
		if strings.Contains(check.Cypher, "NodeByLabelScan") {
			t.Errorf("arm %s carries a plan operator, not Cypher", check.Name)
		}
	}
	for _, want := range []string{"file_residue", "directory_residue", "function_residue", "parameter_residue", "repository_outgoing_edges", "workload_residue", "workload_instance_residue", "endpoint_residue", "ci_run_residue", "ci_deployment_residue", "security_alert_residue", "documentation_document_residue", "work_item_residue"} {
		found := false
		for _, name := range names {
			if name == want {
				found = true
			}
		}
		if !found {
			t.Errorf("census arms %v miss %q", names, want)
		}
	}

	// Every G5w cascade label has an anchored census arm on the same
	// property, so a cascade label cannot be added without its residue
	// check (and the reverse).
	for _, want := range []struct{ name, cypher string }{
		{"ci_run_residue", "MATCH (r:CIRun)\nWHERE r.repository_id = $repo_id\nRETURN count(r) AS count"},
		{"ci_deployment_residue", "MATCH (d:CIDeployment)\nWHERE d.repository_id = $repo_id\nRETURN count(d) AS count"},
		{"security_alert_residue", "MATCH (a:SecurityAlert)\nWHERE a.repository_id = $repo_id\nRETURN count(a) AS count"},
		{"workload_residue", "MATCH (w:Workload)\nWHERE w.repo_id = $repo_id\nRETURN count(w) AS count"},
	} {
		for _, check := range checks {
			if check.Name != want.name {
				continue
			}
			if check.Cypher != want.cypher {
				t.Errorf("arm %s cypher = %q, want %q", want.name, check.Cypher, want.cypher)
			}
			if check.Parameters["repo_id"] != "repo-retired" {
				t.Errorf("arm %s repo_id = %v, want repo-retired", want.name, check.Parameters["repo_id"])
			}
		}
	}

	shared, err := BuildRetirementResidueCensus("repo-retired", "/repo/retired", []string{"/repo/live/"}, []string{"scope-a"}, false)
	if err != nil {
		t.Fatalf("BuildRetirementResidueCensus shared root: %v", err)
	}
	for _, check := range shared {
		if check.Name == "parameter_residue" {
			t.Error("shared root must omit the Parameter arm (live owner's Parameters survive)")
		}
	}

	if _, err := BuildRetirementResidueCensus("", "/repo/retired", nil, []string{"scope-a"}, true); err == nil {
		t.Error("empty repo_id must fail closed")
	}
	if _, err := BuildRetirementResidueCensus("repo-retired", "", nil, []string{"scope-a"}, true); err == nil {
		t.Error("empty root must fail closed when Parameters are included")
	}
}

// TestBuildRetirementWorkloadRetractStatements pins the G5w shape: the
// retired repository's Workload, WorkloadInstance, and Endpoint nodes go
// by repo_id anchor, and its #12258 CIRun, CIDeployment, and SecurityAlert
// nodes go by repository_id anchor (every anchor has a per-label index to
// seek), with DETACH DELETE so the DEFINES, EXPOSES_ENDPOINT, USES,
// DEPLOYMENT_SOURCE, RUNS_PIPELINE, PRODUCES_IMAGE, DEPLOYED_TO_ENVIRONMENT,
// FLAGS_REPOSITORY, and REFERENCES_ADVISORY edges die with the nodes. No
// evidence filter: any node carrying the retired repo id is residue,
// whichever writer stamped it.
func TestBuildRetirementWorkloadRetractStatements(t *testing.T) {
	t.Parallel()

	stmts, err := BuildRetirementWorkloadRetractStatements("repo-retired")
	if err != nil {
		t.Fatalf("BuildRetirementWorkloadRetractStatements: %v", err)
	}
	wants := []struct{ pattern, anchor string }{
		{"(w:Workload)", "w.repo_id = $repo_id"},
		{"(i:WorkloadInstance)", "i.repo_id = $repo_id"},
		{"(e:Endpoint)", "e.repo_id = $repo_id"},
		{"(r:CIRun)", "r.repository_id = $repo_id"},
		{"(d:CIDeployment)", "d.repository_id = $repo_id"},
		{"(a:SecurityAlert)", "a.repository_id = $repo_id"},
	}
	if len(stmts) != len(wants) {
		t.Fatalf("len(statements) = %d, want %d (Workload, WorkloadInstance, Endpoint, CIRun, CIDeployment, SecurityAlert)", len(stmts), len(wants))
	}
	for i, want := range wants {
		stmt := stmts[i]
		if !strings.Contains(stmt.Cypher, want.pattern) {
			t.Errorf("statement %d = %q, want it to match %s", i, stmt.Cypher, want.pattern)
		}
		if stmt.Operation != OperationCanonicalRetract {
			t.Errorf("Operation = %q, want %q", stmt.Operation, OperationCanonicalRetract)
		}
		if !strings.Contains(stmt.Cypher, want.anchor) {
			t.Errorf("statement missing %q anchor:\n%s", want.anchor, stmt.Cypher)
		}
		if !strings.HasSuffix(stmt.Cypher, "DETACH DELETE "+want.pattern[1:2]) {
			t.Errorf("statement must DETACH DELETE its node:\n%s", stmt.Cypher)
		}
		if got := stmt.Parameters["repo_id"]; got != "repo-retired" {
			t.Errorf("repo_id parameter = %v, want repo-retired", got)
		}
		if !isIdempotentRetractStatement(stmt) {
			t.Errorf("G5w statement must stay replay-safe:\n%s", stmt.Cypher)
		}
	}

	if _, err := BuildRetirementWorkloadRetractStatements(""); err == nil {
		t.Error("empty repo_id must fail closed")
	}
	if _, err := BuildRetirementWorkloadRetractStatements("  "); err == nil {
		t.Error("blank repo_id must fail closed")
	}
}

// TestRetirementSharedRootQueryCoversEqualAndParentPaths pins the
// ancestor-list contract of the shared-root read: ancestry is computed
// client-side (a literal STARTS WITH <property-expr> predicate over-matches
// on NornicDB) and matched server-side with IN. Live coverage uses the
// parent shape only: two Repository nodes can never carry the same path
// under the repository_path uniqueness constraint, so the equal entry has
// no live shape and this pin is its only guard against a future edit
// dropping it.
func TestRetirementSharedRootQueryCoversEqualAndParentPaths(t *testing.T) {
	t.Parallel()

	cypher, params := RetirementSharedRootQuery("repo-retired", "/root/child")
	if strings.Contains(cypher, "STARTS WITH") {
		t.Errorf("shared-root query must not use STARTS WITH (NornicDB over-matches literal STARTS WITH <property-expr>):\n%s", cypher)
	}
	if !strings.Contains(cypher, "o.path IN $ancestors") {
		t.Errorf("shared-root query missing the ancestor-list match:\n%s", cypher)
	}
	if params["repo_id"] != "repo-retired" {
		t.Errorf("shared-root params repo_id = %v, want repo-retired", params["repo_id"])
	}
	wantAncestors := []string{"/root/child", "/root"}
	gotAncestors, ok := params["ancestors"].([]string)
	if !ok || len(gotAncestors) != len(wantAncestors) {
		t.Fatalf("shared-root params ancestors = %v (%T), want %v", params["ancestors"], params["ancestors"], wantAncestors)
	}
	for i := range wantAncestors {
		if gotAncestors[i] != wantAncestors[i] {
			t.Errorf("shared-root ancestors[%d] = %q, want %q", i, gotAncestors[i], wantAncestors[i])
		}
	}

	_, emptyParams := RetirementSharedRootQuery("repo-retired", "")
	if ancestors, _ := emptyParams["ancestors"].([]string); len(ancestors) != 0 {
		t.Errorf("empty root must yield no ancestors (fail closed), got %v", ancestors)
	}
}

// TestBuildRetirementRepositoryOutgoingEdgeRetractStatements pins G5R.
func TestBuildRetirementRepositoryOutgoingEdgeRetractStatements(t *testing.T) {
	t.Parallel()
	stmts, err := BuildRetirementRepositoryOutgoingEdgeRetractStatements("repo-retired")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(stmts) != 2 {
		t.Fatalf("len = %d, want 2", len(stmts))
	}
	want0 := "MATCH (r:Repository {id: $repo_id})-[e:AFFECTED_BY]->(:AdvisoryGroup)\nDELETE e"
	want1 := "MATCH (r:Repository {id: $repo_id})-[e:PUBLISHES]->()\nDELETE e"
	if stmts[0].Cypher != want0 || stmts[1].Cypher != want1 {
		t.Fatalf("cypher = %q / %q", stmts[0].Cypher, stmts[1].Cypher)
	}
	for _, s := range stmts {
		if s.Operation != OperationCanonicalRetract {
			t.Fatalf("op = %q", s.Operation)
		}
		if s.Parameters["repo_id"] != "repo-retired" {
			t.Fatalf("repo_id = %v", s.Parameters["repo_id"])
		}
	}
	if _, err := BuildRetirementRepositoryOutgoingEdgeRetractStatements("  "); err == nil {
		t.Error("empty repo id must fail closed")
	}
}

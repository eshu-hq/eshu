// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package serviceevidence

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// Helper file for TestScopeMayHoldWorkloadCandidatesDifferentialLive in
// workload_candidate_precondition_live_test.go: the generated corpus, the
// extraction replay, and the bulk seed. It defines no Test function.

// probeDiffCase is one scope generation: an optional repository fact and its
// file facts, as the JSON text the collector would persist.
type probeDiffCase struct {
	name  string
	repo  string
	files []string
	// mustBeFalse marks shapes that hold only null, empty, or blank signal
	// values and no Jenkinsfile path (or a parsed payload that is not a JSON
	// object): the value-aware probe must answer false.
	// This is the tightness proof; the false-negative check is the safety proof.
	mustBeFalse bool
}

// keyExistenceBaselineSQL is the pre-value-aware probe (#9986 first fix): key
// existence only. It is used only to report how much the value-aware probe
// narrows the answer; no assertion depends on it.
const keyExistenceBaselineSQL = `SELECT EXISTS (
  SELECT 1 FROM fact_records AS repo
  WHERE repo.scope_id = $1 AND repo.generation_id = $2 AND repo.fact_kind = 'repository'
    AND repo.payload->>'graph_id' <> '' AND repo.payload->>'name' <> ''
    AND EXISTS (
      SELECT 1 FROM fact_records AS f
      WHERE f.scope_id = $1 AND f.generation_id = $2 AND f.fact_kind = 'file'
        AND f.payload->>'repo_id' = repo.payload->>'graph_id'
        AND f.payload->'parsed_file_data' ?| $3::text[]))`

// probeDiffValueShapes are the JSON values one parsed_file_data key can hold.
// They cover the null and empty shapes the parsers really emit (QA showed
// k8s_resources stored as JSON null) next to every shape extraction could
// read as a signal.
var probeDiffValueShapes = []struct{ name, json string }{
	{"null", `null`},
	{"empty-array", `[]`},
	{"array-int", `[1]`},
	{"array-object", `[{"kind":"Deployment","namespace":"prod"}]`},
	{"empty-string", `""`},
	{"blank-string", `"   "`},
	{"tab-string", `"\t"`},
	{"nbsp-string", `" "`},
	{"string", `"x"`},
	{"nil-string", `"<nil>"`},
	{"docker-compose", `"docker_compose"`},
	{"padded-docker-compose", `" docker_compose "`},
	{"nbsp-docker-compose", `" docker_compose "`},
	{"github-workflow", `"github_actions_workflow"`},
	{"zero", `0`},
	{"one", `1`},
	{"true", `true`},
	{"false", `false`},
	{"empty-object", `{}`},
	{"object", `{"a":1}`},
}

// probeDiffPaths and probeDiffLanguages are the file-fact fields extraction
// reads next to the parsed payload (Jenkinsfile and workflow conventions, and
// the dockerfile, groovy, yaml language gates).
var (
	probeDiffPaths = []string{
		"x", "Jenkinsfile", " jenkinsfile\t", "JenKinsfile", "Jenkinſfile",
		"ci/Jenkinsfile", ".github/workflows/ci.yml",
	}
	probeDiffLanguages = []string{"", "dockerfile", "groovy", " YAML "}
)

// probeDiffPathIsJenkinsfile reports whether probeDiffPaths[i] is a spelling
// extraction accepts as the Jenkinsfile convention (the first five entries
// after "x"); "ci/Jenkinsfile" and the workflow path are not.
func probeDiffPathIsJenkinsfile(i int) bool { return i >= 1 && i <= 4 }

// probeDiffValueIsEmpty reports whether a shape carries no evidence for the
// key: null or an empty list for an array bucket, null or blank for
// chart_type, anything but a known artifact type for artifact_type.
func probeDiffValueIsEmpty(key, shape string) bool {
	switch key {
	case "chart_type":
		switch shape {
		case "null", "empty-string", "blank-string", "tab-string", "nbsp-string", "nil-string":
			return true
		}
	case "artifact_type":
		switch shape {
		case "docker-compose", "padded-docker-compose", "nbsp-docker-compose", "github-workflow":
			return false
		}
		return true
	default:
		return shape == "null" || shape == "empty-array"
	}
	return false
}

func probeDiffFile(repoID any, language, path, parsed string) string {
	payload := map[string]any{"repo_id": repoID, "language": language, "relative_path": path}
	if parsed != "" {
		payload["parsed_file_data"] = json.RawMessage(parsed)
	}
	out, _ := json.Marshal(payload)
	return string(out)
}

func probeDiffRepo(graphID, name string) string {
	return fmt.Sprintf(`{"graph_id":%s,"name":%s}`, graphID, name)
}

func probeDiffCases() []probeDiffCase {
	const repo = `{"graph_id":"r1","name":"R"}`
	var cases []probeDiffCase
	add := func(name, repoJSON string, files ...string) {
		cases = append(cases, probeDiffCase{name: name, repo: repoJSON, files: files})
	}
	addEmpty := func(name, repoJSON string, files ...string) {
		cases = append(cases, probeDiffCase{name: name, repo: repoJSON, files: files, mustBeFalse: true})
	}
	// One signal key at a time, every value shape, every language and path.
	for _, key := range factload.WorkloadCandidateSignalKeys {
		for _, shape := range probeDiffValueShapes {
			for _, lang := range probeDiffLanguages {
				for pathIndex, path := range probeDiffPaths {
					name := fmt.Sprintf("%s=%s lang=%q path=%q", key, shape.name, lang, path)
					file := probeDiffFile("r1", lang, path, fmt.Sprintf(`{%q:%s}`, key, shape.json))
					if probeDiffValueIsEmpty(key, shape.name) && !probeDiffPathIsJenkinsfile(pathIndex) {
						addEmpty(name, repo, file)
						continue
					}
					add(name, repo, file)
				}
			}
		}
	}
	// No signal key at all: only the path convention can speak.
	for _, parsed := range []string{`{}`, `{"unrelated":[1]}`, `[]`, `"x"`, `null`, ``, `["k8s_resources"]`} {
		// Extraction reads parsed_file_data only when it is a JSON object, so a
		// non-object payload yields no candidate whatever the path says.
		notObject := parsed != `{}` && parsed != `{"unrelated":[1]}`
		for _, lang := range probeDiffLanguages {
			for pathIndex, path := range probeDiffPaths {
				name := fmt.Sprintf("no-key parsed=%s lang=%q path=%q", parsed, lang, path)
				file := probeDiffFile("r1", lang, path, parsed)
				if notObject || !probeDiffPathIsJenkinsfile(pathIndex) {
					addEmpty(name, repo, file)
					continue
				}
				add(name, repo, file)
			}
		}
	}
	// QA shape: every signal key present and null / empty on every file.
	nullish := `{"k8s_resources":null,"argocd_applications":null,"argocd_applicationsets":null,` +
		`"cloudformation_resources":null,"cloudformation_parameters":null,"cloudformation_outputs":null,` +
		`"cloudformation_cross_stack_imports":null,"cloudformation_cross_stack_exports":null,"dockerfile_stages":[]}`
	addEmpty("qa all-null signal keys, many files", repo,
		probeDiffFile("r1", "yaml", "a.yaml", nullish), probeDiffFile("r1", "yaml", "b.yaml", nullish))
	// Several files: a signal only on a later file, a blank chart_type next to
	// a real stage list, and signals split across repositories.
	add("signal on the second file only", repo,
		probeDiffFile("r1", "yaml", "a.yaml", `{"k8s_resources":null}`),
		probeDiffFile("r1", "yaml", "b.yaml", `{"k8s_resources":[{"kind":"Service"}]}`))
	add("blank chart_type beside real stages", repo,
		probeDiffFile("r1", "dockerfile", "Dockerfile", `{"chart_type":"","dockerfile_stages":[{"name":"x"}]}`))
	add("signal belongs to a foreign repo_id", repo,
		probeDiffFile("r2", "yaml", "a.yaml", `{"k8s_resources":[{"kind":"Service"}]}`))
	// Repository identity shapes.
	for _, graphID := range []string{`"r1"`, `null`, `""`, `"  "`, `"<nil>"`, `5`, `"r1 "`} {
		for _, name := range []string{`"R"`, `null`, `""`, `"  "`, `"<nil>"`} {
			add(fmt.Sprintf("identity graph_id=%s name=%s", graphID, name), probeDiffRepo(graphID, name),
				probeDiffFile("r1", "yaml", "a.yaml", `{"k8s_resources":[{"kind":"Service"}]}`),
				probeDiffFile(5, "yaml", "b.yaml", `{"k8s_resources":[{"kind":"Service"}]}`))
		}
	}
	for _, repoID := range []any{nil, "", "  ", "r1", " r1 ", 5} {
		add(fmt.Sprintf("file repo_id=%v", repoID), repo,
			probeDiffFile(repoID, "yaml", "a.yaml", `{"k8s_resources":[{"kind":"Service"}]}`))
	}
	add("no repository fact", "", probeDiffFile("r1", "yaml", "a.yaml", `{"k8s_resources":[{"kind":"Service"}]}`))
	add("repository only", repo)
	return cases
}

// extractProbeDiffCandidates runs production extraction on the case payloads,
// decoded the way the fact loader decodes them.
func extractProbeDiffCandidates(t *testing.T, c probeDiffCase) []workload.WorkloadCandidate {
	t.Helper()
	var envelopes []facts.Envelope
	decode := func(kind, raw string) {
		var payload map[string]any
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			t.Fatalf("decode %s payload %q: %v", kind, raw, err)
		}
		envelopes = append(envelopes, facts.Envelope{FactKind: kind, Payload: payload})
	}
	if c.repo != "" {
		decode("repository", c.repo)
	}
	for _, file := range c.files {
		decode("file", file)
	}
	candidates, _ := workload.ExtractWorkloadCandidates(envelopes)
	return candidates
}

// seedProbeDiffCases writes one scope, generation, and fact set per case with
// three bulk statements.
func seedProbeDiffCases(ctx context.Context, t *testing.T, db *sql.DB, cases []probeDiffCase) {
	t.Helper()
	type factRow struct {
		FactID       string          `json:"fact_id"`
		ScopeID      string          `json:"scope_id"`
		GenerationID string          `json:"generation_id"`
		Kind         string          `json:"kind"`
		Payload      json.RawMessage `json:"payload"`
	}
	var scopes []string
	var rows []factRow
	for i, c := range cases {
		scopeID, generationID := fmt.Sprintf("scope-d%d", i), fmt.Sprintf("gen-d%d", i)
		scopes = append(scopes, scopeID)
		if c.repo != "" {
			rows = append(rows, factRow{fmt.Sprintf("d%d-repo", i), scopeID, generationID, "repository", json.RawMessage(c.repo)})
		}
		for j, file := range c.files {
			rows = append(rows, factRow{fmt.Sprintf("d%d-file%d", i, j), scopeID, generationID, "file", json.RawMessage(file)})
		}
	}
	scopeJSON, err := json.Marshal(scopes)
	if err != nil {
		t.Fatalf("marshal scopes: %v", err)
	}
	rowJSON, err := json.Marshal(rows)
	if err != nil {
		t.Fatalf("marshal facts: %v", err)
	}
	for _, stmt := range []string{
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status)
SELECT s, 'git', 'git', 'k', 'git', 'p0', now(), now(), 'active' FROM jsonb_array_elements_text($1::jsonb) AS s`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
SELECT 'gen-d' || (ord - 1), s, 'poll', now(), now(), 'active'
FROM jsonb_array_elements_text($1::jsonb) WITH ORDINALITY AS t(s, ord)`,
	} {
		if _, err := db.ExecContext(ctx, stmt, string(scopeJSON)); err != nil {
			t.Fatalf("seed differential scopes: %v", err)
		}
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT r.fact_id, r.scope_id, r.generation_id, r.kind, 's', 'git', 'k', now(), now(), FALSE, r.payload
FROM jsonb_to_recordset($1::jsonb) AS r(fact_id text, scope_id text, generation_id text, kind text, payload jsonb)`,
		string(rowJSON)); err != nil {
		t.Fatalf("seed differential facts: %v", err)
	}
}

func runProjectedWorkloadCandidateAndOverlayParityLive(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	base := time.Date(2026, time.August, 2, 12, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ('scope-proj', 'git', 'git', 'k', 'git', 'p0', $1, $1, 'active', 'gen-proj')`, base); err != nil {
		t.Fatalf("seed scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ('gen-proj', 'scope-proj', 'poll', $1, $1, 'active')`, base); err != nil {
		t.Fatalf("seed generation: %v", err)
	}

	hugeFunctions := `[{"name":"bigFn","body":"` + strings.Repeat("x", 4096) + `"}]`
	seedRows := []struct {
		id      string
		kind    string
		offset  time.Duration
		tomb    bool
		payload string
	}{
		{"f-01-repo", "repository", 1 * time.Second, false, `{"graph_id":"repo-1","name":"payments","full_generation":true,"extra_repo_field":"keep"}`},
		{"f-02-k8s-argo", "file", 2 * time.Second, false, `{"repo_id":"repo-1","relative_path":"deploy/prod/app.yaml","language":"yaml","parsed_file_data":{"k8s_resources":[{"kind":"Deployment","namespace":"payments-prod"}],"argocd_applications":[{"dest_namespace":"prod"}],"argocd_applicationsets":[{"dest_namespace":"staging"}],"kustomize_overlays":[{"namespace":"qa"}],"functions":` + hugeFunctions + `,"imports":[{"name":"unused"}]}}`},
		{"f-03-openapi-fw", "file", 3 * time.Second, false, `{"repo_id":"repo-1","relative_path":"api/openapi.yaml","language":"yaml","parsed_file_data":{"source":"openapi: 3.0.0\npaths:\n  /v1/pay:\n    get:\n      operationId: getPay\n","framework_semantics":{"frameworks":["express"],"express":{"route_paths":["/health"],"route_methods":["get"]}},"chart_type":"application","variables":[{"name":"SECRET"}]}}`},
		{"f-03b-dockerfile", "file", 3500 * time.Millisecond, false, `{"repo_id":"repo-1","relative_path":"Dockerfile","language":"dockerfile","parsed_file_data":{"dockerfile_stages":[{"from":"golang:1.24"}]}}`},
		{"f-03c-groovy-lib", "file", 3600 * time.Millisecond, false, `{"repo_id":"repo-1","relative_path":"vars/deploy.groovy","language":"groovy","parsed_file_data":{"pipeline_calls":[{"name":"deploy"}]}}`},
		{"f-03d-gha-workflow", "file", 3700 * time.Millisecond, false, `{"repo_id":"repo-1","relative_path":".github/workflows/ci.yaml","language":"yaml","parsed_file_data":{"artifact_type":"github_actions_workflow"}}`},
		{"f-03e-compose", "file", 3800 * time.Millisecond, false, `{"repo_id":"repo-1","relative_path":"compose.yaml","language":"yaml","parsed_file_data":{"artifact_type":"docker_compose","docker_compose_services":[{"name":"web"}]}}`},
		{"f-03f-cfn", "file", 3900 * time.Millisecond, false, `{"repo_id":"repo-1","relative_path":"infra/stack.yaml","language":"yaml","parsed_file_data":{"cloudformation_resources":[{"type":"AWS::ECS::Service"}],"cloudformation_parameters":[{"name":"Env"}],"cloudformation_outputs":[{"name":"URL"}],"cloudformation_cross_stack_imports":[{"name":"Vpc"}],"cloudformation_cross_stack_exports":[{"name":"Svc"}]}}`},
		{"f-04-empty-pfd", "file", 4 * time.Second, false, `{"repo_id":"repo-1","relative_path":"Jenkinsfile","language":"groovy","parsed_file_data":{"functions":` + hugeFunctions + `}}`},
		{"f-05-tombstone", "file", 5 * time.Second, true, `{"repo_id":"repo-1","relative_path":"helm/values-staging.yaml","parsed_file_data":{"k8s_resources":null}}`},
		{"f-06-malformed", "file", 6 * time.Second, false, `{"repo_id":"repo-1","relative_path":"bad.yaml","parsed_file_data":["not-an-object"]}`},
		{"f-07-skip-kind", "content_entity", 7 * time.Second, false, `{"entity_type":"Function","entity_name":"skip"}`},
	}
	for _, r := range seedRows {
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
    collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
    observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES (
    $1, 'scope-proj', 'gen-proj', $2, $1, '1.0.0', 'git', 1, 'high', 'git', $1, $3, $3, $4, $5::jsonb, fact_domain_family($2)
)`, r.id, r.kind, base.Add(r.offset), r.tomb, r.payload); err != nil {
			t.Fatalf("seed %s: %v", r.id, err)
		}
	}

	store := NewWorkloadCandidateStore(liveSQLDB{DB: db})
	gotCandFacts, err := store.listScopeProjectedCodeFacts(ctx, "scope-proj", "gen-proj", 2, workloadCandidateFactQueries)
	if err != nil {
		t.Fatalf("ListScopeWorkloadCandidateFacts(pageSize=2): %v", err)
	}
	fullCandFacts, err := listFullFactsByKindForTest(ctx, db, "scope-proj", "gen-proj", []string{"repository", "file"})
	if err != nil {
		t.Fatalf("listFullFactsByKindForTest(repository,file): %v", err)
	}
	if len(gotCandFacts) != len(fullCandFacts) {
		t.Fatalf("candidate row count = %d, want %d", len(gotCandFacts), len(fullCandFacts))
	}
	gotCands, gotEnvs := workload.ExtractWorkloadCandidates(gotCandFacts)
	wantCands, wantEnvs := workload.ExtractWorkloadCandidates(fullCandFacts)
	if !reflect.DeepEqual(gotCands, wantCands) {
		t.Fatalf("ExtractWorkloadCandidates mismatch:\ngot:  %+v\nwant: %+v", gotCands, wantCands)
	}
	if !reflect.DeepEqual(gotEnvs, wantEnvs) {
		t.Fatalf("ExtractWorkloadCandidates envs mismatch:\ngot:  %+v\nwant: %+v", gotEnvs, wantEnvs)
	}
	for _, env := range gotCandFacts {
		if env.FactID == "f-01-repo" && env.Payload["extra_repo_field"] != "keep" {
			t.Fatalf("repository payload not preserved verbatim: %#v", env.Payload)
		}
		if env.FactID == "f-02-k8s-argo" {
			pfd, _ := env.Payload["parsed_file_data"].(map[string]any)
			if _, leaked := pfd["functions"]; leaked {
				t.Fatal("projected candidate file fact leaked functions AST bucket")
			}
			if _, leaked := pfd["imports"]; leaked {
				t.Fatal("projected candidate file fact leaked imports AST bucket")
			}
		}
		if env.FactID == "f-04-empty-pfd" {
			if pfd, ok := env.Payload["parsed_file_data"].(map[string]any); !ok || len(pfd) != 0 {
				t.Fatalf("f-04 parsed_file_data = %#v, want empty map", env.Payload["parsed_file_data"])
			}
		}
	}

	gotOverlayFacts, err := store.listScopeProjectedCodeFacts(ctx, "scope-proj", "gen-proj", 2, overlayEnvironmentFileFactQueries)
	if err != nil {
		t.Fatalf("ListScopeOverlayEnvironmentFileFacts(pageSize=2): %v", err)
	}
	fullFiles, err := listFullFactsByKindForTest(ctx, db, "scope-proj", "gen-proj", []string{"file"})
	if err != nil {
		t.Fatalf("listFullFactsByKindForTest(file): %v", err)
	}
	gotOverlayEnvs := workload.ExtractOverlayEnvironmentsFromEnvelopes(gotOverlayFacts)
	wantOverlayEnvs := workload.ExtractOverlayEnvironmentsFromEnvelopes(fullFiles)
	if !reflect.DeepEqual(gotOverlayEnvs, wantOverlayEnvs) {
		t.Fatalf("ExtractOverlayEnvironmentsFromEnvelopes mismatch:\ngot:  %+v\nwant: %+v", gotOverlayEnvs, wantOverlayEnvs)
	}
	for _, env := range gotOverlayFacts {
		if env.FactID == "f-03-openapi-fw" {
			pfd, _ := env.Payload["parsed_file_data"].(map[string]any)
			for _, dropped := range []string{"source", "framework_semantics", "k8s_resources", "variables"} {
				if _, leaked := pfd[dropped]; leaked {
					t.Errorf("overlay file fact leaked %q", dropped)
				}
			}
		}
	}

	mayHold, err := store.ScopeMayHoldWorkloadCandidates(ctx, "scope-proj", "gen-proj")
	if err != nil || !mayHold {
		t.Fatalf("ScopeMayHoldWorkloadCandidates(scope-proj) = (%v, %v), want (true, nil)", mayHold, err)
	}
	mayHoldMissing, err := store.ScopeMayHoldWorkloadCandidates(ctx, "scope-proj", "gen-missing")
	if err != nil || mayHoldMissing {
		t.Fatalf("ScopeMayHoldWorkloadCandidates(gen-missing) = (%v, %v), want (false, nil)", mayHoldMissing, err)
	}

	probeArgs := []any{
		"scope-proj", "gen-proj",
		array.StringArray(factload.WorkloadCandidateSignalKeys),
		array.StringArray(factload.WorkloadCandidateArrayBucketKeys),
		array.StringArray(factload.WorkloadCandidatePresenceKeys),
		array.StringArray(factload.WorkloadCandidateTokenKeys),
	}
	for _, tc := range []struct {
		name  string
		query string
		args  []any
	}{
		{"candidate_precondition_probe", workloadCandidatePreconditionSQL, probeArgs},
		{"candidate_first_page", listScopeWorkloadCandidateFactsFirstPageQuery, []any{"scope-proj", "gen-proj", 100}},
		{"candidate_tail_keys", listScopeWorkloadCandidateTailKeysQuery, []any{"scope-proj", "gen-proj", base, "f-01-repo"}},
		{"candidate_hydrate", HydrateScopeWorkloadCandidateFactsByIDsQuery, []any{[]string{"f-02-k8s-argo"}, "scope-proj", "gen-proj"}},
		{"overlay_first_page", listScopeOverlayEnvironmentFileFactsFirstPageQuery, []any{"scope-proj", "gen-proj", 100}},
		{"overlay_tail_keys", listScopeOverlayEnvironmentFileTailKeysQuery, []any{"scope-proj", "gen-proj", base, "f-02-k8s-argo"}},
		{"overlay_hydrate", HydrateScopeOverlayEnvironmentFileFactsByIDsQuery, []any{[]string{"f-02-k8s-argo"}, "scope-proj", "gen-proj"}},
	} {
		t.Run("plan_"+tc.name, func(t *testing.T) {
			if tc.name == "candidate_precondition_probe" {
				logExplainAnalyzeBuffers(t, ctx, db, tc.name, tc.query, tc.args...)
			}
			rows, err := db.QueryContext(ctx, "EXPLAIN (FORMAT JSON) "+tc.query, tc.args...)
			if err != nil {
				t.Fatalf("EXPLAIN %s: %v", tc.name, err)
			}
			defer func() { _ = rows.Close() }()
			var raw json.RawMessage
			if !rows.Next() || rows.Scan(&raw) != nil {
				t.Fatalf("EXPLAIN %s returned no plan", tc.name)
			}
			planText := string(raw)
			if !strings.Contains(planText, "fact_records_code") {
				t.Errorf("%s plan did not prune to fact_records_code:\n%s", tc.name, planText)
			}
			for _, other := range []string{
				"fact_records_cloud_infra", "fact_records_documentation",
				"fact_records_identity_secrets", "fact_records_kubernetes_runtime",
				"fact_records_supply_chain", "fact_records_operations", "fact_records_reducer_derived",
			} {
				if strings.Contains(planText, other) {
					t.Errorf("%s plan leaked non-code partition %s:\n%s", tc.name, other, planText)
				}
			}
		})
	}
}

func runProjectedWorkloadNullDomainFamilyParityLive(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	if err := setupUnpartitionedNullableSchemaForTest(ctx, db); err != nil {
		t.Fatalf("setupUnpartitionedNullableSchemaForTest: %v", err)
	}
	base := time.Date(2026, time.August, 2, 12, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ('scope-null', 'git', 'git', 'k', 'git', 'p0', $1, $1, 'active', 'gen-null')`, base); err != nil {
		t.Fatalf("seed nullable scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ('gen-null', 'scope-null', 'poll', $1, $1, 'active')`, base); err != nil {
		t.Fatalf("seed nullable generation: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
    collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
    observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES
    ('n-1', 'scope-null', 'gen-null', 'repository', 'n-1', '1.0.0', 'git', 1, 'high', 'git', 'n-1', $1, $1, FALSE, '{"graph_id":"r-null","name":"legacy"}'::jsonb, NULL),
    ('n-2', 'scope-null', 'gen-null', 'file', 'n-2', '1.0.0', 'git', 1, 'high', 'git', 'n-2', $2, $2, FALSE, '{"repo_id":"r-null","relative_path":"deploy/prod/app.yaml","parsed_file_data":{"argocd_applications":[{"dest_namespace":"prod"}],"functions":[{"name":"drop"}]}}'::jsonb, NULL),
    ('n-3', 'scope-null', 'gen-null', 'file', 'n-3', '1.0.0', 'git', 1, 'high', 'git', 'n-3', $3, $3, FALSE, '{"repo_id":"r-null","relative_path":"helm/values-qa.yaml","parsed_file_data":{"k8s_resources":[{"kind":"Deployment"}]}}'::jsonb, NULL)`,
		base, base.Add(time.Second), base.Add(2*time.Second)); err != nil {
		t.Fatalf("seed nullable rows: %v", err)
	}
	store := NewWorkloadCandidateStore(liveSQLDB{DB: db})
	cands, err := store.listScopeProjectedCodeFacts(ctx, "scope-null", "gen-null", 1, workloadCandidateFactQueries)
	if err != nil {
		t.Fatalf("nullable ListScopeWorkloadCandidateFacts: %v", err)
	}
	if len(cands) != 3 {
		t.Fatalf("nullable candidate rows = %d, want 3", len(cands))
	}
	overlays, err := store.listScopeProjectedCodeFacts(ctx, "scope-null", "gen-null", 1, overlayEnvironmentFileFactQueries)
	if err != nil {
		t.Fatalf("nullable ListScopeOverlayEnvironmentFileFacts: %v", err)
	}
	if len(overlays) != 2 {
		t.Fatalf("nullable overlay rows = %d, want 2", len(overlays))
	}
	mayHold, err := store.ScopeMayHoldWorkloadCandidates(ctx, "scope-null", "gen-null")
	if err != nil || !mayHold {
		t.Fatalf("nullable ScopeMayHoldWorkloadCandidates = (%v, %v), want (true, nil)", mayHold, err)
	}
}

func logExplainAnalyzeBuffers(t *testing.T, ctx context.Context, db *sql.DB, label, query string, args ...any) {
	t.Helper()
	rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN ANALYZE %s: %v", label, err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan EXPLAIN %s: %v", label, err)
		}
		lines = append(lines, line)
	}
	t.Logf("EXPLAIN (ANALYZE, BUFFERS) %s:\n%s", label, strings.Join(lines, "\n"))
}

func listFullFactsByKindForTest(
	ctx context.Context,
	db *sql.DB,
	scopeID string,
	generationID string,
	kinds []string,
) ([]facts.Envelope, error) {
	rows, err := db.QueryContext(ctx, `
SELECT
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
    collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
    COALESCE(source_uri, ''), COALESCE(source_record_id, ''), observed_at, is_tombstone, payload
FROM fact_records
WHERE scope_id = $1 AND generation_id = $2 AND fact_kind = ANY($3::text[])
ORDER BY observed_at ASC, fact_id ASC`, scopeID, generationID, kinds)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var loaded []facts.Envelope
	for rows.Next() {
		env, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		loaded = append(loaded, env)
	}
	return loaded, rows.Err()
}

func setupUnpartitionedNullableSchemaForTest(ctx context.Context, db *sql.DB) error {
	ddl := []string{
		`CREATE TABLE ingestion_scopes (
			scope_id TEXT PRIMARY KEY, scope_kind TEXT NOT NULL, source_system TEXT NOT NULL,
			source_key TEXT NOT NULL, collector_kind TEXT NOT NULL DEFAULT 'unknown',
			partition_key TEXT NOT NULL DEFAULT '', active_generation_id TEXT NULL,
			observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			status TEXT NOT NULL DEFAULT 'active', payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE TABLE scope_generations (
			generation_id TEXT PRIMARY KEY,
			scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			trigger_kind TEXT NOT NULL, observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			status TEXT NOT NULL, activated_at TIMESTAMPTZ NULL, superseded_at TIMESTAMPTZ NULL,
			payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE TABLE fact_records (
			fact_id TEXT PRIMARY KEY,
			scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
			fact_kind TEXT NOT NULL, domain_family TEXT NULL, stable_fact_key TEXT NOT NULL,
			schema_version TEXT NOT NULL DEFAULT '0.0.0', collector_kind TEXT NOT NULL DEFAULT 'unknown',
			fencing_token BIGINT NOT NULL DEFAULT 0, source_confidence TEXT NOT NULL DEFAULT 'unknown',
			source_system TEXT NOT NULL, source_fact_key TEXT NOT NULL,
			source_uri TEXT NULL, source_record_id TEXT NULL,
			observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			is_tombstone BOOLEAN NOT NULL DEFAULT FALSE, payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE INDEX fact_records_scope_generation_keyset_idx ON fact_records (scope_id, generation_id, observed_at ASC, fact_id ASC)`,
	}
	for _, stmt := range ddl {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func verifySkewedHydrateGenericPlansForTest(
	ctx context.Context,
	t *testing.T,
	db *sql.DB,
	scopeID string,
	genID string,
	sampleIDs []string,
	partitioned bool,
) {
	t.Helper()
	for _, stmt := range []string{
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'scope-noise-' || i, 'git', 'git', 'k-' || i, 'git', 'pk-noise-' || i, now(), now(), 'active', 'gen-noise-' || i
FROM generate_series(1, 1000) AS i ON CONFLICT DO NOTHING`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
SELECT 'gen-noise-' || i, 'scope-noise-' || i, 'poll', now(), now(), 'active'
FROM generate_series(1, 1000) AS i ON CONFLICT DO NOTHING`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ('gen-other-13013', '` + scopeID + `', 'poll', now(), now(), 'superseded') ON CONFLICT DO NOTHING`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'skew-noise-' || i || '-' || k, 'scope-noise-' || i, 'gen-noise-' || i, 'file',
       'file:noise:' || i || ':' || k, '1.0.0', 'git', 1, 'high', 'git', 'noise-' || i || '-' || k,
       now(), now(), FALSE, '{}'::jsonb, 'code'
FROM generate_series(1, 1000) AS i, generate_series(1, 2) AS k`,
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES ('skew-other-gen-1', '` + scopeID + `', 'gen-other-13013', 'file', 'file:other-gen', '1.0.0', 'git', 1, 'high', 'git', 'other-gen', now(), now(), FALSE, '{}'::jsonb, 'code')`,
		`ANALYZE fact_records`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed post-524 skewed fixture: %v", err)
		}
	}

	probeIDs := append(append([]string(nil), sampleIDs...), "skew-noise-1-1", "skew-other-gen-1")
	execArgs := fmt.Sprintf("ARRAY['%s']::text[], '%s', '%s'", strings.Join(probeIDs, "','"), scopeID, genID)
	queries := []struct{ name, query string }{
		{"workload_candidate", HydrateScopeWorkloadCandidateFactsByIDsQuery},
		{"overlay_env", HydrateScopeOverlayEnvironmentFileFactsByIDsQuery},
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, `SET plan_cache_mode = force_generic_plan`); err != nil {
		t.Fatalf("SET force_generic_plan: %v", err)
	}
	wantPK := "fact_records_pkey"
	if partitioned {
		wantPK = "fact_records_code_pkey"
	}
	for _, tc := range queries {
		plan, bufs := explainPreparedJSONBuffersForTest(ctx, t, conn, "skew_"+tc.name, "(text[], text, text)", tc.query, execArgs)
		if !strings.Contains(plan, "$1") {
			t.Fatalf("%s did not produce a generic plan:\n%s", tc.name, plan)
		}
		if strings.Contains(plan, "scope_generation_idx") || strings.Contains(plan, "scope_id_generation_id") {
			t.Fatalf("%s regressed to scope_generation scan:\n%s", tc.name, plan)
		}
		if strings.Contains(plan, "Seq Scan") {
			t.Fatalf("%s used Seq Scan:\n%s", tc.name, plan)
		}
		if !strings.Contains(plan, wantPK) {
			t.Fatalf("%s missing %q:\n%s", tc.name, wantPK, plan)
		}
		rows, err := conn.QueryContext(ctx, tc.query, probeIDs, scopeID, genID)
		if err != nil {
			t.Fatalf("%s query error: %v", tc.name, err)
		}
		gotCount := 0
		for rows.Next() {
			env, scanErr := backfill.ScanFactEnvelope(rows)
			if scanErr != nil {
				_ = rows.Close()
				t.Fatalf("%s scan error: %v", tc.name, scanErr)
			}
			if env.ScopeID != scopeID || env.GenerationID != genID {
				_ = rows.Close()
				t.Fatalf("%s leaked foreign row %s (%s/%s)", tc.name, env.FactID, env.ScopeID, env.GenerationID)
			}
			gotCount++
		}
		_ = rows.Close()
		if gotCount != len(sampleIDs) {
			t.Fatalf("%s returned %d rows, want %d", tc.name, gotCount, len(sampleIDs))
		}
		t.Logf("#13013 skewed generic-plan PK (%s, partitioned=%v): buffers=%d rows=%d", tc.name, partitioned, bufs, gotCount)
	}
}

func explainPreparedJSONBuffersForTest(
	ctx context.Context,
	t *testing.T,
	conn *sql.Conn,
	name string,
	paramTypes string,
	query string,
	execArgs string,
) (string, int64) {
	t.Helper()
	if _, err := conn.ExecContext(ctx, "PREPARE "+name+" "+paramTypes+" AS "+query); err != nil {
		t.Fatalf("PREPARE %s: %v", name, err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+name) }()
	var raw string
	if err := conn.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE "+name+"("+execArgs+")").Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN EXECUTE %s: %v", name, err)
	}
	var parsed []struct {
		Plan struct {
			SharedHitBlocks  int64 `json:"Shared Hit Blocks"`
			SharedReadBlocks int64 `json:"Shared Read Blocks"`
		} `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil || len(parsed) == 0 {
		t.Fatalf("parse EXPLAIN JSON (%s): err=%v raw=%s", name, err, raw)
	}
	return raw, parsed[0].Plan.SharedHitBlocks + parsed[0].Plan.SharedReadBlocks
}

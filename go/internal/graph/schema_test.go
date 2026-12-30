// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	sdkgraph "github.com/eshu-hq/eshu-sdk/runtimecontract/graph"
)

func TestSchemaStatementsContainsExpectedConstraints(t *testing.T) {
	t.Parallel()

	stmts := SchemaStatements()
	if len(stmts) == 0 {
		t.Fatal("SchemaStatements() returned empty slice")
	}

	expected := []string{
		"CREATE CONSTRAINT repository_id IF NOT EXISTS",
		"CREATE CONSTRAINT repository_path IF NOT EXISTS",
		"CREATE CONSTRAINT path IF NOT EXISTS FOR (f:File)",
		"CREATE CONSTRAINT directory_path IF NOT EXISTS",
		"CREATE CONSTRAINT evidence_artifact_id IF NOT EXISTS",
		"CREATE CONSTRAINT environment_name IF NOT EXISTS",
		"CREATE CONSTRAINT function_unique IF NOT EXISTS",
		"CREATE CONSTRAINT class_unique IF NOT EXISTS",
		"CREATE CONSTRAINT parameter_unique IF NOT EXISTS",
		"CREATE CONSTRAINT platform_id IF NOT EXISTS",
		"CREATE CONSTRAINT source_local_record_unique IF NOT EXISTS",
		"CREATE CONSTRAINT codeowner_team_ref IF NOT EXISTS FOR (t:CodeownerTeam) REQUIRE t.ref IS UNIQUE",
	}
	for _, want := range expected {
		found := false
		for _, stmt := range stmts {
			if strings.Contains(stmt, want) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("SchemaStatements() missing constraint containing %q", want)
		}
	}
}

func TestSchemaStatementsForBackendPreservesNeo4jCompositeUniqueness(t *testing.T) {
	t.Parallel()

	stmts, err := SchemaStatementsForBackend(SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend(%q) error = %v, want nil", SchemaBackendNeo4j, err)
	}

	assertContainsStatement(t, stmts, "CREATE CONSTRAINT function_unique IF NOT EXISTS FOR (f:Function) REQUIRE (f.name, f.path, f.line_number) IS UNIQUE")
	assertNoStatementContains(t, stmts, "Function) REQUIRE (f.name, f.path, f.line_number) IS NODE KEY")
}

func TestSchemaStatementsIncludeFunctionRetractLookupIndexes(t *testing.T) {
	t.Parallel()

	stmts, err := SchemaStatementsForBackend(SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend(%q) error = %v, want nil", SchemaBackendNeo4j, err)
	}

	expected := []string{
		"CREATE INDEX function_repo_id IF NOT EXISTS FOR (f:Function) ON (f.repo_id)",
		"CREATE INDEX function_path IF NOT EXISTS FOR (f:Function) ON (f.path)",
	}
	for _, want := range expected {
		assertContainsStatement(t, stmts, want)
	}
}

func TestSchemaStatementsForBackendRejectsUnknownBackend(t *testing.T) {
	t.Parallel()

	for _, backend := range []SchemaBackend{"falkordb", "nornicdb"} {
		_, err := SchemaStatementsForBackend(backend)
		if err == nil {
			t.Fatalf("SchemaStatementsForBackend(%q) error = nil, want non-nil", backend)
		}
		if !strings.Contains(err.Error(), "unsupported schema backend") {
			t.Fatalf("error = %q, want unsupported schema backend", err.Error())
		}
	}
}

func TestSchemaStatementsContainsPerformanceIndexes(t *testing.T) {
	t.Parallel()

	stmts := SchemaStatements()

	expected := []string{
		"CREATE INDEX function_lang IF NOT EXISTS",
		"CREATE INDEX class_lang IF NOT EXISTS",
		"CREATE INDEX function_name IF NOT EXISTS",
		"CREATE INDEX class_name IF NOT EXISTS",
		"CREATE INDEX workload_name IF NOT EXISTS",
		"CREATE INDEX workload_instance_workload_id IF NOT EXISTS",
		"CREATE INDEX workload_instance_repo_id IF NOT EXISTS",
		"CREATE INDEX endpoint_repo_id IF NOT EXISTS",
		"CREATE INDEX container_image_digest IF NOT EXISTS",
		"CREATE INDEX container_image_repository_id IF NOT EXISTS",
		"CREATE INDEX cf_resource_name IF NOT EXISTS",
		"CREATE INDEX container_image_tag_observation_ref IF NOT EXISTS",
		"CREATE INDEX package_dependency_package_id IF NOT EXISTS",
		"CREATE INDEX package_dependency_version_id IF NOT EXISTS",
	}
	for _, want := range expected {
		found := false
		for _, stmt := range stmts {
			if strings.Contains(stmt, want) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("SchemaStatements() missing index containing %q", want)
		}
	}
}

func TestSchemaStatementsContainsUIDConstraints(t *testing.T) {
	t.Parallel()

	stmts := SchemaStatements()

	expected := []string{
		"CREATE CONSTRAINT file_uid_unique IF NOT EXISTS FOR (n:File) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT function_uid_unique IF NOT EXISTS FOR (n:Function) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT class_uid_unique IF NOT EXISTS FOR (n:Class) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT variable_uid_unique IF NOT EXISTS FOR (n:Variable) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT typedef_uid_unique IF NOT EXISTS FOR (n:Typedef) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT type_alias_uid_unique IF NOT EXISTS FOR (n:TypeAlias) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT component_uid_unique IF NOT EXISTS FOR (n:Component) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT module_uid_unique IF NOT EXISTS FOR (n:Module) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT impl_block_uid_unique IF NOT EXISTS FOR (n:ImplBlock) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT protocol_uid_unique IF NOT EXISTS FOR (n:Protocol) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT protocol_implementation_uid_unique IF NOT EXISTS FOR (n:ProtocolImplementation) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT k8s_resource_uid_unique IF NOT EXISTS FOR (n:K8sResource) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT container_image_uid_unique IF NOT EXISTS FOR (n:ContainerImage) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT container_image_tag_observation_uid_unique IF NOT EXISTS FOR (n:ContainerImageTagObservation) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT oci_registry_repository_uid_unique IF NOT EXISTS FOR (n:OciRegistryRepository) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT package_uid_unique IF NOT EXISTS FOR (n:Package) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT package_registry_package_uid_unique IF NOT EXISTS FOR (n:PackageRegistryPackage) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT package_version_uid_unique IF NOT EXISTS FOR (n:PackageVersion) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT package_registry_package_version_uid_unique IF NOT EXISTS FOR (n:PackageRegistryPackageVersion) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT shell_command_uid_unique IF NOT EXISTS FOR (n:ShellCommand) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT terraform_resource_uid_unique IF NOT EXISTS FOR (n:TerraformResource) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT terraform_state_resource_uid_unique IF NOT EXISTS FOR (n:TerraformStateResource) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT terraform_module_uid_unique IF NOT EXISTS FOR (n:TerraformModule) REQUIRE n.uid IS UNIQUE",
		"CREATE CONSTRAINT terraform_output_uid_unique IF NOT EXISTS FOR (n:TerraformOutput) REQUIRE n.uid IS UNIQUE",
	}
	for _, want := range expected {
		assertContainsStatement(t, stmts, want)
	}
}

func TestSchemaStatementsContainsFulltextIndexes(t *testing.T) {
	t.Parallel()

	stmts := SchemaStatements()

	found := false
	for _, stmt := range stmts {
		if strings.Contains(stmt, "code_search_index") {
			found = true
			break
		}
	}
	if !found {
		t.Error("SchemaStatements() missing code_search_index fulltext statement")
	}

	found = false
	for _, stmt := range stmts {
		if strings.Contains(stmt, "infra_search_index") {
			found = true
			break
		}
	}
	if !found {
		t.Error("SchemaStatements() missing infra_search_index fulltext statement")
	}
}

func TestEnsureSchemaExecutesAllStatements(t *testing.T) {
	t.Parallel()

	executor := &schemaRecordingExecutor{}
	err := EnsureSchema(context.Background(), executor, nil)
	if err != nil {
		t.Fatalf("EnsureSchema() error = %v, want nil", err)
	}

	expectedCount := len(SchemaStatements())
	if got := len(executor.calls); got != expectedCount {
		t.Fatalf("executor calls = %d, want %d", got, expectedCount)
	}
}

func TestEnsureSchemaRequiresExecutor(t *testing.T) {
	t.Parallel()

	err := EnsureSchema(context.Background(), nil, nil)
	if err == nil {
		t.Fatal("EnsureSchema() error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "executor is required") {
		t.Fatalf("error = %q, want 'executor is required'", err.Error())
	}
}

func TestEnsureSchemaFulltextUsesModernCreateForm(t *testing.T) {
	t.Parallel()

	executor := &schemaRecordingExecutor{
		failOn: func(cypher string) bool {
			return strings.Contains(cypher, "db.index.fulltext.createNodeIndex")
		},
	}

	err := EnsureSchema(context.Background(), executor, nil)
	if err != nil {
		t.Fatalf("EnsureSchema() error = %v, want nil", err)
	}

	var modernCount int
	for _, call := range executor.calls {
		if strings.Contains(call.Cypher, "CREATE FULLTEXT INDEX") {
			modernCount++
		}
	}
	if want := len(schemaFulltextIndexes) + len(neo4jInfraSearchKeyIndexes) + len(neo4jDocumentationWorkItemKeyIndexes); modernCount != want {
		t.Fatalf("fulltext calls = %d, want %d", modernCount, want)
	}
}

func TestEnsureSchemaContinuesOnFailure(t *testing.T) {
	t.Parallel()

	// Executor that fails on every call.
	executor := &schemaRecordingExecutor{
		failOn: func(_ string) bool { return true },
	}

	err := EnsureSchema(context.Background(), executor, nil)
	if err != nil {
		t.Fatalf("EnsureSchema() error = %v, want nil (warnings logged, not returned)", err)
	}

	// Should still attempt all statements.
	if len(executor.calls) == 0 {
		t.Fatal("executor should have been called at least once")
	}
}

func TestLabelToSnake(t *testing.T) {
	t.Parallel()

	tests := []struct {
		input string
		want  string
	}{
		{"Function", "function"},
		{"Class", "class"},
		{"CrossplaneXRD", "crossplane_x_r_d"},
		{"TerraformResource", "terraform_resource"},
		{"K8sResource", "k8s_resource"},
	}

	for _, tt := range tests {
		if got := labelToSnake(tt.input); got != tt.want {
			t.Errorf("labelToSnake(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

type schemaRecordingExecutor struct {
	calls   []sdkgraph.CypherStatement
	failErr error
	failOn  func(string) bool
}

func (r *schemaRecordingExecutor) ExecuteCypher(_ context.Context, stmt sdkgraph.CypherStatement) error {
	r.calls = append(r.calls, stmt)
	if r.failOn != nil && r.failOn(stmt.Cypher) {
		if r.failErr != nil {
			return r.failErr
		}
		return errors.New("simulated schema error")
	}
	return nil
}

func assertContainsStatement(t *testing.T, stmts []string, want string) {
	t.Helper()

	for _, stmt := range stmts {
		if stmt == want {
			return
		}
	}
	t.Fatalf("statements missing %q", want)
}

func assertNoStatementContains(t *testing.T, stmts []string, disallowed string) {
	t.Helper()

	for _, stmt := range stmts {
		if strings.Contains(stmt, disallowed) {
			t.Fatalf("statement %q contains disallowed fragment %q", stmt, disallowed)
		}
	}
}

func TestEnsureSchemaReturnsContextDeadline(t *testing.T) {
	t.Parallel()

	executor := &schemaRecordingExecutor{
		failErr: context.DeadlineExceeded,
		failOn:  func(_ string) bool { return true },
	}

	err := EnsureSchema(context.Background(), executor, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("EnsureSchema() error = %v, want context deadline exceeded", err)
	}
	if len(executor.calls) != 1 {
		t.Fatalf("executor calls = %d, want fail-fast after first deadline", len(executor.calls))
	}
}

func TestEnsureSchemaWithBackendStrictReturnsStatementFailures(t *testing.T) {
	t.Parallel()

	executor := &schemaRecordingExecutor{
		failOn: func(_ string) bool { return true },
	}

	err := EnsureSchemaWithBackendStrict(context.Background(), executor, nil, SchemaBackendNeo4j)
	if err == nil {
		t.Fatal("EnsureSchemaWithBackendStrict() error = nil, want failed statement error")
	}
	if !strings.Contains(err.Error(), "graph schema completed with") {
		t.Fatalf("EnsureSchemaWithBackendStrict() error = %q, want failed statement count", err.Error())
	}
	if len(executor.calls) == 0 {
		t.Fatal("executor should have been called at least once")
	}
}

// TestSchemaStatementTotalMatchesEmittedStatements pins the three emission
// sites together: the statement list, the executor loop, and the progress
// total must agree, or statement_index would exceed statement_total in the
// operator logs. It runs per backend because each dialect gates different
// statement groups.
func TestSchemaStatementTotalMatchesEmittedStatements(t *testing.T) {
	t.Parallel()

	for _, backend := range []SchemaBackend{SchemaBackendNeo4j} {
		dialect, err := schemaDialectForBackend(backend)
		if err != nil {
			t.Fatalf("schemaDialectForBackend(%q) error = %v", backend, err)
		}
		stmts, err := SchemaStatementsForBackend(backend)
		if err != nil {
			t.Fatalf("SchemaStatementsForBackend(%q) error = %v", backend, err)
		}
		if got, want := schemaStatementTotal(dialect), len(stmts); got != want {
			t.Fatalf("%s schemaStatementTotal() = %d, want emitted %d", backend, got, want)
		}
	}
}

func TestEnsureSchemaLogsStatementProgress(t *testing.T) {
	t.Parallel()

	var output strings.Builder
	logger := slog.New(slog.NewTextHandler(io.Writer(&output), nil))
	executor := &schemaRecordingExecutor{}

	err := EnsureSchemaWithBackend(context.Background(), executor, logger, SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("EnsureSchemaWithBackend() error = %v, want nil", err)
	}

	logs := output.String()
	for _, want := range []string{
		"graph schema statement applying",
		"graph schema statement applied",
		"statement_index=1",
		"statement_total=",
		"graph_backend=neo4j",
		"schema_statement=",
	} {
		if !strings.Contains(logs, want) {
			t.Fatalf("schema logs missing %q:\n%s", want, logs)
		}
	}
}

func TestEnsureSchemaStatementTotalIncludesFulltextFallback(t *testing.T) {
	t.Parallel()

	var output strings.Builder
	logger := slog.New(slog.NewTextHandler(io.Writer(&output), nil))
	executor := &schemaRecordingExecutor{
		failOn: func(cypher string) bool {
			return strings.Contains(cypher, "db.index.fulltext.createNodeIndex")
		},
	}

	err := EnsureSchema(context.Background(), executor, logger)
	if err != nil {
		t.Fatalf("EnsureSchema() error = %v, want nil", err)
	}

	logs := output.String()
	progressPattern := regexp.MustCompile(`statement_index=([0-9]+).*statement_total=([0-9]+)`)
	matches := progressPattern.FindAllStringSubmatch(logs, -1)
	if len(matches) == 0 {
		t.Fatalf("schema logs missing statement progress:\n%s", logs)
	}
	for _, match := range matches {
		index, err := strconv.Atoi(match[1])
		if err != nil {
			t.Fatalf("parse statement_index %q: %v", match[1], err)
		}
		total, err := strconv.Atoi(match[2])
		if err != nil {
			t.Fatalf("parse statement_total %q: %v", match[2], err)
		}
		if index > total {
			t.Fatalf("statement progress exceeded total: index=%d total=%d\n%s", index, total, logs)
		}
	}
}

// TestSchemaIndexKeysCoverEveryIndexStatement is the guard against #7058
// coming back: every property index and uniqueness constraint the schema
// creates, on either backend, must appear in the key map the write-side
// oversized-key guard reads. A new DDL shape the parser cannot read fails
// here instead of leaving that index unguarded.
func TestSchemaIndexKeysCoverEveryIndexStatement(t *testing.T) {
	t.Parallel()

	keys, err := SchemaIndexKeys()
	if err != nil {
		t.Fatalf("SchemaIndexKeys() error = %v", err)
	}
	byName := make(map[string]IndexKey, len(keys))
	for _, k := range keys {
		byName[k.Name] = k
	}

	for _, backend := range []SchemaBackend{SchemaBackendNeo4j} {
		stmts, err := SchemaStatementsForBackend(backend)
		if err != nil {
			t.Fatalf("SchemaStatementsForBackend(%s) error = %v", backend, err)
		}
		for _, stmt := range stmts {
			if isFulltextSchemaStatement(stmt) {
				continue
			}
			// DROP statements retire an older object (#7095, #11535); they
			// create no key to bound, mirroring the SchemaIndexKeys skip.
			if strings.HasPrefix(stmt, "DROP ") {
				continue
			}
			name := strings.Fields(stmt)[2]
			if _, ok := byName[name]; !ok {
				t.Errorf("schema statement %q has no entry in SchemaIndexKeys", stmt)
			}
		}
	}
	// Composite constraints are dropped from the NornicDB dialect but still
	// bind on Neo4j, so every raw constraint must be present too.
	for _, stmt := range schemaConstraints {
		if _, ok := byName[strings.Fields(stmt)[2]]; !ok {
			t.Errorf("constraint %q has no entry in SchemaIndexKeys", stmt)
		}
	}
}

func TestSchemaIndexKeysParsesCompositeAndSingleShapes(t *testing.T) {
	t.Parallel()

	byLabel := SchemaIndexKeysByLabel()
	cases := []struct {
		label string
		want  []string
	}{
		{label: "Function", want: []string{"name", "path", "line_number"}},
		{label: "K8sResource", want: []string{"name", "kind", "path", "line_number"}},
		{label: "TerraformModule", want: []string{"name", "path"}},
		{label: "TerraformModule", want: []string{"repo_id", "name"}},
		{label: "TerraformStateResource", want: []string{"address"}},
		{label: "Struct", want: []string{"name", "path", "line_number"}},
		{label: "Module", want: []string{"name"}},
		{label: "File", want: []string{"path"}},
		{label: "Function", want: []string{"uid"}},
	}
	for _, tc := range cases {
		found := false
		for _, props := range byLabel[tc.label] {
			if reflect.DeepEqual(props, tc.want) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("SchemaIndexKeysByLabel()[%q] = %v, want an entry %v", tc.label, byLabel[tc.label], tc.want)
		}
	}
}

func TestSchemaIndexKeysParsesRelationshipIndexes(t *testing.T) {
	t.Parallel()

	keys, err := SchemaIndexKeys()
	if err != nil {
		t.Fatalf("SchemaIndexKeys() error = %v", err)
	}
	byName := make(map[string]IndexKey, len(keys))
	for _, k := range keys {
		byName[k.Name] = k
	}
	byLabel := SchemaIndexKeysByLabel()
	wantRels := []struct {
		name    string
		relType string
	}{
		{"secrets_iam_uses_service_account_scope_id", "SECRETS_IAM_USES_SERVICE_ACCOUNT"},
		{"secrets_iam_assumes_iam_role_scope_id", "SECRETS_IAM_ASSUMES_IAM_ROLE"},
		{"secrets_iam_authenticates_to_vault_role_scope_id", "SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE"},
		{"secrets_iam_uses_vault_policy_scope_id", "SECRETS_IAM_USES_VAULT_POLICY"},
		{"secrets_iam_grants_secret_read_scope_id", "SECRETS_IAM_GRANTS_SECRET_READ"},
	}
	for _, tc := range wantRels {
		k, ok := byName[tc.name]
		if !ok {
			t.Fatalf("SchemaIndexKeys() missing relationship index %q", tc.name)
		}
		if !k.IsRelationship || k.Label != tc.relType || !reflect.DeepEqual(k.Properties, []string{"scope_id"}) {
			t.Errorf("IndexKey[%q] = %+v, want IsRelationship=true Label=%q Properties=[scope_id]", tc.name, k, tc.relType)
		}
		if _, leaked := byLabel[tc.relType]; leaked {
			t.Errorf("SchemaIndexKeysByLabel() leaked relationship type %q into node-label map", tc.relType)
		}
	}
}

func TestParseSchemaIndexKeyRejectsUnknownShape(t *testing.T) {
	t.Parallel()

	if _, err := parseSchemaIndexKey("CREATE INDEX odd IF NOT EXISTS FOR (a)-[r:R]->(b) ON (r.x)"); err == nil {
		t.Fatal("parseSchemaIndexKey(directed relationship pattern) error = nil, want an error so the shape is not silently unguarded")
	}
}

// TestSchemaStatementsForBackendUsesModernFulltextFormOnNeo4j pins #7675:
// Neo4j removed db.index.fulltext.createNodeIndex in 5.0, so the Neo4j
// statement list must carry the CREATE FULLTEXT INDEX form that actually
// runs, never the removed procedure.
func TestSchemaStatementsForBackendUsesModernFulltextFormOnNeo4j(t *testing.T) {
	t.Parallel()

	stmts, err := SchemaStatementsForBackend(SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend(neo4j) error = %v", err)
	}
	joined := strings.Join(stmts, "\n")
	for _, want := range []string{
		"CREATE FULLTEXT INDEX code_search_index",
		"CREATE FULLTEXT INDEX infra_search_index",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("Neo4j statement list missing %q", want)
		}
	}
	if strings.Contains(joined, "db.index.fulltext.createNodeIndex") {
		t.Errorf("Neo4j statement list still carries the removed procedure form")
	}
}

// TestEnsureSchemaNeverAttemptsTheRemovedProcedureOnNeo4j proves the #7675
// execution half: a Neo4j schema apply attempts only the modern form, so a
// clean backend sees no ProcedureNotFound failure and no fallback attempt.
func TestEnsureSchemaNeverAttemptsTheRemovedProcedureOnNeo4j(t *testing.T) {
	t.Parallel()

	executor := &schemaRecordingExecutor{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := EnsureSchemaWithBackend(context.Background(), executor, logger, SchemaBackendNeo4j); err != nil {
		t.Fatalf("EnsureSchemaWithBackend(neo4j) error = %v", err)
	}
	for _, stmt := range executor.calls {
		if strings.Contains(stmt.Cypher, "db.index.fulltext.createNodeIndex") {
			t.Fatalf("Neo4j apply attempted the removed procedure: %s", stmt.Cypher)
		}
	}
	var modern int
	for _, stmt := range executor.calls {
		if strings.Contains(stmt.Cypher, "CREATE FULLTEXT INDEX") {
			modern++
		}
	}
	if want := len(schemaFulltextIndexes) + len(neo4jInfraSearchKeyIndexes) + len(neo4jDocumentationWorkItemKeyIndexes); modern != want {
		t.Fatalf("Neo4j apply attempted %d modern full-text forms, want %d", modern, want)
	}
}

// unconstrainedUIDIndexStatements are the #7057 uid indexes on the uid-keyed
// labels that carry no uid constraint. DocumentationSection left this list in
// #12263 when it gained a uid uniqueness constraint. Their uids reach API callers
// as relationship neighbour ids, and the Neo4j entity-id anchor seeks them
// through these indexes instead of scanning every node.
var unconstrainedUIDIndexStatements = []string{
	"CREATE INDEX rationale_uid IF NOT EXISTS FOR (r:Rationale) ON (r.uid)",
}

func TestSchemaUnconstrainedUIDIndexesPresentOnNeo4j(t *testing.T) {
	t.Parallel()

	neo4j, err := SchemaStatementsForBackend(SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend(neo4j) error = %v", err)
	}
	for _, stmt := range unconstrainedUIDIndexStatements {
		if !slices.Contains(neo4j, stmt) {
			t.Errorf("neo4j schema missing %q", stmt)
		}
	}
}

func TestEnsureSchemaAppliesUnconstrainedUIDIndexesOnNeo4j(t *testing.T) {
	t.Parallel()

	executor := &schemaRecordingExecutor{}
	if err := EnsureSchemaWithBackend(context.Background(), executor, nil, SchemaBackendNeo4j); err != nil {
		t.Fatalf("EnsureSchemaWithBackend(neo4j) error = %v", err)
	}
	executed := make([]string, 0, len(executor.calls))
	for _, call := range executor.calls {
		executed = append(executed, call.Cypher)
	}
	for _, stmt := range unconstrainedUIDIndexStatements {
		if !slices.Contains(executed, stmt) {
			t.Errorf("neo4j did not execute %q", stmt)
		}
	}
	want, err := SchemaStatementsForBackend(SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend(neo4j) error = %v", err)
	}
	for _, stmt := range want {
		if !slices.Contains(executed, stmt) {
			t.Errorf("neo4j: EnsureSchema never executed listed statement %q", stmt)
		}
	}
}

// TestIsNeo4jRetiredConstraintMatchesKeywordCase is the #7100 review
// follow-up: Cypher keywords are case-insensitive, so a differently-cased
// CREATE CONSTRAINT statement naming a retired constraint must still be
// recognized as retired, matching the sibling adoption parser in
// cmd/bootstrap-data-plane, which uses strings.EqualFold for its keywords.
func TestIsNeo4jRetiredConstraintMatchesKeywordCase(t *testing.T) {
	t.Parallel()

	for _, statement := range []string{
		"CREATE CONSTRAINT tf_module_unique IF NOT EXISTS FOR (m:TerraformModule) REQUIRE (m.name, m.path) IS UNIQUE",
		"create constraint tf_module_unique if not exists for (m:TerraformModule) require (m.name, m.path) is unique",
		"Create Constraint helm_values_unique IF NOT EXISTS FOR (hv:HelmValues) REQUIRE hv.path IS UNIQUE",
	} {
		if !isNeo4jRetiredConstraint(statement) {
			t.Errorf("isNeo4jRetiredConstraint(%q) = false, want true", statement)
		}
	}
	if isNeo4jRetiredConstraint("CREATE CONSTRAINT some_other_unique IF NOT EXISTS FOR (n:Foo) REQUIRE n.uid IS UNIQUE") {
		t.Errorf("isNeo4jRetiredConstraint(other constraint) = true, want false")
	}
}

// TestSchemaStatementsIncludeRetirementRetractLookupIndexes pins the two
// indexes the #8659 graph retraction seeks: file_repo_id backs the G5f
// repo-anchored File retract, and parameter_path backs the G5p root-prefix
// Parameter retract.
func TestSchemaStatementsIncludeRetirementRetractLookupIndexes(t *testing.T) {
	t.Parallel()

	neo4jStmts, err := SchemaStatementsForBackend(SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend(neo4j) error = %v, want nil", err)
	}
	assertContainsStatement(t, neo4jStmts,
		"CREATE INDEX file_repo_id IF NOT EXISTS FOR (f:File) ON (f.repo_id)")
	assertContainsStatement(t, neo4jStmts,
		"CREATE INDEX parameter_path IF NOT EXISTS FOR (p:Parameter) ON (p.path)")
}

func TestSchemaStatementsIncludeInheritanceRetractLookupIndexes(t *testing.T) {
	t.Parallel()

	stmts, err := SchemaStatementsForBackend(SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend(%q) error = %v, want nil", SchemaBackendNeo4j, err)
	}

	expected := []string{
		"CREATE INDEX function_repo_id IF NOT EXISTS FOR (f:Function) ON (f.repo_id)",
		"CREATE INDEX function_path IF NOT EXISTS FOR (f:Function) ON (f.path)",
		"CREATE INDEX class_repo_id IF NOT EXISTS FOR (c:Class) ON (c.repo_id)",
		"CREATE INDEX class_path IF NOT EXISTS FOR (c:Class) ON (c.path)",
		"CREATE INDEX interface_repo_id IF NOT EXISTS FOR (i:Interface) ON (i.repo_id)",
		"CREATE INDEX interface_path IF NOT EXISTS FOR (i:Interface) ON (i.path)",
		"CREATE INDEX trait_repo_id IF NOT EXISTS FOR (t:Trait) ON (t.repo_id)",
		"CREATE INDEX trait_path IF NOT EXISTS FOR (t:Trait) ON (t.path)",
		"CREATE INDEX struct_repo_id IF NOT EXISTS FOR (s:Struct) ON (s.repo_id)",
		"CREATE INDEX struct_path IF NOT EXISTS FOR (s:Struct) ON (s.path)",
		"CREATE INDEX enum_repo_id IF NOT EXISTS FOR (e:Enum) ON (e.repo_id)",
		"CREATE INDEX enum_path IF NOT EXISTS FOR (e:Enum) ON (e.path)",
		"CREATE INDEX protocol_repo_id IF NOT EXISTS FOR (p:Protocol) ON (p.repo_id)",
		"CREATE INDEX protocol_path IF NOT EXISTS FOR (p:Protocol) ON (p.path)",
	}
	for _, want := range expected {
		assertContainsStatement(t, stmts, want)
	}
}

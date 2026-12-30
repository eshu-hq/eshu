// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	sdkgraph "github.com/eshu-hq/eshu-sdk/runtimecontract/graph"
)

func TestSchemaStatementsContainsKubernetesNamespaceSchema(t *testing.T) {
	t.Parallel()

	stmts := SchemaStatements()

	expected := []string{
		"CREATE CONSTRAINT kubernetes_namespace_uid_unique IF NOT EXISTS FOR (n:KubernetesNamespace) REQUIRE n.uid IS UNIQUE",
		"CREATE INDEX kubernetes_namespace_cluster_id IF NOT EXISTS FOR (n:KubernetesNamespace) ON (n.cluster_id)",
		"CREATE INDEX kubernetes_namespace_namespace IF NOT EXISTS FOR (n:KubernetesNamespace) ON (n.namespace)",
	}
	for _, want := range expected {
		assertContainsStatement(t, stmts, want)
	}
}

// kubernetesTopologySchemaLabels are the #12231 live topology labels, keyed by
// the read-index name prefix their cluster_id index uses.
var kubernetesTopologySchemaLabels = map[string]string{
	"KubernetesService":            "kubernetes_service",
	"KubernetesIngress":            "kubernetes_ingress",
	"KubernetesNode":               "kubernetes_node",
	"KubernetesPVC":                "kubernetes_pvc",
	"KubernetesSecret":             "kubernetes_secret",
	"KubernetesExternalSecret":     "kubernetes_external_secret",
	"KubernetesGatewayRoute":       "kubernetes_gateway_route",
	"KubernetesGitOpsApplication":  "kubernetes_gitops_application",
	"KubernetesCrossplaneResource": "kubernetes_crossplane_resource",
}

func TestSchemaStatementsContainsKubernetesTopologySchema(t *testing.T) {
	t.Parallel()

	stmts := SchemaStatements()
	for label, prefix := range kubernetesTopologySchemaLabels {
		assertContainsStatement(t, stmts, fmt.Sprintf(
			"CREATE CONSTRAINT %s_uid_unique IF NOT EXISTS FOR (n:%s) REQUIRE n.uid IS UNIQUE", labelToSnake(label), label))
		assertContainsStatement(t, stmts, fmt.Sprintf(
			"CREATE INDEX %s_cluster_id IF NOT EXISTS FOR (n:%s) ON (n.cluster_id)", prefix, label))
	}
}

func TestSchemaStatementsContainsKubernetesWorkloadSchema(t *testing.T) {
	t.Parallel()

	stmts := SchemaStatements()

	expected := []string{
		"CREATE CONSTRAINT kubernetes_workload_uid_unique IF NOT EXISTS FOR (n:KubernetesWorkload) REQUIRE n.uid IS UNIQUE",
		"CREATE INDEX kubernetes_workload_cluster_id IF NOT EXISTS FOR (w:KubernetesWorkload) ON (w.cluster_id)",
		"CREATE INDEX kubernetes_workload_namespace IF NOT EXISTS FOR (w:KubernetesWorkload) ON (w.namespace)",
	}
	for _, want := range expected {
		assertContainsStatement(t, stmts, want)
	}
}

// TestSchemaIndexesMixedWriterEvidenceSource pins the two indexes the infra
// resource aggregate read (#6793) relies on: the graph reads only the Terraform
// state projector's TerraformModule and TerraformOutput nodes, through
// `WHERE n.evidence_source = $graph_writer_evidence_source`, and that predicate
// must be an index seek, not a label scan.
func TestSchemaIndexesMixedWriterEvidenceSource(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"CREATE INDEX tf_module_evidence_source IF NOT EXISTS FOR (m:TerraformModule) ON (m.evidence_source)",
		"CREATE INDEX tf_module_repo_name IF NOT EXISTS FOR (m:TerraformModule) ON (m.repo_id, m.name)",
		"CREATE INDEX tf_output_evidence_source IF NOT EXISTS FOR (o:TerraformOutput) ON (o.evidence_source)",
	} {
		if !slices.Contains(schemaPerformanceIndexes, want) {
			t.Fatalf("schemaPerformanceIndexes missing %q", want)
		}
	}
}

// infraSearchKeyIndexStatement is the exact #7245 DDL the ruling fixed: one
// keyword FULLTEXT index over the key and the string overflow flag of the 27
// infra search labels, strongly consistent.
const infraSearchKeyIndexStatement = "CREATE FULLTEXT INDEX infra_search_key_ft IF NOT EXISTS " +
	"FOR (n:CloudResource|K8sResource|KustomizeOverlay|TerraformResource|TerraformStateResource|" +
	"TerraformModule|TerraformVariable|TerraformOutput|TerraformDataSource|TerraformProvider|" +
	"TerraformLocal|TerraformBackend|TerraformImport|TerraformMovedBlock|TerraformRemovedBlock|" +
	"TerraformCheck|TerraformLockProvider|TerraformBlock|TerragruntConfig|TerragruntDependency|" +
	"CloudFormationResource|ArgoCDApplication|ArgoCDApplicationSet|CrossplaneXRD|" +
	"CrossplaneComposition|HelmChart|HelmValues) " +
	"ON EACH [n.infra_search_key, n.infra_search_ovf] " +
	"OPTIONS {indexConfig: {`fulltext.analyzer`: 'keyword', `fulltext.eventually_consistent`: false}}"

// TestSchemaInfraSearchKeyIndexIsEmittedOnNeo4j pins the #7245 DDL: Neo4j lists
// and executes exactly the one FULLTEXT statement.
func TestSchemaInfraSearchKeyIndexIsEmittedOnNeo4j(t *testing.T) {
	t.Parallel()

	if got := len(InfraSearchKeyLabels()); got != 27 {
		t.Fatalf("InfraSearchKeyLabels() has %d labels, want 27", got)
	}
	listed, err := SchemaStatementsForBackend(SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("SchemaStatementsForBackend(neo4j) error = %v", err)
	}
	executor := &schemaRecordingExecutor{}
	if err := EnsureSchemaWithBackend(context.Background(), executor, nil, SchemaBackendNeo4j); err != nil {
		t.Fatalf("EnsureSchemaWithBackend(neo4j) error = %v", err)
	}
	executed := make([]string, 0, len(executor.calls))
	for _, call := range executor.calls {
		executed = append(executed, call.Cypher)
	}
	for name, stmts := range map[string][]string{"listed": listed, "executed": executed} {
		mentions := 0
		for _, stmt := range stmts {
			if strings.Contains(stmt, InfraSearchKeyProperty) || strings.Contains(stmt, InfraSearchOverflowProperty) {
				mentions++
				if stmt != infraSearchKeyIndexStatement {
					t.Errorf("%s statement = %q, want the ruled FULLTEXT DDL", name, stmt)
				}
			}
		}
		if mentions != 1 {
			t.Errorf("%s %d infra search key statements, want 1", name, mentions)
		}
	}
	if slices.ContainsFunc(schemaFulltextIndexes, func(stmt string) bool {
		return strings.Contains(stmt, InfraSearchKeyProperty)
	}) {
		t.Fatal("the infra search key index should remain in neo4jInfraSearchKeyIndexes, not schemaFulltextIndexes")
	}
}

// TestSchemaIndexKeysExcludeInfraSearchKeyIndex proves the RANGE key guard
// never measures the key or the flag: the FULLTEXT index tolerates the
// 32,000-byte keys the clause stores, and if the guard read it as a RANGE key
// it would drop every node whose key passes MaxIndexKeyBytes.
func TestSchemaIndexKeysExcludeInfraSearchKeyIndex(t *testing.T) {
	t.Parallel()

	keys, err := SchemaIndexKeys()
	if err != nil {
		t.Fatalf("SchemaIndexKeys() error = %v", err)
	}
	for _, key := range keys {
		if slices.Contains(key.Properties, InfraSearchKeyProperty) || slices.Contains(key.Properties, InfraSearchOverflowProperty) {
			t.Errorf("SchemaIndexKeys() includes %+v; the infra search key index must be excluded from the RANGE guard", key)
		}
	}
	if !isFulltextSchemaStatement(infraSearchKeyIndexStatement) {
		t.Fatal("isFulltextSchemaStatement(infra search key DDL) = false, want true")
	}
}

// TestGuardIndexKeyWritesKeepsOversizedInfraSearchKey is the behavioral half
// of the exclusion: a 40,000-byte value written to infra_search_key on an
// infra label is not a RANGE key, so the guard keeps the row. (The writer
// clause, not this guard, keeps the key under the term limit.)
func TestGuardIndexKeyWritesKeepsOversizedInfraSearchKey(t *testing.T) {
	t.Parallel()

	cypher := "UNWIND $rows AS row\nMERGE (n:CloudResource {uid: row.uid})\nSET n.infra_search_key = row.k"
	rows := []map[string]any{{"uid": "u1", "k": strings.Repeat("k", 40000)}}
	out, dropped, skip := GuardIndexKeyWrites(cypher, map[string]any{"rows": rows})
	if skip || len(dropped) != 0 {
		t.Fatalf("GuardIndexKeyWrites dropped %+v skip=%v; infra_search_key is not a RANGE key", dropped, skip)
	}
	if got := out["rows"].([]map[string]any); len(got) != 1 {
		t.Fatalf("kept rows = %d, want 1", len(got))
	}
}

// TestIsInfraSearchKeyLabel covers membership, a non-member, and copy
// semantics.
func TestIsInfraSearchKeyLabel(t *testing.T) {
	t.Parallel()

	if !IsInfraSearchKeyLabel("TerraformVariable") {
		t.Fatal("IsInfraSearchKeyLabel(TerraformVariable) = false, want true")
	}
	if IsInfraSearchKeyLabel("Function") {
		t.Fatal("IsInfraSearchKeyLabel(Function) = true, want false")
	}
	labels := InfraSearchKeyLabels()
	labels[0] = "Mutated"
	if InfraSearchKeyLabels()[0] == "Mutated" {
		t.Fatal("InfraSearchKeyLabels() returned the shared slice; want a copy")
	}
}

// TestInfraSearchKeyMatchesSDK pins the core schema_infra_search_key.go
// constants, label list (exact order and values), and label membership
// predicate to github.com/eshu-hq/eshu-sdk/runtimecontract/graph so core and
// SDK cannot drift while schema_infra_search_key.go stays byte-identical to
// the frozen graph schema (eshu-sdk#143 AC3).
func TestInfraSearchKeyMatchesSDK(t *testing.T) {
	t.Parallel()

	stringConsts := []struct {
		name string
		got  string
		want string
	}{
		{"InfraSearchKeyIndexName", InfraSearchKeyIndexName, sdkgraph.InfraSearchKeyIndexName},
		{"InfraSearchKeyProperty", InfraSearchKeyProperty, sdkgraph.InfraSearchKeyProperty},
		{"InfraSearchOverflowNo", InfraSearchOverflowNo, sdkgraph.InfraSearchOverflowNo},
		{"InfraSearchOverflowProperty", InfraSearchOverflowProperty, sdkgraph.InfraSearchOverflowProperty},
		{"InfraSearchOverflowYes", InfraSearchOverflowYes, sdkgraph.InfraSearchOverflowYes},
	}
	for _, tc := range stringConsts {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want SDK %q", tc.name, tc.got, tc.want)
		}
	}
	if InfraSearchKeyMaxChars != sdkgraph.InfraSearchKeyMaxChars {
		t.Errorf("InfraSearchKeyMaxChars = %d, want SDK %d", InfraSearchKeyMaxChars, sdkgraph.InfraSearchKeyMaxChars)
	}

	gotLabels := InfraSearchKeyLabels()
	wantLabels := sdkgraph.InfraSearchKeyLabels()
	if !slices.Equal(gotLabels, wantLabels) {
		t.Fatalf("InfraSearchKeyLabels() = %v, want SDK %v", gotLabels, wantLabels)
	}

	for _, label := range gotLabels {
		got := IsInfraSearchKeyLabel(label)
		want := sdkgraph.IsInfraSearchKeyLabel(label)
		if !got || got != want {
			t.Errorf("IsInfraSearchKeyLabel(%q) = %v, want true (SDK=%v)", label, got, want)
		}
	}

	for _, label := range []string{"", "Function", "Repository", "cloudresource", "CloudResource ", "UnknownLabel"} {
		got := IsInfraSearchKeyLabel(label)
		want := sdkgraph.IsInfraSearchKeyLabel(label)
		if got || got != want {
			t.Errorf("IsInfraSearchKeyLabel(%q) = %v, want false (SDK=%v)", label, got, want)
		}
	}
}

// TestSchemaPerformanceIndexesCoverTerraformStateResource proves the #5443
// P1 review finding's fix: TerraformStateResource joined every query path
// TerraformResource's property indexes back (infra_resource_aggregates.go's
// per-label aggregate branches, entity_map_resolver.go's terraform candidate
// lookups) with the SAME filter clauses TerraformResource's six sibling
// indexes serve, but only received a uid uniqueness constraint
// (uidConstraintLabels), leaving those TerraformStateResource query branches
// as unindexed full-label scans. resource_type, name, and address are the
// three TerraformResource-sibling properties actually written onto a
// TerraformStateResource node
// (TerraformStateResourceUpsertCypher in
// internal/storage/cypher/canonical/terraform/writer.go) --
// provider/environment/resource_service/resource_category are config-only
// concepts no TerraformStateResource node ever carries. address also backs
// entity_map_resolver.go's higher-priority (rank 3, ahead of the name
// lookup at rank 5) TerraformStateResource candidate query, and is the ONLY
// TerraformStateResource lookup in entityMapGenericResolverQueries' fallback
// besides uid.
func TestSchemaPerformanceIndexesCoverTerraformStateResource(t *testing.T) {
	t.Parallel()

	want := []string{
		"CREATE INDEX tf_state_resource_type IF NOT EXISTS FOR (r:TerraformStateResource) ON (r.resource_type)",
		"CREATE INDEX tf_state_resource_name IF NOT EXISTS FOR (r:TerraformStateResource) ON (r.name)",
		"CREATE INDEX tf_state_resource_address IF NOT EXISTS FOR (r:TerraformStateResource) ON (r.address)",
	}
	for _, stmt := range want {
		found := false
		for _, candidate := range schemaPerformanceIndexes {
			if candidate == stmt {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("schemaPerformanceIndexes missing %q", stmt)
		}
	}
}

// TestSchemaFulltextInfraSearchIndexIncludesTerraformStateResource proves the
// #5443 P1 review finding's fix: TerraformStateResource is in allInfraLabels
// (internal/query/infra.go) and infraCategoryLabels["terraform"], but the
// infra_search_index fulltext label set omitted it entirely -- fulltext infra
// searches silently missed every state-observed Terraform resource. Both the
// procedure-based primary form and the CREATE FULLTEXT INDEX fallback must
// carry the label, since EnsureSchema falls back to the second form when the
// first is unsupported (schema.go), and a label present in only one form
// would silently vanish from search on whichever backend takes that path.
func TestSchemaFulltextInfraSearchIndexIncludesTerraformStateResource(t *testing.T) {
	t.Parallel()

	var infraIndex string
	for _, stmt := range schemaFulltextIndexes {
		if strings.Contains(stmt, "infra_search_index") {
			infraIndex = stmt
			break
		}
	}
	if infraIndex == "" {
		t.Fatal("schemaFulltextIndexes has no infra_search_index entry")
	}
	if !strings.Contains(infraIndex, "TerraformStateResource") {
		t.Errorf("infra_search_index missing TerraformStateResource: %s", infraIndex)
	}
}

// TestSchemaIndexesIncludeWorkloadInstanceEvidenceSource pins the
// workload_instance_evidence_source secondary index (#12221) so
// FindRetractCandidateInstanceIDs anchors on an index seek of provenance-owned
// WorkloadInstance nodes instead of scanning the full WorkloadInstance label.
func TestSchemaIndexesIncludeWorkloadInstanceEvidenceSource(t *testing.T) {
	t.Parallel()

	const want = "CREATE INDEX workload_instance_evidence_source IF NOT EXISTS FOR (i:WorkloadInstance) ON (i.evidence_source)"

	if !slices.Contains(SchemaStatements(), want) {
		t.Fatalf("SchemaStatements() missing %q", want)
	}
	for _, backend := range []SchemaBackend{SchemaBackendNeo4j} {
		stmts, err := SchemaStatementsForBackend(backend)
		if err != nil {
			t.Fatalf("SchemaStatementsForBackend(%q) error = %v, want nil", backend, err)
		}
		if !slices.Contains(stmts, want) {
			t.Fatalf("SchemaStatementsForBackend(%q) missing %q", backend, want)
		}
	}

	byLabel := SchemaIndexKeysByLabel()
	found := false
	for _, props := range byLabel["WorkloadInstance"] {
		if reflect.DeepEqual(props, []string{"evidence_source"}) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("SchemaIndexKeysByLabel()[%q] = %v, want [evidence_source] entry", "WorkloadInstance", byLabel["WorkloadInstance"])
	}
}

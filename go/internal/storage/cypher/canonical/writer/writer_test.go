// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"errors"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/tfstate"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
)

// mockExecutor records all Execute() calls in order for assertion.
type mockExecutor struct {
	calls []sourcecypher.Statement
	err   error // optional error to return
}

func (m *mockExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	m.calls = append(m.calls, stmt)
	return m.err
}

type selectiveErrorExecutor struct {
	calls []sourcecypher.Statement
	match func(sourcecypher.Statement) bool
	err   error
}

func (m *selectiveErrorExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	m.calls = append(m.calls, stmt)
	if m.match != nil && m.match(stmt) {
		return m.err
	}
	return nil
}

// mockGroupExecutor implements both sourcecypher.Executor and sourcecypher.GroupExecutor for testing
// the atomic canonical write path.
type mockGroupExecutor struct {
	executeCalls []sourcecypher.Statement // calls via Execute()
	groupCalls   int                      // number of ExecuteGroup() invocations
	groupStmts   []sourcecypher.Statement // statements from the last ExecuteGroup() call
	groupErr     error                    // error to return from ExecuteGroup()
}

func (m *mockGroupExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	m.executeCalls = append(m.executeCalls, stmt)
	return nil
}

func (m *mockGroupExecutor) ExecuteGroup(_ context.Context, stmts []sourcecypher.Statement) error {
	m.groupCalls++
	m.groupStmts = stmts
	return m.groupErr
}

type mockPhaseGroupExecutor struct {
	executeCalls    []sourcecypher.Statement
	phaseGroupCalls int
	phaseGroups     [][]sourcecypher.Statement
	phaseGroupErr   error
}

func (m *mockPhaseGroupExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	m.executeCalls = append(m.executeCalls, stmt)
	return nil
}

func (m *mockPhaseGroupExecutor) ExecutePhaseGroup(_ context.Context, stmts []sourcecypher.Statement) error {
	m.phaseGroupCalls++
	cloned := append([]sourcecypher.Statement(nil), stmts...)
	m.phaseGroups = append(m.phaseGroups, cloned)
	return m.phaseGroupErr
}

func TestCanonicalNodeWriterWritePhaseOrder(t *testing.T) {
	t.Parallel()

	exec := &mockExecutor{}
	writer := NewCanonicalNodeWriter(exec, 500, nil)

	mat := phaseOrderMaterialization()

	err := writer.Write(context.Background(), mat)
	if err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	if len(exec.calls) == 0 {
		t.Fatal("expected executor calls, got 0")
	}

	// Verify strict phase order, including post-entity stale cleanup.
	// Find the phase boundaries by inspecting operation types and cypher content.
	phaseOrder := []string{}
	for _, call := range exec.calls {
		switch call.Operation {
		case sourcecypher.OperationCanonicalRetract:
			phase, _ := call.Parameters[sourcecypher.StatementMetadataPhaseKey].(string)
			if phase == "repository_cleanup" {
				if len(phaseOrder) == 0 || phaseOrder[len(phaseOrder)-1] != "repository_cleanup" {
					phaseOrder = append(phaseOrder, "repository_cleanup")
				}
			} else if phase == "entity_retract" {
				if len(phaseOrder) == 0 || phaseOrder[len(phaseOrder)-1] != "entity_retract" {
					phaseOrder = append(phaseOrder, "entity_retract")
				}
			} else if phase == tfstate.PhaseCanonicalTerraformState {
				// #5443: the tfstate migration/retract statements share the
				// "terraform_state" phase with the upsert statements below
				// (buildTerraformStateStatements) and run unconditionally
				// every generation, exactly like every other generation-gated
				// retraction in this writer -- the WHERE filter makes them a
				// cheap no-op for a repo (like this test's) with no Terraform
				// state resources.
				if len(phaseOrder) == 0 || phaseOrder[len(phaseOrder)-1] != "terraform_state_retract" {
					phaseOrder = append(phaseOrder, "terraform_state_retract")
				}
			} else if len(phaseOrder) == 0 || phaseOrder[len(phaseOrder)-1] != "retract" {
				phaseOrder = append(phaseOrder, "retract")
			}
		case sourcecypher.OperationCanonicalUpsert:
			if strings.Contains(call.Cypher, "MERGE (r:Repository") {
				phaseOrder = append(phaseOrder, "repository")
			} else if strings.Contains(call.Cypher, "MATCH (d:Directory {path: row.path})") ||
				strings.Contains(call.Cypher, "MERGE (d:Directory") ||
				strings.Contains(call.Cypher, "CREATE (d:Directory") {
				if len(phaseOrder) == 0 || phaseOrder[len(phaseOrder)-1] != "directories" {
					phaseOrder = append(phaseOrder, "directories")
				}
			} else if strings.Contains(call.Cypher, "MATCH (f:File {path: row.path})") ||
				strings.Contains(call.Cypher, "MERGE (f:File") ||
				strings.Contains(call.Cypher, "CREATE (f:File") {
				if len(phaseOrder) == 0 || phaseOrder[len(phaseOrder)-1] != "files" {
					phaseOrder = append(phaseOrder, "files")
				}
			} else if strings.Contains(call.Cypher, "MERGE (n:Function") || strings.Contains(call.Cypher, "MERGE (n:Class") {
				if len(phaseOrder) == 0 || phaseOrder[len(phaseOrder)-1] != "entities" {
					phaseOrder = append(phaseOrder, "entities")
				}
			} else if call.Parameters[sourcecypher.StatementMetadataPhaseKey] == sourcecypher.CanonicalPhaseEntityContainment {
				if len(phaseOrder) == 0 || phaseOrder[len(phaseOrder)-1] != "entity_containment" {
					phaseOrder = append(phaseOrder, "entity_containment")
				}
			} else if strings.Contains(call.Cypher, "MERGE (m:Module") {
				if len(phaseOrder) == 0 || phaseOrder[len(phaseOrder)-1] != "modules" {
					phaseOrder = append(phaseOrder, "modules")
				}
			} else if strings.Contains(call.Cypher, "IMPORTS") || strings.Contains(call.Cypher, "HAS_PARAMETER") || strings.Contains(call.Cypher, "CONTAINS") {
				if len(phaseOrder) == 0 || phaseOrder[len(phaseOrder)-1] != "structural_edges" {
					phaseOrder = append(phaseOrder, "structural_edges")
				}
			}
		}
	}

	expected := []string{"retract", "repository_cleanup", "repository", "directories", "files", "entities", "entity_retract", "entity_containment", "terraform_state_retract", "modules", "structural_edges"}
	if len(phaseOrder) != len(expected) {
		t.Fatalf("phase order = %v, want %v", phaseOrder, expected)
	}
	for i := range expected {
		if phaseOrder[i] != expected[i] {
			t.Fatalf("phase[%d] = %q, want %q (full order: %v)", i, phaseOrder[i], expected[i], phaseOrder)
		}
	}
}

func TestCanonicalNodeWriterWriteReportsSequentialPhaseOnFailure(t *testing.T) {
	t.Parallel()

	exec := &selectiveErrorExecutor{
		match: func(stmt sourcecypher.Statement) bool {
			return stmt.Operation == sourcecypher.OperationCanonicalUpsert && strings.Contains(stmt.Cypher, "IMPORTS")
		},
		err: errors.New("boom"),
	}
	writer := NewCanonicalNodeWriter(exec, 500, nil)

	mat := canonical.CanonicalMaterialization{
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		RepoID:       "repo-1",
		RepoPath:     "/repos/my-repo",
		Repository: &canonical.RepositoryRow{
			RepoID:    "repo-1",
			Name:      "my-repo",
			Path:      "/repos/my-repo",
			LocalPath: "/repos/my-repo",
			RemoteURL: "https://github.com/org/my-repo",
			RepoSlug:  "org/my-repo",
			HasRemote: true,
		},
		Files: []canonical.FileRow{
			{Path: "/repos/my-repo/src/main.go", RelativePath: "src/main.go", Name: "main.go", Language: "go", RepoID: "repo-1", DirPath: "/repos/my-repo/src"},
		},
		// The module row and the import row's language are not load-bearing for
		// the error this test forces, but a fixture that declares an import
		// with no module and no language is the exact shape that broke the
		// live-tier proofs, and fixtures get copied.
		Modules: []canonical.ModuleRow{
			{Name: "fmt", Language: "go"},
		},
		Imports: []canonical.ImportRow{
			{FilePath: "/repos/my-repo/src/main.go", ModuleName: "fmt", ModuleLanguage: "go", ImportedName: "fmt", LineNumber: 3},
		},
	}

	err := writer.Write(context.Background(), mat)
	if err == nil {
		t.Fatal("Write() error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "canonical sequential write (structural_edges)") {
		t.Fatalf("Write() error = %q, want structural_edges phase context", err.Error())
	}
}

func TestCanonicalNodeWriterEntityUpsertsRemainLabelScoped(t *testing.T) {
	t.Parallel()

	exec := &mockExecutor{}
	writer := NewCanonicalNodeWriter(exec, 500, nil)

	mat := canonical.CanonicalMaterialization{
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		RepoID:       "repo-1",
		RepoPath:     "/repos/my-repo",
		Repository: &canonical.RepositoryRow{
			RepoID: "repo-1",
			Name:   "my-repo",
			Path:   "/repos/my-repo",
		},
		Entities: []canonical.EntityRow{
			{EntityID: "f1", Label: "Function", EntityName: "foo", FilePath: "/f.go", RelativePath: "f.go", StartLine: 1, EndLine: 5, Language: "go", RepoID: "repo-1"},
			{EntityID: "c1", Label: "Class", EntityName: "Bar", FilePath: "/b.py", RelativePath: "b.py", StartLine: 1, EndLine: 10, Language: "python", RepoID: "repo-1"},
			{EntityID: "f2", Label: "Function", EntityName: "baz", FilePath: "/f.go", RelativePath: "f.go", StartLine: 7, EndLine: 12, Language: "go", RepoID: "repo-1"},
		},
	}

	err := writer.Write(context.Background(), mat)
	if err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	// Collect batched entity-phase calls
	var entityCalls []sourcecypher.Statement
	for _, call := range exec.calls {
		if call.Operation == sourcecypher.OperationCanonicalUpsert &&
			(strings.Contains(call.Cypher, "MERGE (n:Function") || strings.Contains(call.Cypher, "MERGE (n:Class")) {
			entityCalls = append(entityCalls, call)
		}
	}

	if len(entityCalls) != 2 {
		t.Fatalf("expected 2 entity batches (Function + Class), got %d", len(entityCalls))
	}

	var functionCount, classCount int
	for _, call := range entityCalls {
		rows, ok := call.Parameters["rows"].([]map[string]any)
		if !ok {
			t.Fatalf("rows type = %T, want []map[string]any", call.Parameters["rows"])
		}
		if strings.Contains(call.Cypher, "MERGE (n:Function") {
			functionCount += len(rows)
			if got, want := len(rows), 2; got != want {
				t.Fatalf("function batch size = %d, want %d", got, want)
			}
			continue
		}
		if strings.Contains(call.Cypher, "MERGE (n:Class") {
			classCount += len(rows)
			if got, want := len(rows), 1; got != want {
				t.Fatalf("class batch size = %d, want %d", got, want)
			}
			continue
		}
		t.Fatalf("unexpected entity cypher: %s", call.Cypher)
	}
	if got, want := functionCount, 2; got != want {
		t.Fatalf("function upsert count = %d, want %d", got, want)
	}
	if got, want := classCount, 1; got != want {
		t.Fatalf("class upsert count = %d, want %d", got, want)
	}
}

func TestCanonicalNodeWriterProjectsTypeScriptClassFamilyMetadata(t *testing.T) {
	t.Parallel()

	exec := &mockExecutor{}
	writer := NewCanonicalNodeWriter(exec, 500, nil)

	mat := canonical.CanonicalMaterialization{
		ScopeID:      "scope-ts-1",
		GenerationID: "gen-ts-1",
		RepoID:       "repo-ts-1",
		RepoPath:     "/repos/ts",
		Repository: &canonical.RepositoryRow{
			RepoID: "repo-ts-1",
			Name:   "ts-repo",
			Path:   "/repos/ts",
		},
		Entities: []canonical.EntityRow{
			{
				EntityID:     "class-1",
				Label:        "Class",
				EntityName:   "Service",
				FilePath:     "/repos/ts/src/service.ts",
				RelativePath: "src/service.ts",
				StartLine:    3,
				EndLine:      18,
				Language:     "typescript",
				RepoID:       "repo-ts-1",
				Metadata: map[string]any{
					"decorators":              []any{"@sealed"},
					"type_parameters":         []any{"T"},
					"declaration_merge_group": "Service",
					"declaration_merge_count": 2,
					"declaration_merge_kinds": []any{"class", "namespace"},
				},
			},
			{
				EntityID:     "interface-1",
				Label:        "Interface",
				EntityName:   "Service",
				FilePath:     "/repos/ts/src/service.ts",
				RelativePath: "src/service.ts",
				StartLine:    20,
				EndLine:      32,
				Language:     "typescript",
				RepoID:       "repo-ts-1",
				Metadata: map[string]any{
					"declaration_merge_group": "Service",
					"declaration_merge_count": 2,
					"declaration_merge_kinds": []any{"class", "interface"},
				},
			},
			{
				EntityID:     "enum-1",
				Label:        "Enum",
				EntityName:   "ServiceKind",
				FilePath:     "/repos/ts/src/service.ts",
				RelativePath: "src/service.ts",
				StartLine:    34,
				EndLine:      42,
				Language:     "typescript",
				RepoID:       "repo-ts-1",
				Metadata: map[string]any{
					"declaration_merge_group": "ServiceKind",
					"declaration_merge_count": 2,
					"declaration_merge_kinds": []any{"enum", "namespace"},
				},
			},
		},
	}

	err := writer.Write(context.Background(), mat)
	if err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	var entityCalls []sourcecypher.Statement
	for _, call := range exec.calls {
		if call.Operation == sourcecypher.OperationCanonicalUpsert &&
			(strings.Contains(call.Cypher, "MERGE (n:Class") ||
				strings.Contains(call.Cypher, "MERGE (n:Interface") ||
				strings.Contains(call.Cypher, "MERGE (n:Enum")) {
			entityCalls = append(entityCalls, call)
		}
	}
	if len(entityCalls) != 3 {
		t.Fatalf("expected 3 TS class-family entity upserts, got %d", len(entityCalls))
	}

	for _, call := range entityCalls {
		if !strings.Contains(call.Cypher, "SET n += row.props") {
			t.Fatalf("TS class-family cypher missing row.props merge: %s", call.Cypher)
		}
	}

	var classProperties map[string]any
	for _, call := range entityCalls {
		if strings.Contains(call.Cypher, "MERGE (n:Class") {
			rows, ok := call.Parameters["rows"].([]map[string]any)
			if !ok {
				t.Fatalf("class rows type = %T, want []map[string]any", call.Parameters["rows"])
			}
			if got, want := len(rows), 1; got != want {
				t.Fatalf("class row count = %d, want %d", got, want)
			}
			props, ok := rows[0]["props"].(map[string]any)
			if !ok {
				t.Fatalf("class props type = %T, want map[string]any", rows[0]["props"])
			}
			classProperties = props
			break
		}
	}
	if len(classProperties) == 0 {
		t.Fatal("missing Class properties in TS class-family entity calls")
	}
	decorators, ok := classProperties["decorators"].([]string)
	if !ok {
		t.Fatalf("class properties[decorators] type = %T, want []string", classProperties["decorators"])
	}
	if got, want := len(decorators), 1; got != want || decorators[0] != "@sealed" {
		t.Fatalf("class properties[decorators] = %#v, want [@sealed]", decorators)
	}
	typeParameters, ok := classProperties["type_parameters"].([]string)
	if !ok {
		t.Fatalf("class properties[type_parameters] type = %T, want []string", classProperties["type_parameters"])
	}
	if got, want := len(typeParameters), 1; got != want || typeParameters[0] != "T" {
		t.Fatalf("class properties[type_parameters] = %#v, want [T]", typeParameters)
	}
}

func TestCanonicalNodeWriterBuildStructuralEdgesWiresArgoCDHelmKustomize(t *testing.T) {
	t.Parallel()

	w := NewCanonicalNodeWriter(&mockExecutor{}, 0, nil)
	mat := canonical.CanonicalMaterialization{
		GenerationID:    "gen-20",
		RepoPath:        "/repos/platform",
		FirstGeneration: true,
		Repository: &canonical.RepositoryRow{
			RepoID:    "repository:r_platform",
			Path:      "/repos/platform",
			RemoteURL: "https://github.com/acme/platform.git",
		},
		Entities: []canonical.EntityRow{
			{
				EntityID: "app-1",
				Label:    "ArgoCDApplication",
				FilePath: "/repos/platform/argo/app.yaml",
				Metadata: map[string]any{
					"source_repo": "https://github.com/acme/addons.git",
					"source_path": "overlays/prod",
				},
			},
			{
				EntityID:   "chart-1",
				Label:      "HelmChart",
				EntityName: "web",
				FilePath:   "/repos/platform/charts/web/Chart.yaml",
			},
			{
				EntityID:   "vals-1",
				Label:      "HelmValues",
				EntityName: "values",
				FilePath:   "/repos/platform/charts/web/values.yaml",
			},
			{
				EntityID:     "ko-1",
				Label:        "KustomizeOverlay",
				EntityName:   "prod",
				FilePath:     "/repos/platform/overlays/prod/kustomization.yaml",
				RelativePath: "overlays/prod/kustomization.yaml",
				Metadata:     map[string]any{"resources": []string{"deployment.yaml"}},
			},
		},
	}

	stmts := w.buildStructuralEdgeStatements(mat)
	wantFragments := []string{
		"MERGE (a)-[r:DEPLOYS_FROM]->(target)",
		"MERGE (c)-[r:READS_CONFIG_FROM]->(v)",
		"MERGE (o)-[r:MANAGES]->(k)",
	}
	for _, want := range wantFragments {
		found := false
		for _, stmt := range stmts {
			if strings.Contains(stmt.Cypher, want) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("buildStructuralEdgeStatements() missing statement containing %q", want)
		}
	}
}

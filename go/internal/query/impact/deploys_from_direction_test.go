// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

// #12670: DEPLOYS_FROM is written in two opposite semantic directions, and
// only the edge's evidence_kinds tell them apart. These tests pin the one
// classification blast radius and change surface share.

func TestClassifyDeploysFromEvidence(t *testing.T) {
	t.Parallel()

	argo := string(relationships.EvidenceKindArgoCDAppSource)
	helm := string(relationships.EvidenceKindHelmChart)
	values := string(relationships.EvidenceKindHelmValues)
	cases := []struct {
		name  string
		kinds []string
		want  deploysFromDirection
	}{
		{"argocd application source", []string{argo}, deploysFromDeployer},
		// Image and compose kinds deploy the target's artifact ("deploys
		// artifacts from the target repository"), so a hub values file that
		// sets an app's image is a hub edge even with no ArgoCD kind.
		{"helm values image", []string{values}, deploysFromDeployer},
		{"kustomize image", []string{string(relationships.EvidenceKindKustomizeImage)}, deploysFromDeployer},
		{"compose image", []string{string(relationships.EvidenceKindDockerComposeImage)}, deploysFromDeployer},
		// A build context reads the target's files, so it is a consumer edge.
		{"compose build context", []string{string(relationships.EvidenceKindDockerComposeBuildContext)}, deploysFromConsumer},
		{"kustomize helm chart", []string{string(relationships.EvidenceKindKustomizeHelmChart)}, deploysFromConsumer},
		{"applicationset template source", []string{string(relationships.EvidenceKindArgoCDApplicationSetTemplateSource)}, deploysFromDeployer},
		{"flux git repository", []string{string(relationships.EvidenceKindFluxGitRepositorySource)}, deploysFromDeployer},
		{"crossplane package install", []string{string(relationships.EvidenceKindCrossplanePackageInstall)}, deploysFromDeployer},
		{"helm chart dependency", []string{helm}, deploysFromConsumer},
		{"kustomize resource", []string{string(relationships.EvidenceKindKustomizeResource)}, deploysFromConsumer},
		// The ApplicationSet deploy source runs deployed repo -> config repo,
		// opposite to its argocd siblings, so source_tool cannot classify it.
		{"applicationset deploy source", []string{string(relationships.EvidenceKindArgoCDApplicationSetDeploySource)}, deploysFromConsumer},
		// Mixed: a deployer kind wins, so a hub edge that also carries a chart
		// reference is never walked incoming (F7 sibling bounce).
		{"mixed hub edge", []string{argo, helm}, deploysFromDeployer},
		{"unknown plus consumer", []string{"SOME_FUTURE_KIND", helm}, deploysFromConsumer},
		{"nil kinds (asserted edge)", nil, deploysFromUnclassified},
		{"empty kinds", []string{}, deploysFromUnclassified},
		{"unknown kind only", []string{"SOME_FUTURE_KIND"}, deploysFromUnclassified},
		{"blank kind only", []string{"  "}, deploysFromUnclassified},
	}
	for _, tc := range cases {
		if got := classifyDeploysFromEvidence(tc.kinds); got != tc.want {
			t.Errorf("%s: classifyDeploysFromEvidence(%v) = %v, want %v", tc.name, tc.kinds, got, tc.want)
		}
	}
}

func TestRepositoryImpactEdgeAdmitsDirection(t *testing.T) {
	t.Parallel()

	argo := []string{string(relationships.EvidenceKindArgoCDAppSource)}
	helm := []string{string(relationships.EvidenceKindHelmChart)}
	cases := []struct {
		relType  string
		kinds    []string
		outgoing bool
		want     bool
	}{
		{"DEPLOYS_FROM", argo, true, true},
		{"DEPLOYS_FROM", argo, false, false},
		{"DEPLOYS_FROM", helm, true, false},
		{"DEPLOYS_FROM", helm, false, true},
		{"DEPLOYS_FROM", nil, true, false},
		{"DEPLOYS_FROM", nil, false, false},
		// Types outside the evidence partition are governed by the
		// type-level sets alone.
		{"DEPENDS_ON", nil, false, true},
		{"PROVISIONS_DEPENDENCY_FOR", nil, true, true},
	}
	for _, tc := range cases {
		if got := repositoryImpactEdgeAdmitsDirection(tc.relType, tc.kinds, tc.outgoing); got != tc.want {
			t.Errorf("repositoryImpactEdgeAdmitsDirection(%s, %v, outgoing=%v) = %v, want %v",
				tc.relType, tc.kinds, tc.outgoing, got, tc.want)
		}
	}
}

// TestDeploysFromEvidenceKindsAreExhaustivelyClassified fails when the
// relationships package declares an EvidenceKind this contract has not
// placed, or pairs a kind with RelDeploysFrom that is not classified. A new
// DEPLOYS_FROM producer must pick a direction here, or its edges stay dark.
func TestDeploysFromEvidenceKindsAreExhaustivelyClassified(t *testing.T) {
	t.Parallel()

	// Kinds that never ride a Repository->Repository DEPLOYS_FROM edge.
	notDeploysFrom := map[string]struct{}{}
	for _, kind := range []relationships.EvidenceKind{
		relationships.EvidenceKindTerraformAppRepo, relationships.EvidenceKindTerraformAppName,
		relationships.EvidenceKindTerraformGitHubRepo, relationships.EvidenceKindTerraformGitHubActions,
		relationships.EvidenceKindTerraformConfigPath, relationships.EvidenceKindTerraformIAMPermission,
		relationships.EvidenceKindTerraformModuleSource, relationships.EvidenceKindTerragruntDependencyConfigPath,
		relationships.EvidenceKindTerragruntConfigAssetPath, relationships.EvidenceKindArgoCDApplicationSetDiscovery,
		relationships.EvidenceKindArgoCDDestinationPlatform, relationships.EvidenceKindGitHubActionsCheckoutRepository,
		relationships.EvidenceKindGitHubActionsWorkflowInputRepository, relationships.EvidenceKindGitHubActionsActionRepository,
		relationships.EvidenceKindJenkinsSharedLibrary, relationships.EvidenceKindJenkinsGitHubRepository,
		relationships.EvidenceKindDockerComposeDependsOn, relationships.EvidenceKindAnsibleRoleReference,
		relationships.EvidenceKindPackerAnsiblePlaybook, relationships.EvidenceKindPackerBaseAMI,
		relationships.EvidenceKindPuppetModuleReference, relationships.EvidenceKindChefCookbookDependency,
		relationships.EvidenceKindSaltFormulaReference, relationships.EvidenceKindGCPCloudRelationship,
		relationships.EvidenceKindHelmTemplateValueReference, relationships.EvidenceKindCrossplanePackageDependency,
		relationships.EvidenceKindNpmManifestDependency, relationships.EvidenceKindMavenManifestDependency,
		relationships.EvidenceKindComposerManifestDependency, relationships.EvidenceKindPyPIManifestDependency,
		relationships.EvidenceKindTerraformRemoteState,
	} {
		notDeploysFrom[string(kind)] = struct{}{}
	}
	classified := map[string]struct{}{}
	for _, kind := range slices.Concat(deploysFromDeployerEvidenceKinds, deploysFromConsumerEvidenceKinds) {
		if _, dup := classified[kind]; dup {
			t.Errorf("evidence kind %s is classified twice", kind)
		}
		classified[kind] = struct{}{}
		if _, both := notDeploysFrom[kind]; both {
			t.Errorf("evidence kind %s is both classified and listed as never DEPLOYS_FROM", kind)
		}
	}

	dir := filepath.Join("..", "..", "relationships")
	fset := token.NewFileSet()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("list relationships sources: %v (%d files)", err, len(files))
	}
	constValues := map[string]string{}
	var parsed []*ast.File
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		parsed = append(parsed, file)
		ast.Inspect(file, func(node ast.Node) bool {
			spec, ok := node.(*ast.ValueSpec)
			if !ok || len(spec.Names) != 1 || len(spec.Values) != 1 {
				return true
			}
			if ident, ok := spec.Type.(*ast.Ident); !ok || ident.Name != "EvidenceKind" || !spec.Names[0].IsExported() {
				return true
			}
			if lit, ok := spec.Values[0].(*ast.BasicLit); ok {
				if value, err := strconv.Unquote(lit.Value); err == nil {
					constValues[spec.Names[0].Name] = value
				}
			}
			return true
		})
	}
	if len(constValues) < 40 {
		t.Fatalf("found %d exported EvidenceKind constants, want >= 40 (parser drift)", len(constValues))
	}
	for name, value := range constValues {
		_, isClassified := classified[value]
		_, isExcluded := notDeploysFrom[value]
		if !isClassified && !isExcluded {
			t.Errorf("EvidenceKind %s (%s) is unplaced: classify it as a DEPLOYS_FROM deployer or consumer kind, or list it as never DEPLOYS_FROM", name, value)
		}
	}

	// Every EvidenceKind constant written beside RelDeploysFrom in one call
	// or literal must be classified.
	pairedWithDeploysFrom := 0
	for _, file := range parsed {
		ast.Inspect(file, func(node ast.Node) bool {
			var children []ast.Expr
			switch typed := node.(type) {
			case *ast.CallExpr:
				children = typed.Args
			case *ast.CompositeLit:
				for _, elt := range typed.Elts {
					if kv, ok := elt.(*ast.KeyValueExpr); ok {
						children = append(children, kv.Value)
					} else {
						children = append(children, elt)
					}
				}
			default:
				return true
			}
			hasDeploysFrom := false
			var kinds []string
			for _, child := range children {
				ident, ok := child.(*ast.Ident)
				if !ok {
					continue
				}
				if ident.Name == "RelDeploysFrom" {
					hasDeploysFrom = true
				}
				if value, isKind := constValues[ident.Name]; isKind {
					kinds = append(kinds, value)
				}
			}
			if !hasDeploysFrom {
				return true
			}
			for _, kind := range kinds {
				pairedWithDeploysFrom++
				if _, ok := classified[kind]; !ok {
					t.Errorf("%s pairs %s with RelDeploysFrom but the kind is not classified", fset.Position(node.Pos()), kind)
				}
			}
			return true
		})
	}
	if pairedWithDeploysFrom < 10 {
		t.Fatalf("found %d EvidenceKind/RelDeploysFrom pairings, want >= 10 (scanner drift)", pairedWithDeploysFrom)
	}
}

func TestBlastRadiusRepositoryQueriesCarryDeploysFromEvidencePredicate(t *testing.T) {
	t.Parallel()

	unscoped := querycontract.RepositoryAccessFilter{AllScopes: true}
	for name, tc := range map[string]struct {
		query     string
		predicate string
	}{
		"repository incoming": {BlastRadiusRepositoryQuery(unscoped), deploysFromIncomingPathPredicate},
		"dependents incoming": {blastRadiusDependentsByIDQuery(unscoped), deploysFromIncomingPathPredicate},
		"repository outgoing": {BlastRadiusRepositoryOutgoingQuery(unscoped), deploysFromOutgoingPathPredicate},
		"dependents outgoing": {BlastRadiusDependentsOutgoingByIDQuery(unscoped), deploysFromOutgoingPathPredicate},
	} {
		if !strings.Contains(tc.query, "DEPLOYS_FROM") {
			t.Errorf("%s query must traverse DEPLOYS_FROM: %s", name, tc.query)
		}
		if !strings.Contains(tc.query, tc.predicate) {
			t.Errorf("%s query must carry its DEPLOYS_FROM evidence predicate before LIMIT: %s", name, tc.query)
		}
		if strings.Index(tc.query, tc.predicate) > strings.Index(tc.query, "LIMIT") {
			t.Errorf("%s query applies the evidence predicate after LIMIT: %s", name, tc.query)
		}
	}
	for _, kind := range deploysFromDeployerEvidenceKinds {
		if !strings.Contains(deploysFromOutgoingPathPredicate, "'"+kind+"'") {
			t.Errorf("outgoing predicate is missing deployer kind %s", kind)
		}
		if !strings.Contains(deploysFromIncomingPathPredicate, "'"+kind+"'") {
			t.Errorf("incoming predicate must exclude mixed edges carrying deployer kind %s", kind)
		}
	}
	for _, kind := range deploysFromConsumerEvidenceKinds {
		if !strings.Contains(deploysFromIncomingPathPredicate, "'"+kind+"'") {
			t.Errorf("incoming predicate is missing consumer kind %s", kind)
		}
	}
	if !strings.Contains(deploysFromIncomingPathPredicate, "coalesce(r.evidence_kinds, [])") {
		t.Errorf("incoming predicate must treat null evidence_kinds as empty (fail closed): %s", deploysFromIncomingPathPredicate)
	}
}

func TestChangeSurfaceConsumersQueryCarriesDeploysFromEvidencePredicate(t *testing.T) {
	t.Parallel()

	var captured []string
	handler := &Handler{Neo4j: graph.FakeGraphReader{
		RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			captured = append(captured, cypher)
			return nil, nil
		},
	}}
	if _, err := handler.RunChangeSurfaceRepositoryConsumers(t.Context(), "", 2, 10,
		map[string]any{"target_id": "repository:charts"}, querycontract.RepositoryAccessFilter{AllScopes: true}); err != nil {
		t.Fatalf("RunChangeSurfaceRepositoryConsumers() error = %v", err)
	}
	if len(captured) == 0 {
		t.Fatal("consumers read issued no query")
	}
	for _, cypher := range captured {
		if !strings.Contains(cypher, "|DEPLOYS_FROM*") {
			t.Errorf("consumers read must traverse DEPLOYS_FROM incoming: %s", cypher)
		}
		if !strings.Contains(cypher, deploysFromIncomingPathPredicate) {
			t.Errorf("consumers read must carry the incoming DEPLOYS_FROM predicate before LIMIT: %s", cypher)
		}
	}
}

func deploysFromEdge(kinds ...string) changeSurfaceRelEdge {
	return changeSurfaceRelEdge{relType: "DEPLOYS_FROM", evidenceKinds: kinds}
}

func TestChangeSurfacePathMatchesBranchPartitionsDeploysFromByEvidence(t *testing.T) {
	t.Parallel()

	argo := string(relationships.EvidenceKindArgoCDAppSource)
	helm := string(relationships.EvidenceKindHelmChart)
	cases := []struct {
		name     string
		edges    []changeSurfaceRelEdge
		consumer bool
		want     bool
	}{
		{"hub deploys app (outgoing)", []changeSurfaceRelEdge{deploysFromEdge(argo)}, false, true},
		{"hub edge is not a consumer edge", []changeSurfaceRelEdge{deploysFromEdge(argo)}, true, false},
		{"workload never impacts its chart (outgoing)", []changeSurfaceRelEdge{deploysFromEdge(helm)}, false, false},
		{"chart impacts its consumer (incoming)", []changeSurfaceRelEdge{deploysFromEdge(helm)}, true, true},
		{"mixed hub edge outgoing", []changeSurfaceRelEdge{deploysFromEdge(argo, helm)}, false, true},
		{"mixed hub edge never incoming", []changeSurfaceRelEdge{deploysFromEdge(argo, helm)}, true, false},
		{"unannotated outgoing fails closed", []changeSurfaceRelEdge{deploysFromEdge()}, false, false},
		{"unannotated incoming fails closed", []changeSurfaceRelEdge{deploysFromEdge()}, true, false},
		{"unknown kind fails closed", []changeSurfaceRelEdge{deploysFromEdge("SOME_FUTURE_KIND")}, false, false},
		{"chart then upstream stays incoming", []changeSurfaceRelEdge{deploysFromEdge(helm), {relType: "DEPENDS_ON"}}, true, true},
		{"one dark hop rejects the path", []changeSurfaceRelEdge{deploysFromEdge(argo), deploysFromEdge()}, false, false},
	}
	for _, tc := range cases {
		if got := changeSurfacePathMatchesBranch(tc.edges, tc.consumer); got != tc.want {
			t.Errorf("%s: changeSurfacePathMatchesBranch(consumer=%v) = %v, want %v", tc.name, tc.consumer, got, tc.want)
		}
	}
}

func TestChangeSurfaceRelEdgesDecodeEvidenceKinds(t *testing.T) {
	t.Parallel()

	argo := string(relationships.EvidenceKindArgoCDAppSource)
	edges := changeSurfaceRelEdges([]any{
		map[string]any{"type": "DEPLOYS_FROM", "properties": map[string]any{"evidence_kinds": []any{argo, 7, ""}}},
		neo4jdriver.Relationship{Type: "DEPLOYS_FROM", Props: map[string]any{"evidence_kinds": []any{argo}}},
		map[string]any{"type": "DEPLOYS_FROM", "properties": map[string]any{"evidence_kinds": []string{argo}}},
		map[string]any{"type": "DEPLOYS_FROM", "properties": map[string]any{}},
	})
	if len(edges) != 4 {
		t.Fatalf("decoded %d edges, want 4: %#v", len(edges), edges)
	}
	for i := range 3 {
		if !slices.Equal(edges[i].evidenceKinds, []string{argo}) {
			t.Errorf("edge %d evidenceKinds = %v, want [%s]", i, edges[i].evidenceKinds, argo)
		}
	}
	if len(edges[3].evidenceKinds) != 0 {
		t.Errorf("edge without evidence_kinds decoded %v, want none", edges[3].evidenceKinds)
	}
}

// TestChangeSurfaceWorkloadDoesNotReportSharedChartRepo is the #12670
// handler-level regression: orders-api consumes the shared chart repository
// (orders-api -[:DEPLOYS_FROM {HELM_CHART_REFERENCE}]-> helm-charts), so the
// untyped outgoing walk returns helm-charts, which must not survive; and
// changing helm-charts must report orders-api through the consumers read.
func TestChangeSurfaceWorkloadDoesNotReportSharedChartRepo(t *testing.T) {
	t.Parallel()

	helmRel := []any{map[string]any{"type": "DEPLOYS_FROM", "properties": map[string]any{
		"evidence_kinds": []any{string(relationships.EvidenceKindHelmChart)},
	}}}
	repoRow := func(id string) map[string]any {
		return map[string]any{
			"id": id, "name": strings.TrimPrefix(id, "repository:"), "labels": []any{"Repository"},
			"repo_id": id, "depth": int64(1), "rels": helmRel,
		}
	}
	run := func(target string) []string {
		t.Helper()
		handler := &Handler{Neo4j: graph.FakeGraphReader{
			RunFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
				if !strings.Contains(cypher, "*1..1") || strings.Contains(cypher, "SATISFIED_BY") {
					return nil, nil
				}
				incoming := strings.Contains(cypher, "<-[:")
				switch {
				case params["target_id"] == "repository:orders-api" && !incoming:
					return []map[string]any{repoRow("repository:helm-charts")}, nil
				case params["target_id"] == "repository:helm-charts" && incoming:
					return []map[string]any{repoRow("repository:orders-api")}, nil
				}
				return nil, nil
			},
		}}
		candidate := ChangeSurfaceTargetCandidate{ID: "repository:" + target, Name: target, Labels: []string{"Repository"}, RepoID: "repository:" + target}
		entries, _, err := handler.FindChangeSurfaceImpactRows(t.Context(), candidate, "", 1, 10, querycontract.RepositoryAccessFilter{AllScopes: true})
		if err != nil {
			t.Fatalf("FindChangeSurfaceImpactRows(%s) error = %v", target, err)
		}
		names := []string{}
		for _, entry := range entries {
			names = append(names, querycontract.StringVal(entry, "name"))
		}
		return names
	}
	if got := run("orders-api"); len(got) != 0 {
		t.Errorf("find_change_surface(orders-api) = %v, want none (the shared chart repo is upstream)", got)
	}
	if got := run("helm-charts"); !slices.Equal(got, []string{"orders-api"}) {
		t.Errorf("find_change_surface(helm-charts) = %v, want [orders-api]", got)
	}
}

// TestDeploysFromIncomingPredicateCarriesHubOwnAppRule pins where the
// hub-own-app rule lives: inside the incoming DEPLOYS_FROM disjunct (so it
// stays a per-relationship predicate and Neo4j keeps the pruning BFS expand),
// never on the outgoing walk, and never in the Go path filter, which sees only
// the path's own edges. Its graph behaviour (kapp-a reports neither khub nor
// kapp-b) is proven by the sibling simulator and the live Neo4j test.
func TestDeploysFromIncomingPredicateCarriesHubOwnAppRule(t *testing.T) {
	t.Parallel()

	if !strings.HasSuffix(deploysFromIncomingPathPredicate, deploysFromHubOwnAppClause+"))") {
		t.Errorf("incoming predicate must end its DEPLOYS_FROM disjunct with the hub-own-app clause: %s", deploysFromIncomingPathPredicate)
	}
	if strings.Contains(deploysFromOutgoingPathPredicate, "CORRELATES_DEPLOYABLE_UNIT") {
		t.Errorf("outgoing predicate must not carry the incoming-only hub-own-app rule: %s", deploysFromOutgoingPathPredicate)
	}
	if strings.Contains(deploysFromIncomingPathPredicate, "range(") || strings.Contains(deploysFromIncomingPathPredicate, "relationships(path)[") {
		t.Errorf("incoming predicate must stay per-relationship (a path-position rule disables pruning BFS): %s", deploysFromIncomingPathPredicate)
	}
	// Positive: the Go filter still admits a consumer edge followed by a hub
	// correlation hop; the Cypher decides the own-app case.
	consumer := changeSurfaceRelEdge{relType: "DEPLOYS_FROM", evidenceKinds: []string{string(relationships.EvidenceKindKustomizeResource)}}
	cdu := changeSurfaceRelEdge{relType: "CORRELATES_DEPLOYABLE_UNIT"}
	if !changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{consumer, cdu}, true) {
		t.Error("consumer branch must admit consumer -> correlation; the own-app rule is Cypher-only")
	}
	if !changeSurfacePathMatchesBranch([]changeSurfaceRelEdge{cdu, consumer}, true) {
		t.Error("consumer branch must admit correlation -> consumer")
	}
}

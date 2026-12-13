// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

// Live Neo4j proof for the #12644 GitOps/Crossplane repository blast-radius
// and change-surface traversal, including the F7 sibling-leak negatives the
// fake-graph unit tests cannot prove against a real planner: sibling apps
// behind one shared hub must not reach each other, on either surface. #12670
// adds the evidence-partitioned DEPLOYS_FROM topologies: deployer edges
// (ArgoCD, Crossplane install, Helm values image) impact what they deploy,
// consumer edges (Helm chart, Kustomize chart, ApplicationSet deploy source)
// impact their consumers, a hub's Kustomize resource toward its own app is
// not walked incoming, and an edge with null, empty, or unknown
// evidence_kinds is walked in neither direction.
//
//	cd go && ESHU_NEO4J_URI=bolt://127.0.0.1:7687 \
//	  go test -tags live_nornicdb_answer_truth ./internal/query/impact \
//	  -run TestLiveGitOpsCrossplaneBlastRadiusAndChangeSurface -count=1 -v
package impact

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

type gitopsLiveGraph struct {
	driver neo4jdriver.DriverWithContext
}

func (g gitopsLiveGraph) session(ctx context.Context, write bool) neo4jdriver.SessionWithContext {
	mode := neo4jdriver.AccessModeRead
	if write {
		mode = neo4jdriver.AccessModeWrite
	}
	return g.driver.NewSession(ctx, neo4jdriver.SessionConfig{DatabaseName: "neo4j", AccessMode: mode})
}

// Run reads in an auto-commit read session, as the production Neo4jReader
// does, so CALL-subquery shapes exercise the production path.
func (g gitopsLiveGraph) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	session := g.session(ctx, false)
	defer func() { _ = session.Close(ctx) }()
	result, err := session.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	records, err := result.Collect(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(records))
	for _, rec := range records {
		out = append(out, rec.AsMap())
	}
	return out, nil
}

func (g gitopsLiveGraph) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := g.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func (g gitopsLiveGraph) write(t *testing.T, cypher string, params map[string]any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	session := g.session(ctx, true)
	defer func() { _ = session.Close(ctx) }()
	result, err := session.Run(ctx, cypher, params)
	if err != nil {
		t.Fatalf("write failed: %v\ncypher: %s", err, cypher)
	}
	if _, err := result.Consume(ctx); err != nil {
		t.Fatalf("consume write failed: %v", err)
	}
}

// profile returns total db hits and operator names for one PROFILE run.
func (g gitopsLiveGraph) profile(t *testing.T, cypher string, params map[string]any) (int64, []string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	session := g.session(ctx, false)
	defer func() { _ = session.Close(ctx) }()
	result, err := session.Run(ctx, "PROFILE "+cypher, params)
	if err != nil {
		t.Fatalf("PROFILE failed: %v\ncypher: %s", err, cypher)
	}
	if _, err := result.Collect(ctx); err != nil {
		t.Fatalf("collect PROFILE records: %v", err)
	}
	summary, err := result.Consume(ctx)
	if err != nil {
		t.Fatalf("consume PROFILE summary: %v", err)
	}
	plan := summary.Profile()
	if plan == nil {
		t.Fatal("Neo4j returned nil PROFILE plan")
	}
	var hits int64
	var ops []string
	var walk func(p neo4jdriver.ProfiledPlan)
	walk = func(p neo4jdriver.ProfiledPlan) {
		if p == nil {
			return
		}
		hits += p.DbHits()
		ops = append(ops, p.Operator())
		for _, child := range p.Children() {
			walk(child)
		}
	}
	walk(plan)
	return hits, ops
}

func openGitopsLiveGraph(t *testing.T) gitopsLiveGraph {
	t.Helper()
	uri := strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	if uri == "" {
		t.Fatal("ESHU_NEO4J_URI must point to a disposable Neo4j store")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	driver, err := neo4jdriver.NewDriverWithContext(uri, neo4jdriver.NoAuth())
	if err != nil {
		t.Fatalf("open Neo4j driver: %v", err)
	}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	if err := driver.VerifyConnectivity(ctx); err != nil {
		t.Fatalf("verify Neo4j connectivity: %v", err)
	}
	g := gitopsLiveGraph{driver: driver}
	stmts, err := graph.SchemaStatementsForBackend(graph.SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("load Neo4j schema statements: %v", err)
	}
	for _, stmt := range stmts {
		for _, label := range []string{":Repository)", ":File)", ":K8sResource)", ":CrossplaneXRD)"} {
			if strings.Contains(stmt, label) {
				g.write(t, stmt, nil)
				break
			}
		}
	}
	return g
}

// seedGitopsLiveGraph writes the #12644 topology under a run-unique prefix:
//
//	hub-gitops -DEPLOYS_FROM{ARGOCD_APPLICATION_SOURCE}-> app-a
//	hub-gitops -DEPLOYS_FROM{ARGOCD_APPLICATION_SOURCE, KUSTOMIZE_RESOURCE_REFERENCE}-> app-b (mixed)
//	hub-gitops -DISCOVERS_CONFIG_IN-> app-a
//	app-a, app-b -CORRELATES_DEPLOYABLE_UNIT-> hub-gitops
//	app-a -DEPLOYS_FROM{HELM_CHART_REFERENCE}-> charts
//	app-b -DEPLOYS_FROM{KUSTOMIZE_HELM_CHART_REFERENCE}-> charts
//	xp-control -DEPLOYS_FROM{CROSSPLANE_PACKAGE_INSTALL}-> xp-pkg
//	appset-app -DEPLOYS_FROM{ARGOCD_APPLICATIONSET_DEPLOY_SOURCE}-> appset-config
//	dark-null -DEPLOYS_FROM{null}-> dark-target; dark-empty -{[]}->; dark-unknown -{[SOME_FUTURE_KIND]}->
//	vhub -DEPLOYS_FROM{HELM_VALUES_REFERENCE}-> vapp-a, vapp-c; vapp-a, vapp-b -CORRELATES_DEPLOYABLE_UNIT-> vhub
//	khub -DEPLOYS_FROM{KUSTOMIZE_RESOURCE_REFERENCE}-> kapp-a; kapp-a, kapp-b -CORRELATES_DEPLOYABLE_UNIT-> khub
//	kconsumer -DEPLOYS_FROM{KUSTOMIZE_RESOURCE_REFERENCE}-> kapp-b
//	tf-infra -PROVISIONS_DEPENDENCY_FOR-> search-api
//	xrd-owner -> File -> CrossplaneXRD <-SATISFIED_BY- claim-1, claim-2 <- Files <- svc-checkout
//	orders-api -DEPENDS_ON-> shared-lib
//	standalone-repo (isolated)
//
// It returns the repository short-name -> node id map.
func seedGitopsLiveGraph(t *testing.T, g gitopsLiveGraph, prefix string) map[string]string {
	t.Helper()
	repos := []string{
		"hub-gitops", "app-a", "app-b", "tf-infra", "search-api",
		"xrd-owner", "svc-checkout", "orders-api", "shared-lib", "standalone-repo",
		"charts", "xp-control", "xp-pkg", "appset-app", "appset-config",
		"dark-null", "dark-empty", "dark-unknown", "dark-target",
		"vhub", "vapp-a", "vapp-b", "vapp-c", "khub", "kapp-a", "kapp-b", "kconsumer",
	}
	ids := make(map[string]string, len(repos))
	rows := make([]map[string]any, 0, len(repos))
	for _, short := range repos {
		id := "repository:" + prefix + "-" + short
		ids[short] = id
		rows = append(rows, map[string]any{"id": id, "name": prefix + "-" + short})
	}
	g.write(t, `UNWIND $rows AS row CREATE (r:Repository {id: row.id, name: row.name, repo_id: row.id})`,
		map[string]any{"rows": rows})

	// kinds becomes evidence_kinds as the repo_dependency writer stores it;
	// a nil kinds leaves the property absent (null), like an asserted edge.
	edgeKinds := func(from, rel, to string, kinds []string) {
		params := map[string]any{"from": ids[from], "to": ids[to], "kinds": nil}
		if kinds != nil {
			params["kinds"] = kinds
		}
		g.write(t, fmt.Sprintf(
			`MATCH (a:Repository {id: $from}) MATCH (b:Repository {id: $to}) CREATE (a)-[:%s {confidence: 0.9, reason: 'live12644', evidence_kinds: $kinds}]->(b)`, rel),
			params)
	}
	edge := func(from, rel, to string) { edgeKinds(from, rel, to, nil) }
	kind := func(k relationships.EvidenceKind) []string { return []string{string(k)} }
	edgeKinds("hub-gitops", "DEPLOYS_FROM", "app-a", kind(relationships.EvidenceKindArgoCDAppSource))
	edgeKinds("hub-gitops", "DEPLOYS_FROM", "app-b", []string{
		string(relationships.EvidenceKindArgoCDAppSource), string(relationships.EvidenceKindKustomizeResource),
	})
	edgeKinds("app-a", "DEPLOYS_FROM", "charts", kind(relationships.EvidenceKindHelmChart))
	edgeKinds("app-b", "DEPLOYS_FROM", "charts", kind(relationships.EvidenceKindKustomizeHelmChart))
	edgeKinds("xp-control", "DEPLOYS_FROM", "xp-pkg", kind(relationships.EvidenceKindCrossplanePackageInstall))
	edgeKinds("appset-app", "DEPLOYS_FROM", "appset-config", kind(relationships.EvidenceKindArgoCDApplicationSetDeploySource))
	edgeKinds("dark-null", "DEPLOYS_FROM", "dark-target", nil)
	edgeKinds("dark-empty", "DEPLOYS_FROM", "dark-target", []string{})
	edgeKinds("dark-unknown", "DEPLOYS_FROM", "dark-target", []string{"SOME_FUTURE_KIND"})
	edgeKinds("vhub", "DEPLOYS_FROM", "vapp-a", kind(relationships.EvidenceKindHelmValues))
	edgeKinds("vhub", "DEPLOYS_FROM", "vapp-c", kind(relationships.EvidenceKindHelmValues))
	edgeKinds("khub", "DEPLOYS_FROM", "kapp-a", kind(relationships.EvidenceKindKustomizeResource))
	edge("vapp-a", "CORRELATES_DEPLOYABLE_UNIT", "vhub")
	edge("vapp-b", "CORRELATES_DEPLOYABLE_UNIT", "vhub")
	edge("kapp-a", "CORRELATES_DEPLOYABLE_UNIT", "khub")
	edge("kapp-b", "CORRELATES_DEPLOYABLE_UNIT", "khub")
	edgeKinds("kconsumer", "DEPLOYS_FROM", "kapp-b", kind(relationships.EvidenceKindKustomizeResource))
	edge("hub-gitops", "DISCOVERS_CONFIG_IN", "app-a")
	edge("app-a", "CORRELATES_DEPLOYABLE_UNIT", "hub-gitops")
	edge("app-b", "CORRELATES_DEPLOYABLE_UNIT", "hub-gitops")
	edge("tf-infra", "PROVISIONS_DEPENDENCY_FOR", "search-api")
	edge("orders-api", "DEPENDS_ON", "shared-lib")

	g.write(t, `MATCH (owner:Repository {id: $owner})
MATCH (svc:Repository {id: $svc})
CREATE (xrdFile:File {id: $xrd_file, repo_id: $owner})
CREATE (xrd:CrossplaneXRD {id: $xrd, name: $xrd_name, kind: 'IrsaRole'})
CREATE (claimFile1:File {id: $cf1, repo_id: $svc})
CREATE (claimFile2:File {id: $cf2, repo_id: $svc})
CREATE (claim1:K8sResource {id: $c1, name: $claim1, repo_id: $svc})
CREATE (claim2:K8sResource {id: $c2, name: $claim2, repo_id: $svc})
CREATE (owner)-[:REPO_CONTAINS]->(xrdFile)
CREATE (xrdFile)-[:CONTAINS]->(xrd)
CREATE (claim1)-[:SATISFIED_BY {confidence: 0.95, reason: 'live12644'}]->(xrd)
CREATE (claim2)-[:SATISFIED_BY {confidence: 0.95, reason: 'live12644'}]->(xrd)
CREATE (claimFile1)-[:CONTAINS]->(claim1)
CREATE (claimFile2)-[:CONTAINS]->(claim2)
CREATE (svc)-[:REPO_CONTAINS]->(claimFile1)
CREATE (svc)-[:REPO_CONTAINS]->(claimFile2)`, map[string]any{
		"owner": ids["xrd-owner"], "svc": ids["svc-checkout"],
		"xrd_file": prefix + "-xrd-file", "xrd": prefix + "-xrd-irsa", "xrd_name": prefix + "-xrd-irsa",
		"cf1": prefix + "-claim-file-1", "cf2": prefix + "-claim-file-2",
		"c1": prefix + "-claim-1", "c2": prefix + "-claim-2",
		"claim1": prefix + "-claim-1", "claim2": prefix + "-claim-2",
	})
	return ids
}

func TestLiveGitOpsCrossplaneBlastRadiusAndChangeSurface(t *testing.T) {
	g := openGitopsLiveGraph(t)
	prefix := fmt.Sprintf("live12644-%d", time.Now().UnixNano())

	cleanup := func() {
		for _, label := range []string{"Repository", "File", "K8sResource", "CrossplaneXRD"} {
			g.write(t, fmt.Sprintf(`MATCH (n:%s) WHERE n.id STARTS WITH $prefix OR n.id STARTS WITH $repoPrefix DETACH DELETE n`, label),
				map[string]any{"prefix": prefix, "repoPrefix": "repository:" + prefix})
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	ids := seedGitopsLiveGraph(t, g, prefix)
	handler := &Handler{Neo4j: g, Profile: querycontract.ProfileLocalAuthoritative}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	access := querycontract.RepositoryAccessFilter{AllScopes: true}
	targetName := func(short string) string { return prefix + "-" + short }
	shortOf := func(full string) string { return strings.TrimPrefix(full, prefix+"-") }

	blast := func(targetType, target string) []map[string]any {
		t.Helper()
		rows, supported, _, _, err := handler.blastRadiusAffected(ctx, targetType, target, 51, access)
		if err != nil {
			t.Fatalf("blastRadiusAffected(%s, %s): %v", targetType, target, err)
		}
		if !supported {
			t.Fatalf("blastRadiusAffected(%s, %s): unsupported", targetType, target)
		}
		return rows
	}
	blastNames := func(targetType, target string) []string {
		t.Helper()
		names := []string{}
		for _, row := range blast(targetType, target) {
			names = append(names, shortOf(querycontract.StringVal(row, "repo")))
		}
		slices.Sort(names)
		return names
	}
	assertBlast := func(targetType, target string, want []string) {
		t.Helper()
		if got := blastNames(targetType, target); !slices.Equal(got, want) {
			t.Errorf("find_blast_radius(%s:%s) = %v, want %v", targetType, shortOf(target), got, want)
		}
	}

	// Positives: hub, provisioner, provider library, and XRD owner.
	assertBlast("repository", targetName("hub-gitops"), []string{"app-a", "app-b"})
	assertBlast("repository", targetName("tf-infra"), []string{"search-api"})
	assertBlast("repository", targetName("shared-lib"), []string{"orders-api"})
	assertBlast("repository", targetName("xrd-owner"), []string{"svc-checkout"})
	assertBlast("crossplane_xrd", targetName("xrd-irsa"), []string{"svc-checkout"})

	// F7 negatives: an app never reports its hub or its sibling; a consumer
	// never reports its provisioner or its upstream library.
	assertBlast("repository", targetName("app-a"), []string{})
	assertBlast("repository", targetName("app-b"), []string{})
	assertBlast("repository", targetName("search-api"), []string{})
	assertBlast("repository", targetName("orders-api"), []string{})
	assertBlast("repository", targetName("standalone-repo"), []string{})

	// #12670 DEPLOYS_FROM direction by evidence. Positives: a chart repo
	// impacts its consumers; a Crossplane installer impacts the package repo;
	// an ApplicationSet config repo impacts the deployed repo. Negatives: a
	// consumer never reports what it consumes, and dark edges (null, empty,
	// unknown evidence_kinds) are walked in neither direction.
	assertBlast("repository", targetName("charts"), []string{"app-a", "app-b"})
	assertBlast("repository", targetName("xp-control"), []string{"xp-pkg"})
	assertBlast("repository", targetName("xp-pkg"), []string{})
	assertBlast("repository", targetName("appset-config"), []string{"appset-app"})
	assertBlast("repository", targetName("appset-app"), []string{})
	for _, dark := range []string{"dark-null", "dark-empty", "dark-unknown", "dark-target"} {
		assertBlast("repository", targetName(dark), []string{})
	}
	// A values-only hub edge (image reference, no ArgoCD kind) is still a
	// deployer edge: the hub impacts every app it sets an image for, and no
	// app reports the hub or a sibling. A hub that reads its OWN app's base
	// via a Kustomize resource (kapp-a correlates back to khub) is a hub edge:
	// kapp-a reports neither khub nor kapp-b (F7). A consumer that is not the
	// app's hub stays a consumer (kapp-b -> kconsumer), and a correlation hop
	// before a consumer hop stays admitted (khub -> kapp-b -> kconsumer).
	assertBlast("repository", targetName("vhub"), []string{"vapp-a", "vapp-b", "vapp-c"})
	for _, app := range []string{"vapp-a", "vapp-b", "vapp-c", "kapp-a", "kconsumer"} {
		assertBlast("repository", targetName(app), []string{})
	}
	assertBlast("repository", targetName("kapp-b"), []string{"kconsumer"})
	assertBlast("repository", targetName("khub"), []string{"kapp-a", "kapp-b", "kconsumer"})

	// Two claims in svc-checkout collapse to one row on both XRD surfaces.
	for _, targetType := range []string{"repository", "crossplane_xrd"} {
		target := targetName("xrd-owner")
		if targetType == "crossplane_xrd" {
			target = targetName("xrd-irsa")
		}
		if rows := blast(targetType, target); len(rows) != 1 {
			t.Fatalf("%s blast rows = %d, want 1 deduped consumer row: %#v", targetType, len(rows), rows)
		}
	}

	changeNames := func(short string) []string {
		t.Helper()
		target := ChangeSurfaceTargetCandidate{
			ID: ids[short], Name: targetName(short), Labels: []string{"Repository"}, RepoID: ids[short],
		}
		entries, _, err := handler.FindChangeSurfaceImpactRows(ctx, target, "", 4, 50, access)
		if err != nil {
			t.Fatalf("FindChangeSurfaceImpactRows(%s): %v", short, err)
		}
		seen := map[string]struct{}{}
		for _, entry := range entries {
			seen[shortOf(querycontract.StringVal(entry, "name"))] = struct{}{}
		}
		names := make([]string, 0, len(seen))
		for name := range seen {
			names = append(names, name)
		}
		slices.Sort(names)
		return names
	}
	assertChange := func(short string, want []string) {
		t.Helper()
		if got := changeNames(short); !slices.Equal(got, want) {
			t.Errorf("find_change_surface(%s) = %v, want %v", short, got, want)
		}
	}
	assertChange("hub-gitops", []string{"app-a", "app-b"})
	assertChange("app-a", []string{})
	assertChange("app-b", []string{})
	assertChange("tf-infra", []string{"search-api"})
	assertChange("search-api", []string{})
	assertChange("shared-lib", []string{"orders-api"})
	assertChange("orders-api", []string{})
	assertChange("standalone-repo", []string{})
	assertChange("charts", []string{"app-a", "app-b"})
	assertChange("xp-control", []string{"xp-pkg"})
	assertChange("xp-pkg", []string{})
	assertChange("appset-config", []string{"appset-app"})
	assertChange("appset-app", []string{})
	for _, dark := range []string{"dark-null", "dark-empty", "dark-unknown", "dark-target"} {
		assertChange(dark, []string{})
	}
	assertChange("vhub", []string{"vapp-a", "vapp-b", "vapp-c"})
	for _, app := range []string{"vapp-a", "vapp-b", "vapp-c", "kapp-a", "kconsumer"} {
		assertChange(app, []string{})
	}
	assertChange("kapp-b", []string{"kconsumer"})
	assertChange("khub", []string{"kapp-a", "kapp-b", "kconsumer"})

	// The two claims dedup to exactly one SATISFIED_BY provenance entry.
	xrdTarget := ChangeSurfaceTargetCandidate{
		ID: ids["xrd-owner"], Name: targetName("xrd-owner"), Labels: []string{"Repository"}, RepoID: ids["xrd-owner"],
	}
	xrdEntries, _, err := handler.FindChangeSurfaceImpactRows(ctx, xrdTarget, "", 4, 50, access)
	if err != nil {
		t.Fatalf("FindChangeSurfaceImpactRows(xrd-owner): %v", err)
	}
	svcEntries := 0
	for _, entry := range xrdEntries {
		if shortOf(querycontract.StringVal(entry, "name")) != "svc-checkout" {
			t.Errorf("unexpected xrd-owner change-surface entry: %#v", entry)
			continue
		}
		svcEntries++
		if got := querycontract.StringVal(entry, "rel_type"); got != "SATISFIED_BY" {
			t.Errorf("svc-checkout provenance rel_type = %q, want only SATISFIED_BY", got)
		}
	}
	if svcEntries != 1 {
		t.Fatalf("svc-checkout change-surface entries = %d, want 1 deduped row for 2 claims: %#v", svcEntries, xrdEntries)
	}

	// PROFILE evidence: the hub blast reads stay anchored single-clause
	// traversals (no cartesian product) on the real planner.
	for name, tc := range map[string]struct{ cypher, target string }{
		"incoming":       {BlastRadiusRepositoryQuery(access), "hub-gitops"},
		"outgoing":       {BlastRadiusRepositoryOutgoingQuery(access), "hub-gitops"},
		"incoming-chart": {BlastRadiusRepositoryQuery(access), "charts"},
	} {
		cypher := tc.cypher
		hits, ops := g.profile(t, cypher, map[string]any{"target_name": targetName(tc.target), "limit": 51})
		t.Logf("PROFILE hub blast %s: dbHits=%d operators=%v", name, hits, ops)
		for _, op := range ops {
			if strings.Contains(op, "CartesianProduct") {
				t.Errorf("hub blast %s plan contains %s (unanchored): %v", name, op, ops)
			}
		}
	}
}

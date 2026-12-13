// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package topology

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	k8squery "github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// grantSeed builds a topology with production node shapes: topology nodes
// and every edge carry scope_id; KubernetesWorkload and KubernetesNamespace
// carry none; a CloudResource carries the source cloud scope_id its canonical
// writer stamps (#12427: g-cr-ebs and g-cr-ebs-foreign), or none when it was
// written before the stamp (g-cr, the legacy shape admitted only through a
// USES owner); WorkloadInstance carries repo_id; DNSRecord carries scope_id
// and owning_repo_id; RUNS_IMAGE sets resolution_mode and
// SECRETS_IAM_USES_SERVICE_ACCOUNT sets confidence.
const grantSeed = `
MERGE (ns:KubernetesNamespace {uid: 'g-ns'}) SET ns.cluster_id = 'g-c', ns.namespace = 'payments'
MERGE (w:KubernetesWorkload {uid: 'g-w'}) SET w.cluster_id = 'g-c', w.namespace = 'payments', w.name = 'web'
MERGE (pod:KubernetesWorkload {uid: 'g-pod'}) SET pod.cluster_id = 'g-c', pod.namespace = 'payments'
MERGE (svc:KubernetesService {uid: 'g-svc'}) SET svc.cluster_id = 'g-c', svc.namespace = 'payments', svc.scope_id = 'g-scope'
MERGE (svc2:KubernetesService {uid: 'g-svc2'}) SET svc2.cluster_id = 'g-c', svc2.namespace = 'payments', svc2.scope_id = 'g-scope'
MERGE (ing:KubernetesIngress {uid: 'g-ing'}) SET ing.cluster_id = 'g-c', ing.namespace = 'payments', ing.scope_id = 'g-scope'
MERGE (node:KubernetesNode {uid: 'g-node'}) SET node.cluster_id = 'g-c', node.scope_id = 'g-scope'
MERGE (app:KubernetesGitOpsApplication {uid: 'g-app'}) SET app.cluster_id = 'g-c', app.namespace = 'argocd', app.scope_id = 'g-scope'
MERGE (sa:SecretsIAMServiceAccount {uid: 'g-sa'}) SET sa.scope_id = 'g-scope'
MERGE (img:ContainerImage {uid: 'g-img'}) SET img.name = 'sha256:g', img.scope_id = 'g-registry'
MERGE (cr:CloudResource {uid: 'g-cr'}) SET cr.id = 'g-cr', cr.name = 'i-0g'
MERGE (repo:Repository {id: 'g-repo'})
MERGE (wi:WorkloadInstance {id: 'g-wi'}) SET wi.repo_id = 'g-repo'
MERGE (wi2:WorkloadInstance {id: 'g-wi2'}) SET wi2.repo_id = 'g-other'
MERGE (wi3:WorkloadInstance {id: 'g-wi3'}) SET wi3.repo_id = 'g-other'
MERGE (owned:DNSRecord {uid: 'g-dns-owned'}) SET owned.scope_id = 'g-dns-scope', owned.owning_repo_id = 'g-repo'
MERGE (scoped:DNSRecord {uid: 'g-dns-scoped'}) SET scoped.scope_id = 'g-dns-scope2', scoped.owning_repo_id = ''
MERGE (routed:DNSRecord {uid: 'g-dns-routed'}) SET routed.scope_id = 'g-foreign', routed.owning_repo_id = ''
MERGE (blocked:DNSRecord {uid: 'g-dns-blocked'}) SET blocked.scope_id = 'g-foreign', blocked.owning_repo_id = 'g-foreign-repo'
MERGE (w)-[:OWNS_WORKLOAD {scope_id: 'g-scope', evidence_source: 'reducer/kubernetes-topology', resolution_method: 'owner_reference'}]->(pod)
MERGE (svc)-[:SELECTS_POD {scope_id: 'g-scope', evidence_source: 'reducer/kubernetes-topology', resolution_method: 'selector_match'}]->(w)
MERGE (svc2)-[:SELECTS_POD {scope_id: 'g-scope', evidence_source: 'reducer/kubernetes-topology', resolution_method: 'selector_match'}]->(w)
MERGE (ing)-[:ROUTES_TO_SERVICE {scope_id: 'g-scope', evidence_source: 'reducer/kubernetes-topology', resolution_method: 'backend_ref'}]->(svc)
MERGE (ing)-[:ROUTES_TO_SERVICE {scope_id: 'g-foreign', evidence_source: 'reducer/kubernetes-topology', resolution_method: 'backend_ref'}]->(svc2)
MERGE (w)-[:SCHEDULED_ON {scope_id: 'g-scope', evidence_source: 'reducer/kubernetes-topology', resolution_method: 'node_name'}]->(node)
MERGE (node)-[:BACKED_BY {scope_id: 'g-scope', evidence_source: 'reducer/kubernetes-topology', resolution_method: 'provider_id'}]->(cr)
MERGE (wi)-[:USES]->(cr)
MERGE (wi2)-[:DEPLOYMENT_SOURCE]->(repo)
MERGE (w)-[:SECRETS_IAM_USES_SERVICE_ACCOUNT {scope_id: 'g-scope', evidence_source: 'reducer/secrets-iam', confidence: 'exact'}]->(sa)
MERGE (w)-[:RUNS_IMAGE {scope_id: 'g-scope', evidence_source: 'reducer/kubernetes-correlation', resolution_mode: 'digest'}]->(img)
MERGE (app)-[:SYNCS_RESOURCE {scope_id: 'g-scope', evidence_source: 'reducer/kubernetes-topology', resolution_method: 'tracking_id'}]->(w)
MERGE (app)-[:DEPLOYS_FROM {scope_id: 'g-scope', evidence_source: 'reducer/kubernetes-topology', resolution_method: 'repo_url'}]->(repo)
MERGE (w)-[:BINDS_LIVE_WORKLOAD {scope_id: 'g-scope', evidence_source: 'reducer/kubernetes-topology', resolution_method: 'repo_match'}]->(wi)
MERGE (w)-[:BINDS_LIVE_WORKLOAD {scope_id: 'g-scope', evidence_source: 'reducer/kubernetes-topology', resolution_method: 'repo_match'}]->(wi2)
MERGE (w)-[:BINDS_LIVE_WORKLOAD {scope_id: 'g-scope', evidence_source: 'reducer/kubernetes-topology', resolution_method: 'repo_match'}]->(wi3)
MERGE (svc)-[:EXPOSED_VIA {scope_id: 'g-scope', evidence_source: 'reducer/kubernetes-topology', resolution_method: 'hostname'}]->(owned)
MERGE (svc)-[:EXPOSED_VIA {scope_id: 'g-scope', evidence_source: 'reducer/kubernetes-topology', resolution_method: 'hostname'}]->(scoped)
MERGE (svc)-[:EXPOSED_VIA {scope_id: 'g-scope', evidence_source: 'reducer/kubernetes-topology', resolution_method: 'hostname'}]->(routed)
MERGE (svc)-[:EXPOSED_VIA {scope_id: 'g-scope', evidence_source: 'reducer/kubernetes-topology', resolution_method: 'hostname'}]->(blocked)
MERGE (routed)-[:ROUTES_TO]->(cr)
MERGE (blocked)-[:ROUTES_TO]->(cr)
MERGE (pvc:KubernetesPVC {uid: 'g-pvc'}) SET pvc.cluster_id = 'g-c', pvc.namespace = 'payments', pvc.scope_id = 'g-scope'
MERGE (pvc2:KubernetesPVC {uid: 'g-pvc2'}) SET pvc2.cluster_id = 'g-c', pvc2.namespace = 'payments', pvc2.scope_id = 'g-scope'
MERGE (ebs:CloudResource {uid: 'g-cr-ebs'}) SET ebs.id = 'g-cr-ebs', ebs.name = 'vol-0g', ebs.scope_id = 'g-cloud-scope'
MERGE (ebsf:CloudResource {uid: 'g-cr-ebs-foreign'}) SET ebsf.id = 'g-cr-ebs-foreign', ebsf.name = 'vol-0f', ebsf.scope_id = 'g-foreign-cloud'
MERGE (w)-[:MOUNTS_PVC {scope_id: 'g-scope', evidence_source: 'reducer/kubernetes-topology', resolution_method: 'claim_name'}]->(pvc)
MERGE (w)-[:MOUNTS_PVC {scope_id: 'g-scope', evidence_source: 'reducer/kubernetes-topology', resolution_method: 'claim_name'}]->(pvc2)
MERGE (pvc)-[:BACKED_BY {scope_id: 'g-scope', evidence_source: 'reducer/kubernetes-topology', resolution_method: 'volume_handle'}]->(ebs)
MERGE (pvc2)-[:BACKED_BY {scope_id: 'g-scope', evidence_source: 'reducer/kubernetes-topology', resolution_method: 'volume_handle'}]->(ebsf)`

// grantCrowd adds neighbors outside every test grant that sort ahead of the
// granted ones: 30 foreign DNS records on the Service, which outnumber the
// per-hop budget, and 501 foreign GitOps applications and Nodes bridged to
// the repository and the CloudResource, which outnumber the binding bound.
const grantCrowd = `
MATCH (svc:KubernetesService {uid: 'g-svc'}), (repo:Repository {id: 'g-repo'}), (cr:CloudResource {uid: 'g-cr'})
UNWIND range(1, 30) AS i
MERGE (d:DNSRecord {uid: 'g-a-dns-' + right('0' + toString(i), 2)})
SET d.scope_id = 'g-foreign', d.owning_repo_id = 'g-foreign-repo'
MERGE (svc)-[:EXPOSED_VIA {scope_id: 'g-scope', evidence_source: 'reducer/kubernetes-topology', resolution_method: 'hostname'}]->(d)
WITH DISTINCT repo, cr
UNWIND range(1, 501) AS i
MERGE (app:KubernetesGitOpsApplication {uid: 'g-a-app-' + toString(i)}) SET app.cluster_id = 'g-a-c', app.scope_id = 'g-foreign'
MERGE (app)-[:DEPLOYS_FROM {scope_id: 'g-foreign'}]->(repo)
MERGE (node:KubernetesNode {uid: 'g-a-node-' + toString(i)}) SET node.cluster_id = 'g-a-c', node.scope_id = 'g-foreign'
MERGE (node)-[:BACKED_BY {scope_id: 'g-foreign'}]->(cr)`

// grantLiveStore records the keys the enrichment looks up and returns one
// row per key, so a test can see which bound objects reached Postgres.
type grantLiveStore struct{ keys []k8squery.ObjectKey }

func (s *grantLiveStore) ListLiveObjects(context.Context, k8squery.ResourceFilter) ([]k8squery.ResourceRow, error) {
	return nil, nil
}

func (s *grantLiveStore) SummarizeLiveObjects(context.Context, k8squery.ResourceSummaryFilter) (k8squery.ResourceSummary, error) {
	return k8squery.ResourceSummary{}, nil
}

func (s *grantLiveStore) LookupLiveObjects(_ context.Context, l k8squery.LiveObjectLookup) ([]k8squery.ResourceRow, error) {
	s.keys = append(s.keys, l.Keys...)
	rows := make([]k8squery.ResourceRow, 0, len(l.Keys))
	for _, k := range l.Keys {
		rows = append(rows, k8squery.ResourceRow{ObjectID: k.ObjectID, ClusterID: k.ClusterID})
	}
	return rows, nil
}

func seedGrantTopology(t *testing.T) *liveRunner {
	t.Helper()
	ctx := context.Background()
	runner := openLiveRunner(t)
	if err := graph.EnsureSchema(ctx, runner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("graph.EnsureSchema: %v", err)
	}
	cleanup := func() {
		_ = runner.Execute(context.Background(), sourcecypher.Statement{
			Cypher: `MATCH (n) WHERE n.uid STARTS WITH 'g-' OR n.id STARTS WITH 'g-' DETACH DELETE n`,
		})
	}
	t.Cleanup(cleanup)
	cleanup()
	for _, stmt := range []string{grantSeed, grantCrowd, "CALL db.prepareForReplanning()"} {
		if err := runner.Execute(ctx, sourcecypher.Statement{Cypher: stmt}); err != nil {
			t.Fatalf("seed grant topology: %v", err)
		}
	}
	return runner
}

func scopedRequest(scopes, repos []string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/api/v0/kubernetes/topology/g-w", nil)
	return req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
		Mode: auth.AuthModeScoped, TenantID: "t", AllowedScopeIDs: scopes, AllowedRepositoryIDs: repos,
	}))
}

type sectionWant struct {
	shown    []string
	withheld int
}

// TestKubernetesTopologyGrantLive proves on live Neo4j, with production node
// shapes, that the topology grant admits each neighbor by its real ownership
// contract before the per-hop LIMIT: Workload and Namespace neighbors through
// the anchor's cluster scope, CloudResource through its stamped source cloud
// scope_id (matched against the scope half of the grant only) or a granted
// USES owner, never the Kubernetes bridge edge's scope, each DNSRecord arm, the WorkloadInstance DEPLOYMENT_SOURCE rescue,
// and a granted neighbor never starved by ungranted ones that sort first.
// grant_filtered counts distinct withheld neighbors: an Ingress with one
// granted and one foreign path is shown, not counted.
func TestKubernetesTopologyGrantLive(t *testing.T) {
	runner := seedGrantTopology(t)
	reader := k8squery.GraphTopologyReader{Graph: liveGraphQuery{runner}}
	anchor := k8squery.ResourceRow{ObjectID: "g-w", ClusterID: "g-c", Namespace: "payments", Kind: "Deployment", Name: "web"}
	for name, tc := range map[string]struct {
		scopes, repos []string
		want          map[string]sectionWant
	}{
		"cluster scope and repo grant": {
			scopes: []string{"g-scope"}, repos: []string{"g-repo"},
			want: map[string]sectionWant{
				k8squery.SectionOwnership: {shown: []string{"g-ns", "g-pod"}},
				k8squery.SectionTraffic:   {shown: []string{"g-dns-owned", "g-dns-routed", "g-ing", "g-svc", "g-svc2"}, withheld: 32},
				k8squery.SectionCompute:   {shown: []string{"g-cr", "g-node"}},
				k8squery.SectionStorage:   {shown: []string{"g-pvc", "g-pvc2"}, withheld: 2},
				k8squery.SectionSecretIAM: {shown: []string{"g-sa"}},
				k8squery.SectionGitOpsCode: {
					shown: []string{"g-app", "g-img", "g-repo", "g-wi", "g-wi2"}, withheld: 1,
				},
			},
		},
		"cluster scope only": {
			scopes: []string{"g-scope"},
			want: map[string]sectionWant{
				k8squery.SectionOwnership:  {shown: []string{"g-ns", "g-pod"}},
				k8squery.SectionTraffic:    {shown: []string{"g-ing", "g-svc", "g-svc2"}, withheld: 34},
				k8squery.SectionCompute:    {shown: []string{"g-node"}, withheld: 1},
				k8squery.SectionStorage:    {shown: []string{"g-pvc", "g-pvc2"}, withheld: 2},
				k8squery.SectionSecretIAM:  {shown: []string{"g-sa"}},
				k8squery.SectionGitOpsCode: {shown: []string{"g-app", "g-img"}, withheld: 4},
			},
		},
		// #12427: the CloudResource's own source cloud scope admits it; a
		// foreign-scope one stays withheld, and the legacy g-cr with no
		// scope_id and no granted USES owner stays withheld.
		"cluster and cloud scope": {
			scopes: []string{"g-scope", "g-cloud-scope"},
			want: map[string]sectionWant{
				k8squery.SectionCompute: {shown: []string{"g-node"}, withheld: 1},
				k8squery.SectionStorage: {shown: []string{"g-cr-ebs", "g-pvc", "g-pvc2"}, withheld: 1},
			},
		},
		// The scope arm reads only the scope half of the grant, as the
		// Postgres cloud read model does: a repository grant whose id equals
		// a cloud scope id does not admit that scope's CloudResource.
		"cloud scope id as repository grant": {
			scopes: []string{"g-scope"}, repos: []string{"g-cloud-scope"},
			want: map[string]sectionWant{
				k8squery.SectionStorage: {shown: []string{"g-pvc", "g-pvc2"}, withheld: 2},
			},
		},
		"cluster and DNS scope": {
			scopes: []string{"g-scope", "g-dns-scope2"},
			want: map[string]sectionWant{
				k8squery.SectionTraffic: {shown: []string{"g-dns-scoped", "g-ing", "g-svc", "g-svc2"}, withheld: 33},
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			result, _, err := k8squery.BuildTopologyPage(scopedRequest(tc.scopes, tc.repos), reader, anchor, k8squery.TopologySectionLimit, 0)
			if err != nil {
				t.Fatalf("BuildTopologyPage: %v", err)
			}
			for section, want := range tc.want {
				got := result.Sections[section]
				ids := make([]string, 0, len(got.Neighbors))
				for _, n := range got.Neighbors {
					ids = append(ids, n.ID)
				}
				sort.Strings(ids)
				if !equalStrings(ids, want.shown) || got.GrantFiltered != want.withheld || got.Truncated {
					t.Errorf("%s shown=%v grant_filtered=%d truncated=%v, want shown=%v grant_filtered=%d truncated=false",
						section, ids, got.GrantFiltered, got.Truncated, want.shown, want.withheld)
				}
			}
		})
	}

	result, _, err := k8squery.BuildTopologyPage(httptest.NewRequest(http.MethodGet, "/", nil), reader, anchor, k8squery.TopologySectionLimit, 0)
	if err != nil {
		t.Fatalf("BuildTopologyPage unscoped: %v", err)
	}
	traffic := result.Sections[k8squery.SectionTraffic]
	if !traffic.Truncated || traffic.Count != k8squery.TopologySectionLimit || traffic.GrantFiltered != 0 {
		t.Fatalf("unscoped traffic = count %d truncated %v grant_filtered %d, want a capped, unfiltered section",
			traffic.Count, traffic.Truncated, traffic.GrantFiltered)
	}
	for _, n := range result.Sections[k8squery.SectionGitOpsCode].Neighbors {
		if n.ID == "g-img" && n.ResolutionMethod != "digest" {
			t.Errorf("RUNS_IMAGE resolution_method = %q, want digest", n.ResolutionMethod)
		}
	}
	for _, n := range result.Sections[k8squery.SectionSecretIAM].Neighbors {
		if n.ID == "g-sa" && n.ResolutionMethod != "exact" {
			t.Errorf("SECRETS_IAM_USES_SERVICE_ACCOUNT resolution_method = %q, want exact", n.ResolutionMethod)
		}
	}
}

// TestKubernetesLiveBindingGrantLive proves on live Neo4j that the repo and
// bridge-target bindings apply the caller's scope grant before their
// RepoBindingMaxObjects bound: 501 objects in a foreign cluster never evict
// the caller's objects and never report a truncated binding, and a scoped
// caller whose grant excludes the repository reads no binding at all.
func TestKubernetesLiveBindingGrantLive(t *testing.T) {
	runner := seedGrantTopology(t)
	reader := k8squery.GraphTopologyReader{Graph: liveGraphQuery{runner}}
	ctx := context.Background()
	scopeAndRepo := k8squery.ResourceGrant{AllowedScopeIDs: []string{"g-scope"}, AllowedRepositoryIDs: []string{"g-repo"}}

	store := &grantLiveStore{}
	section, err := k8squery.LiveEnricher{Store: store, Binder: reader}.ForRepository(ctx, "g-repo", scopeAndRepo)
	if err != nil {
		t.Fatalf("ForRepository: %v", err)
	}
	if got := keyIDs(store.keys); !equalStrings(got, []string{"g-app", "g-w"}) || section.BindingTruncated {
		t.Fatalf("ForRepository looked up %d keys (%v) binding_truncated=%v, want [g-app g-w] untruncated", len(got), head(got), section.BindingTruncated)
	}

	store = &grantLiveStore{}
	section, err = k8squery.LiveEnricher{Store: store, Binder: reader}.ForRepository(ctx, "g-repo",
		k8squery.ResourceGrant{AllowedScopeIDs: []string{"g-scope"}})
	if err != nil || section.Status != k8squery.LiveSectionNotGranted || len(store.keys) != 0 {
		t.Fatalf("ungranted repo: status=%s keys=%v err=%v, want not_granted and no lookup", section.Status, store.keys, err)
	}

	store = &grantLiveStore{}
	section, err = k8squery.LiveEnricher{Store: store, TargetBinder: reader}.ForGraphTarget(ctx, []string{"CloudResource"}, "g-cr",
		k8squery.ResourceGrant{AllowedScopeIDs: []string{"g-scope"}})
	if err != nil {
		t.Fatalf("ForGraphTarget: %v", err)
	}
	if got := keyIDs(store.keys); !equalStrings(got, []string{"g-node"}) || section.BindingTruncated {
		t.Fatalf("ForGraphTarget looked up %d keys (%v) binding_truncated=%v, want [g-node] untruncated", len(got), head(got), section.BindingTruncated)
	}
}

func keyIDs(keys []k8squery.ObjectKey) []string {
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k.ObjectID)
	}
	sort.Strings(out)
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// head returns at most the first five ids, to keep a failure readable.
func head(ids []string) []string {
	if len(ids) > 5 {
		return ids[:5]
	}
	return ids
}

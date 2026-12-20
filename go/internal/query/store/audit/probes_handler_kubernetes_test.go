// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	dbsql "database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// kubernetesLiveHandlerProbes drives the live Kubernetes family
// (kubernetes.resources.list, kubernetes.resources.summary,
// kubernetes.topology.get) through the production-wired KubernetesHandler
// (#11212).
//
// The repository-bound variants send canonicalProbeRepo so the graph repo
// binder runs (and nameSelectorProbes derives its name-selector variant);
// the topology anchor-found variant seeds one live-object row so the handler
// walks past its anchor lookup into the graph neighborhood reads.
func kubernetesLiveHandlerProbes() []handlerProbe {
	get := func(capability, variant, target string) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, wiredKubernetesHandler(sql, graph), target, "")
		}}
	}
	const everyFilter = "cluster_id=c&namespace=ns&kind=Pod&q=web&image_ref=registry/app:1" +
		"&service_account=sa&node_name=n&workload_id=w&environment=prod&label=app=web"
	return []handlerProbe{
		get("kubernetes.resources.list", "browse", "/api/v0/kubernetes/resources?limit=10"),
		get("kubernetes.resources.list", "every filter",
			"/api/v0/kubernetes/resources?limit=10&"+everyFilter),
		get("kubernetes.resources.list", "repository bound",
			"/api/v0/kubernetes/resources?limit=10&repo_id="+canonicalProbeRepo),
		get("kubernetes.resources.summary", "group by kind",
			"/api/v0/kubernetes/resources/summary?limit=10&group_by=kind"),
		get("kubernetes.resources.summary", "group by environment, every filter",
			"/api/v0/kubernetes/resources/summary?limit=10&offset=5&group_by=environment&"+everyFilter),
		get("kubernetes.resources.summary", "repository bound",
			"/api/v0/kubernetes/resources/summary?limit=10&group_by=kind&repo_id="+canonicalProbeRepo),
		get("kubernetes.topology.get", "anchor not found",
			"/api/v0/kubernetes/topology/obj-1?limit=10"),
		get("kubernetes.topology.get", "anchor by cluster",
			"/api/v0/kubernetes/topology/obj-1?cluster_id=c&limit=10&offset=5"),
		{
			"kubernetes.topology.get", "anchor found",
			func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
				sql.Rows = canned(cannedRead{"FROM kubernetes_live_objects_current", row(
					"obj-1", "c", "ns", "Deployment", "apps/v1", "web", "{}",
					dbsql.NullInt32{}, dbsql.NullInt32{}, "",
					array.StringArray{}, "", "", array.StringArray{}, array.StringArray{},
					"", "", "", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), "scope:a",
				)})
				return serve(ctx, wiredKubernetesHandler(sql, graph), "/api/v0/kubernetes/topology/obj-1?limit=10", "")
			},
		},
	}
}

// TestKubernetesLiveHandlerProbesCatchUndeclaredRead is the seeded RED/GREEN
// pair for the live Kubernetes family (#11212). RED: each capability fails a
// planted declaration missing a store its route reads (the live-object read
// table on every route, and the graph on the repository binder and the
// topology neighborhood). GREEN: the matrix declarations pass the family
// probes as measured.
func TestKubernetesLiveHandlerProbesCatchUndeclaredRead(t *testing.T) {
	declared := declaredStores(t)
	probes := kubernetesLiveHandlerProbes()
	measured := measureProbes(probes)
	liveTable := audit.ReadTablePrefix + "kubernetes_live_objects_current"
	drops := []struct{ capability, store string }{
		{"kubernetes.resources.list", liveTable},
		{"kubernetes.resources.list", audit.StoreGraph},
		{"kubernetes.resources.summary", liveTable},
		{"kubernetes.resources.summary", audit.StoreGraph},
		{"kubernetes.topology.get", liveTable},
		{"kubernetes.topology.get", audit.StoreGraph},
	}
	for _, d := range drops {
		planted := map[string][]string{}
		for capability, stores := range declared {
			planted[capability] = stores
		}
		planted[d.capability] = withoutStore(declared[d.capability], d.store)
		if !slices.ContainsFunc(problemsNaming(handlerProbeProblemsOf(planted, map[string]bool{}, probes, measured), d.capability), func(p string) bool {
			return strings.Contains(p, d.store)
		}) {
			t.Errorf("RED: %s without %s passes its probes", d.capability, d.store)
		}
	}
	green := handlerProbeProblemsOf(declared, noStoreCapabilities(), probes, measured)
	for _, d := range drops {
		for _, problem := range problemsNaming(green, d.capability) {
			t.Errorf("GREEN: %s", problem)
		}
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// correlationEvidenceHandlerProbes drives the correlation and evidence
// singletons (freshness.generation_lifecycle, kubernetes.correlations.list,
// observability.coverage.correlations.list, work_item.evidence.list) through
// their production-wired handlers (#11212). Both correlation routes require a
// limit and at least one anchor filter; the work-item evidence route requires
// a limit; the generation lifecycle route 404s an unmatched scope selector
// after its read, so the read still records.
func correlationEvidenceHandlerProbes() []handlerProbe {
	get := func(capability, variant, target string, build func(*audit.Recorder, *audit.GraphRecorder) mounter) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, build(sql, graph), target, "")
		}}
	}
	freshMount := func(sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
		return wiredFreshnessHandler(sql, false)
	}
	kubeMount := func(sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
		return wiredKubernetesHandler(sql, graph)
	}
	coverageMount := func(sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
		return wiredObservabilityCoverageHandler(sql)
	}
	workItemMount := func(sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
		return wiredWorkItemHandler(sql)
	}
	const (
		lifecycle = "freshness.generation_lifecycle"
		kube      = "kubernetes.correlations.list"
		coverage  = "observability.coverage.correlations.list"
		workItem  = "work_item.evidence.list"
	)
	return []handlerProbe{
		get(lifecycle, "browse", "/api/v0/freshness/generations?limit=10", freshMount),
		get(lifecycle, "scope anchored, every filter, later page",
			"/api/v0/freshness/generations?scope_id=scope:a&repository=repository:r"+
				"&collector_kind=git&source_system=github&generation_id=gen:a&status=active&limit=10&offset=5", freshMount),
		get(kube, "cluster anchored", "/api/v0/kubernetes/correlations?cluster_id=cluster:c&limit=10", kubeMount),
		get(kube, "every filter, keyset page",
			"/api/v0/kubernetes/correlations?scope_id=scope:a&cluster_id=cluster:c&workload_object_id=w"+
				"&namespace=ns&image_ref=registry/app:1&source_digest=sha256:d&outcome=exact&drift_kind=image"+
				"&after_correlation_id=fact:1&limit=10", kubeMount),
		get(coverage, "provider anchored", "/api/v0/observability/coverage/correlations?provider=grafana&limit=10", coverageMount),
		get(coverage, "every filter, keyset page",
			"/api/v0/observability/coverage/correlations?scope_id=scope:a&provider=grafana&coverage_signal=metrics"+
				"&observability_object_ref=ref&target_uid=uid&target_service_ref=svc&outcome=exact"+
				"&coverage_status=covered&source_class=declared&resource_class=workload"+
				"&after_correlation_id=fact:1&limit=10", coverageMount),
		get(workItem, "scope anchored", "/api/v0/work-items/evidence?scope_id=scope:a&limit=10", workItemMount),
		get(workItem, "every filter, keyset page",
			"/api/v0/work-items/evidence?scope_id=scope:a&project_key=P&work_item_key=P-1"+
				"&provider_work_item_id=1&url_fingerprint=fp&after_fact_id=fact:1&limit=10", workItemMount),
	}
}

// TestCorrelationEvidenceHandlerProbesCatchUndeclaredRead is the seeded
// RED/GREEN pair for the correlation and evidence singletons (#11212). RED:
// each capability fails a planted declaration missing a store its route reads
// (every declared store on the lifecycle route, the reducer fact token on
// both correlation routes, and the collector fact token on the work-item
// evidence route). GREEN: the matrix declarations pass the family
// probes as measured.
func TestCorrelationEvidenceHandlerProbesCatchUndeclaredRead(t *testing.T) {
	declared := declaredStores(t)
	probes := correlationEvidenceHandlerProbes()
	measured := measureProbes(probes)
	drops := []struct{ capability, store string }{
		{"freshness.generation_lifecycle", audit.ReadTablePrefix + "scope_generations"},
		{"freshness.generation_lifecycle", audit.ReadTablePrefix + "fact_work_items"},
		{"freshness.generation_lifecycle", audit.ReadTablePrefix + "ingestion_scopes"},
		{"freshness.generation_lifecycle", audit.StoreFactRecordsCollector},
		{"kubernetes.correlations.list", audit.StoreFactRecordsReducer},
		{"observability.coverage.correlations.list", audit.StoreFactRecordsReducer},
		{"work_item.evidence.list", audit.StoreFactRecordsCollector},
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

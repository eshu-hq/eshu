// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// hitRow is one graph row wide enough for the handler row decoders to accept as
// an entity, a workload, a repository, a service or a count. Every key a
// handler reads and finds missing decodes to its zero value, so one row serves
// every route; the probe cares which statements the handler issues after the
// hit, not what it answers.
func hitRow() map[string]any {
	return map[string]any{
		"id": "e1", "uid": "e1", "name": "handle", "labels": []any{"Function"},
		"file_path": "a.go", "relative_path": "a.go", "repo_id": "repository:r", "repo_name": "r",
		"language": "go", "start_line": int64(1), "end_line": int64(2), "complexity": int64(3),
		"outgoing_count": int64(1), "incoming_count": int64(1), "total_relationships": int64(2),
		"outgoing": []any{}, "incoming": []any{}, "count": int64(1), "total": int64(1),
	}
}

// withGraphHit returns the probe with its graph recorder answering every
// statement with one hitRow. The no-row probes stop a handler at its first
// lookup; this variant walks it past that lookup into the reads a found entity
// triggers (a content metadata hydration, a service evidence load, a repository
// identity lookup), which a no-row probe never audits.
func withGraphHit(p handlerProbe) handlerProbe {
	return handlerProbe{p.capability, p.variant + ", graph hit", func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
		graph.Rows = func(string) []map[string]any { return []map[string]any{hitRow()} }
		return p.run(ctx, sql, graph)
	}}
}

// graphHitProbes derives one graph-hit variant for every base handler probe.
func graphHitProbes(base []handlerProbe) []handlerProbe {
	out := make([]handlerProbe, 0, len(base))
	for _, p := range base {
		out = append(out, withGraphHit(p))
	}
	return out
}

const (
	// canonicalProbeRepo is the repository id the handler probes send. It
	// looks canonical, so the selector resolver accepts it without a lookup.
	canonicalProbeRepo = "repository:r"
	// nameProbeRepo is a repository name, the shape an MCP caller sends (the
	// router's own stand-in argument is "<repo_id>"). The resolver looks it up in
	// the content catalog and, with no catalog match, in the graph.
	nameProbeRepo = "eshu"
)

// nameSelectorKey carries a *bool in a probe's context. serve then sends
// nameProbeRepo wherever the probe names canonicalProbeRepo and sets the bool
// when it replaced one.
type nameSelectorKey struct{}

// withNameSelector returns the probe with its repository selector sent as a
// repository name. The SQL recorder answers the content catalog lookup with no
// match, so the resolver falls back to its graph lookup
// (selector.ResolveExactForAccess): a capability whose routes accept a
// repository selector reads the graph, and must declare it, even when its
// answer comes from content.
func withNameSelector(p handlerProbe) handlerProbe {
	return handlerProbe{p.capability, p.variant + ", name selector", func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
		return p.run(context.WithValue(ctx, nameSelectorKey{}, new(bool)), sql, graph)
	}}
}

// nameSelectorProbes derives one name-selector variant for every base probe
// whose request names canonicalProbeRepo.
func nameSelectorProbes(base []handlerProbe) []handlerProbe {
	var out []handlerProbe
	for _, p := range base {
		renamed := false
		p.run(context.WithValue(context.Background(), nameSelectorKey{}, &renamed), &audit.Recorder{}, &audit.GraphRecorder{})
		if renamed {
			out = append(out, withNameSelector(p))
		}
	}
	return out
}

// hitProbes drives the routes whose extra stores sit behind one request shape
// or one found row that the base probes and the generic graph-hit variants do
// not reach: a single-entity complexity lookup, a change surface for changed
// paths, and an environment compare whose workload resolves.
func hitProbes() []handlerProbe {
	changed := func(capability, variant, target, body string) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, impactMount(sql, graph), target, body)
		}}
	}
	workload := func() handlerProbe {
		return handlerProbe{"platform_impact.environment_compare", "workload found", func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			graph.Rows = func(string) []map[string]any {
				return []map[string]any{{"id": "w", "name": "svc", "kind": "service", "repo_id": "repository:r"}}
			}
			return serve(ctx, compareMount(sql, graph), "/api/v0/compare/environments", `{"workload_id":"w","left":"a","right":"b"}`)
		}}
	}
	complexity := handlerProbe{"code_quality.complexity", "entity found", func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
		graph.Rows = func(string) []map[string]any { return []map[string]any{hitRow()} }
		return serve(ctx, wiredCodeHandler(sql, graph, ""), "/api/v0/code/complexity", `{"entity_id":"e1"}`)
	}}
	const impactRoot = "/api/v0/impact/"
	return []handlerProbe{
		complexity,
		workload(),
		changed("platform_impact.change_surface", "changed paths", impactRoot+"change-surface/investigate", `{"repo_id":"repository:r","changed_paths":["a.go"]}`),
		changed("platform_impact.pre_change", "changed paths", impactRoot+"pre-change", `{"repo_id":"repository:r","changed_paths":["a.go"]}`),
		changed("platform_impact.developer_change_plan", "changed paths", impactRoot+"developer-change-plan", `{"repo_id":"repository:r","changed_paths":["a.go"]}`),
	}
}

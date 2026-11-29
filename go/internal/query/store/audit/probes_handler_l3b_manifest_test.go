// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"database/sql/driver"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/manifest"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

const manifestCapability = "manifest.dependencies.list"

// The generations the seeded manifest read walks: the scope's active delta and
// the full generation it was diffed over.
const (
	manifestDeltaGeneration = "generation:delta"
	manifestBaseGeneration  = "generation:base"
	manifestBaseCommit      = "commit:base"
)

// manifestSQLFragments identify each statement the manifest dependency read
// can issue, by text the production query carries
// (active_repository_manifest_dependency.go, delta_overlay.go,
// delta_overlay_query.go, delta_union_base.go). The base page is the active
// page text with the delta overlay base join, which aliases active_delta.
var manifestSQLFragments = struct {
	activePage, basePage, targets, baseLookup, pruneProbe, freshness, overlayInputs string
}{
	activePage:    "WHERE fact.fact_kind = 'content_entity'",
	basePage:      "active_delta",
	targets:       "WHERE active.is_delta = true",
	baseLookup:    "AS target(scope_id, union_base_commit_sha)",
	pruneProbe:    "generation_retention_events",
	freshness:     "LEFT JOIN scope_generations AS generation",
	overlayInputs: "AS target(scope_id, generation_id)",
}

// manifestDeltaAnswer seeds the rows that walk the manifest read through the
// delta overlay: the scope's active generation is a delta with a recorded
// baseline, the base lookup finds the full generation at that commit with
// baseStatus, the base page holds one declared dependency, and the overlay
// inputs return the delta's repository fact marked delta_generation, so the
// base row is overlaid and served. The active page answers empty (the delta
// touched no manifest), which is why only the base page reaches the scope. A
// superseded base also runs the retention prune probe, which answers that
// nothing was pruned.
func manifestDeltaAnswer(baseStatus string) sqlAnswer {
	observed := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	fact := func(id, generation, kind, key string, payload string) []driver.Value {
		return []driver.Value{
			id, canonicalProbeRepo, generation, kind, key, "1.0.0", "git", int64(1),
			"exact", "git", key, "", "", observed, false, []byte(payload),
		}
	}
	return func(query string) [][]driver.Value {
		f := manifestSQLFragments
		switch {
		case strings.Contains(query, f.targets):
			return [][]driver.Value{{
				canonicalProbeRepo, manifestDeltaGeneration, manifestBaseCommit, "",
				`["` + manifestBaseGeneration + `"]`,
			}}
		case strings.Contains(query, f.baseLookup):
			return [][]driver.Value{{canonicalProbeRepo, manifestBaseGeneration, baseStatus}}
		case strings.Contains(query, f.activePage) && strings.Contains(query, f.basePage):
			return [][]driver.Value{fact("fact:dep", manifestBaseGeneration, "content_entity", "key:dep",
				`{"entity_type":"Variable","entity_name":"left-pad","relative_path":"package.json",`+
					`"entity_metadata":{"config_kind":"dependency","package_manager":"npm","version":"^1.0.0"}}`)}
		case strings.Contains(query, f.freshness):
			return [][]driver.Value{{manifestDeltaGeneration, "active", observed}}
		case strings.Contains(query, f.overlayInputs):
			return [][]driver.Value{fact("fact:repo", manifestDeltaGeneration, "repository", "key:repo",
				`{"delta_generation":true,"repo_path":"/repo","delta_relative_paths":["README.md"]}`)}
		}
		return nil
	}
}

// wiredManifestDependenciesHandlerAnswering is wiredManifestDependenciesHandler
// over a recordingDBAnswering handle: the same production adapter over a
// *sql.DB (its FactStore is unexported, so the handle is the only seam), with
// answer seeding the rows the delta overlay statements need.
func wiredManifestDependenciesHandlerAnswering(sql *audit.Recorder, answer sqlAnswer) *manifest.Handler {
	return &manifest.Handler{Store: manifest.NewPostgresManifestDependencyStore(recordingDBAnswering(sql, answer), nil, nil)}
}

// manifestDependencyHandlerProbes drives GET /api/v0/repository/manifest-dependencies,
// the only route of manifest.dependencies.list (it has no MCP tool). Every
// shape the handler accepts runs on an empty database: runtime dependencies,
// dev dependencies included, and a keyset cursor. Two seeded probes walk an
// active delta scope through the delta overlay: one whose base is the active
// full generation, and one whose base is superseded, which adds the retention
// prune probe before the overlay inputs read.
func manifestDependencyHandlerProbes() []handlerProbe {
	empty := func(variant, query string) handlerProbe {
		return handlerProbe{manifestCapability, variant, func(ctx context.Context, sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
			return serve(ctx, wiredManifestDependenciesHandler(sql), "/api/v0/repository/manifest-dependencies?"+query, "")
		}}
	}
	delta := func(variant, baseStatus string) handlerProbe {
		return handlerProbe{manifestCapability, variant, func(ctx context.Context, sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
			return serve(ctx, wiredManifestDependenciesHandlerAnswering(sql, manifestDeltaAnswer(baseStatus)),
				"/api/v0/repository/manifest-dependencies?repository_id="+canonicalProbeRepo+"&include_dev_dependencies=true", "")
		}}
	}
	repo := "repository_id=" + canonicalProbeRepo
	return []handlerProbe{
		empty("runtime dependencies", repo),
		empty("dev dependencies included", repo+"&include_dev_dependencies=true&limit=10"),
		empty("keyset cursor", repo+"&after_observed_at=2026-11-29T12:00:00Z&after_fact_id=fact:a"),
		delta("delta scope, active base", "active"),
		delta("delta scope, superseded base", "superseded"),
	}
}

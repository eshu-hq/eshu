// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestKubernetesLiveObjectsCurrentMigrationShape pins migration 466 (#12230):
// the kubernetes_live_objects_current table keyed by (cluster_id, object_id),
// its scope cascade, its fencing column, and every read index the #12232
// fleet Kubernetes object surfaces filter on.
func TestKubernetesLiveObjectsCurrentMigrationShape(t *testing.T) {
	t.Parallel()

	var found *Definition
	for _, def := range BootstrapDefinitions() {
		if def.Name == "kubernetes_live_objects_current" {
			d := def
			found = &d
		}
	}
	if found == nil {
		t.Fatal("BootstrapDefinitions() has no kubernetes_live_objects_current migration")
	}

	code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(found.SQL, ""))
	code = sqlWhitespacePattern.ReplaceAllString(code, " ")
	code = strings.ReplaceAll(code, "( ", "(")
	code = strings.ReplaceAll(code, " )", ")")

	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS kubernetes_live_objects_current (",
		"scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE",
		"fencing_token BIGINT NOT NULL DEFAULT 0",
		"labels JSONB NOT NULL DEFAULT '{}'::jsonb",
		"metadata_summary JSONB NOT NULL DEFAULT '{}'::jsonb",
		"observed_at TIMESTAMPTZ NOT NULL",
		"PRIMARY KEY (cluster_id, object_id)",
		"ON kubernetes_live_objects_current (cluster_id, namespace, kind, name, object_id);",
		"ON kubernetes_live_objects_current (scope_id, cluster_id, object_id);",
		"ON kubernetes_live_objects_current (kind, name, object_id);",
		"ON kubernetes_live_objects_current (service_account) WHERE service_account <> '';",
		"ON kubernetes_live_objects_current (node_name) WHERE node_name <> '';",
		"ON kubernetes_live_objects_current (owning_repo_id) WHERE owning_repo_id <> '';",
		"ON kubernetes_live_objects_current (workload_id) WHERE workload_id <> '';",
		"ON kubernetes_live_objects_current (argocd_app) WHERE argocd_app <> '';",
		"ON kubernetes_live_objects_current USING GIN (labels jsonb_path_ops);",
		"ON kubernetes_live_objects_current USING GIN (image_refs);",
		"ON kubernetes_live_objects_current USING GIN (hostnames);",
		"ON kubernetes_live_objects_current USING GIN (lb_hostnames);",
	} {
		if !strings.Contains(code, want) {
			t.Errorf("migration SQL missing %q", want)
		}
	}
	// The table is a metadata-only read model: no column may be named for
	// raw Secret or ConfigMap payloads or annotations.
	for _, forbidden := range []string{" data ", "string_data", "annotations", "secret_value"} {
		if strings.Contains(strings.ToLower(code), forbidden) {
			t.Errorf("migration SQL must not declare a %q column", strings.TrimSpace(forbidden))
		}
	}
}

// TestKubernetesLiveObjectsCurrentReadIndexMigrationShape pins migration 471
// (#12232): the environment browse, node instance type, per-cluster freshness,
// and name trigram indexes the fleet Kubernetes resource reads EXPLAIN against.
func TestKubernetesLiveObjectsCurrentReadIndexMigrationShape(t *testing.T) {
	t.Parallel()

	var found *Definition
	for _, def := range BootstrapDefinitions() {
		if def.Name == "kubernetes_live_objects_current_read_idx" {
			d := def
			found = &d
		}
	}
	if found == nil {
		t.Fatal("BootstrapDefinitions() has no kubernetes_live_objects_current_read_idx migration")
	}
	code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(found.SQL, ""))
	code = sqlWhitespacePattern.ReplaceAllString(code, " ")
	for _, want := range []string{
		"kubernetes_live_objects_current_environment_browse_idx ON kubernetes_live_objects_current (environment, cluster_id, namespace, kind, name, object_id) WHERE environment <> '';",
		"kubernetes_live_objects_current_node_instance_type_idx ON kubernetes_live_objects_current (node_instance_type) WHERE node_instance_type <> '';",
		"kubernetes_live_objects_current_cluster_observed_idx ON kubernetes_live_objects_current (cluster_id, observed_at DESC);",
		"kubernetes_live_objects_current_object_idx ON kubernetes_live_objects_current (object_id);",
		"kubernetes_live_objects_current_name_trgm_idx ON kubernetes_live_objects_current USING gin (name gin_trgm_ops);",
	} {
		if !strings.Contains(code, want) {
			t.Errorf("migration 471 SQL missing %q", want)
		}
	}
	if strings.Contains(code, "CONCURRENTLY") {
		t.Error("migration 471 holds several statements and must not use CONCURRENTLY")
	}
}

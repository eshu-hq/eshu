// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
)

// seedRuntimeFilterPruneCorpus writes the ruling's seed matrix into the
// proof transaction: exact and padded scalars, array and string entity
// keys, the overlap row (padded workload_id plus an exact entity_keys
// entry), rows with absent keys, a tombstone, a superseded-generation row,
// environment rows the pruned dimension must ignore, and a second scope
// for grant tests.
func seedRuntimeFilterPruneCorpus(t *testing.T, ctx context.Context, tx *sql.Tx) {
	t.Helper()
	scopes := []struct {
		scopeID      string
		generationID string
	}{
		{scopeID: "scope:11493:a", generationID: "generation:11493:a:active"},
		{scopeID: "scope:11493:b", generationID: "generation:11493:b:active"},
	}
	for _, scope := range scopes {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload
) VALUES ($1, 'synthetic', 'synthetic', $1, 'synthetic', $1, NOW(), NOW(), 'active', '{}'::jsonb)`,
			scope.scopeID,
		); err != nil {
			t.Fatalf("insert scope %s: %v", scope.scopeID, err)
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at,
  status, activated_at, payload
) VALUES ($1, $2, 'synthetic', NOW(), NOW(), 'active', NOW(), '{}'::jsonb)`,
			scope.generationID,
			scope.scopeID,
		); err != nil {
			t.Fatalf("insert generation %s: %v", scope.generationID, err)
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`,
			scope.generationID,
			scope.scopeID,
		); err != nil {
			t.Fatalf("activate generation %s: %v", scope.generationID, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at,
  status, superseded_at, payload
) VALUES ('generation:11493:a:stale', 'scope:11493:a', 'synthetic', NOW(), NOW(), 'superseded', NOW(), '{}'::jsonb)`); err != nil {
		t.Fatalf("insert stale generation: %v", err)
	}

	insert := func(factID, scopeID, generationID, factKind string, tombstone bool, payload map[string]any) {
		t.Helper()
		payloadJSON, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal fact %s: %v", factID, err)
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  source_system, source_fact_key, observed_at, ingested_at,
  is_tombstone, payload, domain_family
) VALUES ($1, $2, $3, $4, $1, 'synthetic', $1, NOW(), NOW(), $5, $6::jsonb, fact_domain_family($4))`,
			factID, scopeID, generationID, factKind, tombstone, string(payloadJSON),
		); err != nil {
			t.Fatalf("insert fact %s: %v", factID, err)
		}
	}
	const (
		workloadKind = "reducer_workload_identity"
		serviceKind  = "reducer_service_catalog_correlation"
		envKind      = "reducer_ci_cd_run_correlation"
		scopeA       = "scope:11493:a"
		genA         = "generation:11493:a:active"
		scopeB       = "scope:11493:b"
		genB         = "generation:11493:b:active"
		repoMain     = "repository:11493:main"
	)
	workload := func(factID string, payload map[string]any) {
		t.Helper()
		payload["repository_id"] = repoMain
		insert(factID, scopeA, genA, workloadKind, false, payload)
	}
	workload("fact:11493:workload:exact", map[string]any{"workload_id": "workload:11493:exact"})
	workload("fact:11493:workload:padded", map[string]any{"workload_id": "  workload:11493:padded  "})
	workload("fact:11493:entity:array-exact", map[string]any{"entity_keys": []string{"workload:11493:entity-exact"}})
	workload("fact:11493:entity:array-padded", map[string]any{"entity_keys": []string{"  workload:11493:entity-padded  "}})
	workload("fact:11493:entity:string-exact", map[string]any{"entity_keys": "workload:11493:entity-string"})
	workload("fact:11493:entity:string-padded", map[string]any{"entity_keys": "  workload:11493:entity-string-padded  "})
	workload("fact:11493:workload:overlap", map[string]any{
		"workload_id": "  workload:11493:overlap  ",
		"entity_keys": []string{"workload:11493:overlap"},
	})
	workload("fact:11493:workload:no-entity", map[string]any{"workload_id": "workload:11493:no-entity"})
	workload("fact:11493:workload:no-scalar", map[string]any{"entity_keys": []string{"workload:11493:no-scalar"}})
	workload("fact:11493:workload:combo", map[string]any{"workload_id": "workload:11493:combo"})
	insert("fact:11493:workload:stale", scopeA, "generation:11493:a:stale", workloadKind, false,
		map[string]any{"repository_id": repoMain, "workload_id": "workload:11493:exact"})
	insert("fact:11493:workload:tombstone", scopeA, genA, workloadKind, true,
		map[string]any{"repository_id": repoMain, "workload_id": "workload:11493:exact"})
	insert("fact:11493:workload:scope-b", scopeB, genB, workloadKind, false,
		map[string]any{"repository_id": repoMain, "workload_id": "workload:11493:scope-b"})

	service := func(factID, serviceID string) {
		t.Helper()
		insert(factID, scopeA, genA, serviceKind, false, map[string]any{
			"repository_id": repoMain,
			"service_id":    serviceID,
			"outcome":       "exact",
		})
	}
	service("fact:11493:service:exact", "service:11493:exact")
	service("fact:11493:service:padded", "  service:11493:padded  ")
	service("fact:11493:service:combo", "service:11493:combo")

	insert("fact:11493:environment:ignored", scopeA, genA, envKind, false, map[string]any{
		"repository_id": repoMain,
		"environment":   "production-11493",
		"outcome":       "exact",
	})

	if _, err := tx.ExecContext(ctx, `ANALYZE fact_records`); err != nil {
		t.Fatalf("analyze seeded facts: %v", err)
	}
}

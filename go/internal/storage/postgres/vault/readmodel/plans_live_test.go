// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"context"
	"database/sql"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/secrets"
	"github.com/eshu-hq/eshu/go/internal/reducer/secretsiam"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/vault/readmodel"
)

type capturingVaultQueryer struct {
	db        *sql.DB
	lastQuery string
	lastArgs  []any
}

func (c *capturingVaultQueryer) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	c.lastQuery = query
	c.lastArgs = append([]any(nil), args...)
	return c.db.QueryContext(ctx, query, args...)
}

// seedVaultPlanRows fills vault_inventory_current with 20000 rows across 40
// scopes and all eight entity kinds.
func seedVaultPlanRows(t *testing.T, run func(string)) {
	t.Helper()
	run(`
WITH s AS (SELECT scope_id, row_number() OVER (ORDER BY scope_id) - 1 AS n FROM ingestion_scopes WHERE scope_id LIKE 'vault-plan-%')
INSERT INTO vault_inventory_current (scope_id, entity_kind, entity_key, generation_id, fencing_token, fact_id,
  vault_cluster_id, namespace, mount_path, role_name, policy_name, kv_path, capabilities, observed_at)
SELECT s.scope_id,
  (ARRAY['auth_mount','auth_role','acl_policy','secret_engine_mount','kv_metadata','identity_entity','identity_alias','identity_group'])[1 + g % 8],
  'key-' || g, 'gen-' || s.scope_id, 1, 'fact-' || g, 'cluster-' || s.n, 'ns-' || (g % 50),
  CASE WHEN g % 8 IN (0, 1, 3, 4) THEN 'mount-' || (g % 400) || '/' ELSE '' END,
  CASE WHEN g % 8 = 1 THEN 'role-' || g ELSE '' END,
  CASE WHEN g % 8 = 2 THEN 'policy-' || g ELSE '' END,
  CASE WHEN g % 8 = 4 THEN 'kv/path-' || g ELSE '' END,
  CASE WHEN g % 8 = 2 THEN ARRAY[CASE WHEN g % 400 = 2 THEN 'sudo' ELSE (ARRAY['read','list','create','update','delete'])[1 + g % 5] END] ELSE '{}'::text[] END,
  now()
FROM generate_series(1, 20000) AS g JOIN s ON s.n = g % 40`)
	run(`VACUUM ANALYZE vault_inventory_current`)
}

// TestLiveVaultInventoryPlans proves, under EXPLAIN (ANALYZE, BUFFERS) over
// 20000 rows across 40 scopes, that every statement Store.Replace issues is
// served by the primary key, that every secondary index in pg_indexes can
// serve its filter shape, that the REAL production
// secrets.PostgresVaultInventoryStore selects its expected indexes with
// sequential scans ENABLED, and that REAL secrets.PostgresIAMIdentityTrustChainStore
// and secrets.PostgresIAMSecretAccessPathStore queries succeed against live
// PostgresSecretsIAMTrustChainWriter rows including JSON null
// vault_policy_join_keys/capabilities (F1) and AWS/GCP Vault Cloud Bridge
// vault_role filters (F7).
func TestLiveVaultInventoryPlans(t *testing.T) {
	ctx, db, store := openLiveProofDB(t)
	for i := range 40 {
		scope := "vault-plan-" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		seedScope(ctx, t, db, scope, "gen-"+scope, "gen-"+scope, liveT0)
	}
	seedVaultPlanRows(t, func(stmt string) { mustExecLive(ctx, t, db, stmt) })

	const pkey = "vault_inventory_current_pkey"
	readCases := map[string]string{
		"vault_inventory_current_cluster_namespace_kind_idx": `SELECT entity_key FROM vault_inventory_current WHERE vault_cluster_id = 'cluster-3' AND namespace = 'ns-3' AND entity_kind = 'secret_engine_mount'`,
		"vault_inventory_current_mount_path_idx":             `SELECT entity_key FROM vault_inventory_current WHERE mount_path = 'mount-8/' AND entity_kind = 'auth_mount'`,
		"vault_inventory_current_role_name_idx":              `SELECT entity_key FROM vault_inventory_current WHERE role_name = 'role-9'`,
		"vault_inventory_current_policy_name_idx":            `SELECT entity_key FROM vault_inventory_current WHERE policy_name = 'policy-10'`,
		"vault_inventory_current_kv_path_idx":                `SELECT entity_key FROM vault_inventory_current WHERE kv_path = 'kv/path-12'`,
		"vault_inventory_current_capabilities_gin_idx":       `SELECT entity_key FROM vault_inventory_current WHERE capabilities @> ARRAY['read']::text[]`,
	}
	rows, err := db.QueryContext(ctx, `SELECT indexname FROM pg_indexes WHERE tablename = $1 ORDER BY indexname`, readmodel.Table)
	if err != nil {
		t.Fatalf("list indexes: %v", err)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan index name: %v", err)
		}
		if _, ok := readCases[name]; !ok && name != pkey {
			t.Errorf("index %s has no plan case", name)
		}
	}
	_ = rows.Close()
	for name, query := range readCases {
		if indexes := explainIndexUsable(ctx, t, db, name, query); !slices.Contains(indexes, name) {
			t.Errorf("%s: plan indexes = %v, want %s", name, indexes, name)
		}
	}

	var scope string
	if err := db.QueryRowContext(ctx, `SELECT scope_id FROM vault_inventory_current ORDER BY scope_id LIMIT 1`).Scan(&scope); err != nil {
		t.Fatalf("pick plan scope: %v", err)
	}
	gen := "gen-" + scope
	fence := fenced.Fence{GenerationID: gen, Token: 2, ObservedAt: liveT0}
	e := liveEntry(gen, 2, liveT0, readmodel.KindACLPolicy, "key-2", "policy-2")
	row, err := readmodel.EntryRowForTest(readmodel.Write{ScopeID: scope, GenerationID: gen}, e)
	if err != nil {
		t.Fatalf("EntryRowForTest: %v", err)
	}
	_, arbiters, seq := explainPlan(ctx, t, db, "upsert", readmodel.UpsertSQLForTest(),
		fenced.TextColumns(readmodel.ColumnCountForTest(), [][]string{row})...)
	if !slices.Contains(arbiters, pkey) || seq {
		t.Fatalf("upsert arbiters = %v seqScan = %v, want %s and no seq scan", arbiters, seq, pkey)
	}
	cells := fence.Cells(gen)
	delArgs := append([]any{scope}, fenced.TextColumns(readmodel.KeyWidthForTest()+3,
		[][]string{{string(e.EntityKind), e.EntityKey, cells[0], cells[1], cells[2]}})...)
	indexes, _, seq := explainPlan(ctx, t, db, "tombstone delete", readmodel.DeleteSQLForTest(), delArgs...)
	if !slices.Contains(indexes, pkey) || seq {
		t.Fatalf("tombstone delete indexes = %v seqScan = %v, want %s and no seq scan", indexes, seq, pkey)
	}
	indexes, _, seq = explainPlan(ctx, t, db, "snapshot prune", readmodel.PruneSnapshotSQLForTest,
		scope, cells[0], cells[1], cells[2], array.StringArray([]string{string(e.EntityKind)}), array.StringArray([]string{e.EntityKey}))
	if !slices.Contains(indexes, pkey) || seq {
		t.Fatalf("snapshot prune indexes = %v seqScan = %v, want %s and no seq scan", indexes, seq, pkey)
	}

	// #12264 Wave 3 REAL production reader plan proofs with sequential scans ENABLED.
	capQ := &capturingVaultQueryer{db: db}
	prodInv := secrets.PostgresVaultInventoryStore{DB: capQ}
	assertInvPlan := func(name string, filter secrets.VaultInventoryFilter, wantIndex string) {
		t.Helper()
		got, err := prodInv.ListVaultInventory(ctx, filter)
		if err != nil {
			t.Fatalf("%s: ListVaultInventory error: %v", name, err)
		}
		if len(got) == 0 {
			t.Fatalf("%s: ListVaultInventory returned 0 rows", name)
		}
		gotIndexes, _, gotSeq := explainPlan(ctx, t, db, name, capQ.lastQuery, capQ.lastArgs...)
		if gotSeq || !slices.Contains(gotIndexes, wantIndex) {
			t.Errorf("%s: indexes=%v seqScan=%v, want %s with no seq scan", name, gotIndexes, gotSeq, wantIndex)
		}
	}

	assertInvPlan("prod vault scope keyset page", secrets.VaultInventoryFilter{
		ScopeID: scope,
		After:   &secrets.VaultInventoryKeyset{ScopeID: scope, EntityKind: "auth_mount", EntityKey: "key-10"},
		Limit:   51,
	}, pkey)
	assertInvPlan("prod vault cluster namespace kind", secrets.VaultInventoryFilter{
		VaultClusterID: "cluster-3",
		Namespace:      "ns-3",
		EntityKind:     "secret_engine_mount",
		Limit:          51,
	}, "vault_inventory_current_cluster_namespace_kind_idx")
	assertInvPlan("prod vault role_name", secrets.VaultInventoryFilter{RoleName: "role-9", Limit: 51}, "vault_inventory_current_role_name_idx")
	assertInvPlan("prod vault policy_name", secrets.VaultInventoryFilter{PolicyName: "policy-10", Limit: 51}, "vault_inventory_current_policy_name_idx")
	assertInvPlan("prod vault kv_path", secrets.VaultInventoryFilter{KVPath: "kv/path-12", Limit: 51}, "vault_inventory_current_kv_path_idx")
	assertInvPlan("prod vault capabilities gin", secrets.VaultInventoryFilter{Capability: "sudo", Limit: 51}, "vault_inventory_current_capabilities_gin_idx")

	// Live Postgres 18 proofs for F1 (JSON null vault_policy_join_keys and
	// capabilities must NEVER trigger SQLSTATE 22023) and F7 (vault_role
	// filter on list_secrets_iam_secret_access_paths must return BOTH
	// Kubernetes trust-chain AND AWS/GCP Vault Cloud Bridge access paths).
	const (
		liveScope     = "vault-live-f1-f7"
		liveGen       = "gen-vault-live-f1-f7"
		k8sRoleKey    = "sha256:role-k8s-checkout"
		awsRoleKey    = "sha256:role-aws-payments"
		mountKey      = "sha256:mount-kv-live"
		authMountKey  = "sha256:mount-auth-live"
		policyKey     = "sha256:policy-checkout-read"
		kvFingerprint = "sha256:kv-checkout-db"
	)
	seedScope(ctx, t, db, liveScope, liveGen, liveGen, liveT0)
	liveFence := fenced.Fence{GenerationID: liveGen, Token: 1, ObservedAt: liveT0}
	if _, err := store.Replace(ctx, readmodel.Write{
		ScopeID:      liveScope,
		GenerationID: liveGen,
		Entries: []readmodel.Entry{
			{
				Key:   readmodel.Key{EntityKind: readmodel.KindAuthMount, EntityKey: authMountKey},
				Fence: liveFence, FactID: "f-am", VaultClusterID: "vault-live", MountPath: "auth/kubernetes/",
			},
			{
				Key:   readmodel.Key{EntityKind: readmodel.KindAuthRole, EntityKey: k8sRoleKey},
				Fence: liveFence, FactID: "f-rk", VaultClusterID: "vault-live", MountPath: "auth/kubernetes/",
				RoleName: "k8s-checkout-role", PolicyNames: []string{"checkout-read"},
			},
			{
				Key:   readmodel.Key{EntityKind: readmodel.KindAuthRole, EntityKey: awsRoleKey},
				Fence: liveFence, FactID: "f-ra", VaultClusterID: "vault-live", MountPath: "auth/aws/",
				RoleName: "aws-payments-role", PolicyNames: []string{"checkout-read"},
			},
			{
				Key:   readmodel.Key{EntityKind: readmodel.KindACLPolicy, EntityKey: policyKey},
				Fence: liveFence, FactID: "f-pol", VaultClusterID: "vault-live",
				PolicyName: "checkout-read", Capabilities: []string{"read"},
			},
			{
				Key:   readmodel.Key{EntityKind: readmodel.KindSecretEngineMount, EntityKey: mountKey},
				Fence: liveFence, FactID: "f-sm", VaultClusterID: "vault-live", MountPath: "secret/",
			},
			{
				Key:   readmodel.Key{EntityKind: readmodel.KindKVMetadata, EntityKey: mountKey + "|" + kvFingerprint},
				Fence: liveFence, FactID: "f-kv", VaultClusterID: "vault-live", MountPath: "secret/", KVPath: "checkout/db",
			},
		},
	}); err != nil {
		t.Fatalf("seed live vault_inventory_current: %v", err)
	}

	writer := secretsiam.PostgresSecretsIAMTrustChainWriter{DB: postgres.SQLDB{DB: db}}
	if _, err := writer.WriteSecretsIAMTrustChainReadModels(ctx, secretsiam.SecretsIAMTrustChainWrite{
		ScopeID:      liveScope,
		GenerationID: liveGen,
		IntentID:     "intent-f1-f7",
		SourceSystem: "vault",
		Cause:        "live_proof",
		Models: secretsiam.SecretsIAMTrustChainReadModels{
			IdentityTrustChains: []secretsiam.SecretsIAMIdentityTrustChain{
				{
					ChainID:               "chain-populated",
					State:                 secretsiam.SecretsIAMTrustChainStateExact,
					Confidence:            "exact",
					ServiceAccountJoinKey: "sha256:sa-1",
					WorkloadObjectID:      "k8s:deploy:checkout",
					WorkloadKind:          "deployments",
					VaultRoleJoinKey:      k8sRoleKey,
					VaultMountJoinKey:     authMountKey,
					VaultPolicyJoinKeys:   []string{policyKey},
				},
				{
					// F1 regression: nil VaultPolicyJoinKeys marshals as JSON null!
					ChainID:               "chain-nil-policies",
					State:                 secretsiam.SecretsIAMTrustChainStatePartial,
					Confidence:            "partial",
					ServiceAccountJoinKey: "sha256:sa-2",
					WorkloadObjectID:      "k8s:deploy:worker",
					WorkloadKind:          "deployments",
					VaultRoleJoinKey:      k8sRoleKey,
					VaultMountJoinKey:     authMountKey,
					VaultPolicyJoinKeys:   nil,
				},
			},
			VaultCloudBridges: []secretsiam.SecretsIAMVaultCloudBridge{
				{
					BridgeID:            "bridge-aws-payments",
					State:               secretsiam.SecretsIAMTrustChainStateExact,
					Confidence:          "exact",
					VaultRoleJoinKey:    awsRoleKey,
					VaultMountJoinKey:   authMountKey,
					VaultPolicyJoinKeys: []string{policyKey},
					CloudResourceUID:    "cloud:aws:iam:role:payments",
					PrincipalKind:       "aws_iam_principal",
					AuthMethod:          "aws",
					MatchBasis:          "exact_bound_principal",
				},
			},
			SecretAccessPaths: []secretsiam.SecretsIAMSecretAccessPath{
				{
					PathID:             "path-k8s-checkout",
					ChainID:            "chain-populated",
					State:              secretsiam.SecretsIAMTrustChainStateExact,
					Confidence:         "exact",
					KVPathFingerprint:  kvFingerprint,
					VaultMountJoinKey:  mountKey,
					VaultPolicyJoinKey: policyKey,
					Capabilities:       []string{"read"},
				},
				{
					// F7 regression: parent is a VaultCloudBridge (bridge_id), not an IdentityTrustChain!
					PathID:             "path-aws-bridge",
					ChainID:            "bridge-aws-payments",
					State:              secretsiam.SecretsIAMTrustChainStateExact,
					Confidence:         "exact",
					KVPathFingerprint:  kvFingerprint,
					VaultMountJoinKey:  mountKey,
					VaultPolicyJoinKey: policyKey,
					Capabilities:       []string{"read"},
				},
				{
					// F1 regression: nil Capabilities marshals as JSON null!
					PathID:             "path-nil-caps",
					ChainID:            "chain-nil-policies",
					State:              secretsiam.SecretsIAMTrustChainStatePartial,
					Confidence:         "partial",
					KVPathFingerprint:  kvFingerprint,
					VaultMountJoinKey:  mountKey,
					VaultPolicyJoinKey: policyKey,
					Capabilities:       nil,
				},
			},
		},
	}); err != nil {
		t.Fatalf("WriteSecretsIAMTrustChainReadModels: %v", err)
	}

	chainStore := secrets.NewPostgresIAMIdentityTrustChainStore(capQ)
	chains, err := chainStore.ListSecretsIAMIdentityTrustChains(ctx, secrets.IAMIdentityTrustChainFilter{
		ScopeID: liveScope,
		Limit:   10,
	})
	if err != nil {
		t.Fatalf("F1 ListSecretsIAMIdentityTrustChains (with nil VaultPolicyJoinKeys) failed: %v", err)
	}
	if len(chains) != 2 {
		t.Fatalf("F1 chains count = %d, want 2 (populated + nil policy keys): %+v", len(chains), chains)
	}
	// Also test VaultPolicy and Capability filters against rows containing JSON null!
	if _, err := chainStore.ListSecretsIAMIdentityTrustChains(ctx, secrets.IAMIdentityTrustChainFilter{
		ScopeID:     liveScope,
		VaultPolicy: "checkout-read",
		Capability:  "read",
		Limit:       10,
	}); err != nil {
		t.Fatalf("F1 ListSecretsIAMIdentityTrustChains (with policy+capability filter over nil JSON) failed: %v", err)
	}

	pathStore := secrets.NewPostgresIAMSecretAccessPathStore(capQ)
	k8sPaths, err := pathStore.ListSecretsIAMSecretAccessPaths(ctx, secrets.IAMSecretAccessPathFilter{
		ScopeID:    liveScope,
		VaultRole:  "k8s-checkout-role",
		Capability: "read",
		Limit:      10,
	})
	if err != nil {
		t.Fatalf("F1/F7 ListSecretsIAMSecretAccessPaths (k8s role + capability) failed: %v", err)
	}
	if len(k8sPaths) != 1 || k8sPaths[0].ChainID != "chain-populated" || k8sPaths[0].KVPath != "checkout/db" {
		t.Fatalf("k8s role paths = %+v, want 1 chain-populated path with kv_path checkout/db", k8sPaths)
	}

	bridgePaths, err := pathStore.ListSecretsIAMSecretAccessPaths(ctx, secrets.IAMSecretAccessPathFilter{
		ScopeID:    liveScope,
		VaultRole:  "aws-payments-role",
		Capability: "read",
		Limit:      10,
	})
	if err != nil {
		t.Fatalf("F7 ListSecretsIAMSecretAccessPaths (aws cloud-bridge role) failed: %v", err)
	}
	if len(bridgePaths) != 1 || bridgePaths[0].ChainID != "bridge-aws-payments" || bridgePaths[0].VaultPolicyName != "checkout-read" {
		t.Fatalf("F7 cloud-bridge role paths = %+v, want 1 bridge-aws-payments path", bridgePaths)
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secrets

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/reducer/secretsiam"
	vaultinventory "github.com/eshu-hq/eshu/go/internal/reducer/vault/inventory"
	pgvault "github.com/eshu-hq/eshu/go/internal/storage/postgres/vault/readmodel"
)

type recordingVaultInventoryStore struct {
	rows       []VaultInventoryItem
	lastFilter VaultInventoryFilter
}

func (s *recordingVaultInventoryStore) ListVaultInventory(_ context.Context, filter VaultInventoryFilter) ([]VaultInventoryItem, error) {
	s.lastFilter = filter
	return append([]VaultInventoryItem(nil), s.rows...), nil
}

type stubVaultFactLoader struct {
	envelopes []facts.Envelope
}

func (l stubVaultFactLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return l.envelopes, nil
}

type captureVaultInventoryWriter struct {
	writes []pgvault.Write
}

func (w *captureVaultInventoryWriter) Replace(_ context.Context, write pgvault.Write) (pgvault.Result, error) {
	w.writes = append(w.writes, write)
	return pgvault.Result{Upserted: int64(len(write.Entries))}, nil
}

// TestVaultInventoryJoinKeyParity proves the Fork 1 producer-to-consumer join
// invariant: running both secretsiam.BuildSecretsIAMTrustChainReadModels and
// vaultinventory.Projector over the exact same Vault + Kubernetes fact
// envelopes produces vault_inventory_current Entry.EntityKey values that match
// every join-key expression used by listSecretsIAMIdentityTrustChainsQuery and
// listSecretsIAMSecretAccessPathsQuery.
func TestVaultInventoryJoinKeyParity(t *testing.T) {
	t.Parallel()

	const (
		vaultScope        = "scope-vault-parity"
		vaultGen          = "gen-vault-parity-1"
		k8sScope          = "scope-k8s-parity"
		k8sGen            = "gen-k8s-parity-1"
		saJoinKey         = "sha256:sa-checkout-parity"
		roleJoinKey       = "sha256:vault-role-checkout"
		authMountJoinKey  = "sha256:vault-auth-mount-k8s"
		kvMountJoinKey    = "sha256:vault-kv-mount-secret"
		policyJoinKey     = "sha256:vault-policy-checkout-read"
		kvPathFingerprint = "sha256:kv-path-checkout-db"
	)
	observedAt := time.Date(2026, 4, 10, 12, 0, 0, 0, time.UTC)
	mkFact := func(id, kind, scope, gen string, payload map[string]any) facts.Envelope {
		return facts.Envelope{
			FactID:        id,
			ScopeID:       scope,
			GenerationID:  gen,
			FactKind:      kind,
			SchemaVersion: "1.0.0",
			FencingToken:  1,
			ObservedAt:    observedAt,
			Payload:       payload,
		}
	}

	envelopes := []facts.Envelope{
		mkFact("fact-k8s-sa", factsidentity.KubernetesServiceAccountFactKind, k8sScope, k8sGen, map[string]any{
			"provider":                 "kubernetes",
			"service_account_join_key": saJoinKey,
		}),
		mkFact("fact-k8s-wl", factsidentity.KubernetesWorkloadIdentityUseFactKind, k8sScope, k8sGen, map[string]any{
			"provider":                 "kubernetes",
			"service_account_join_key": saJoinKey,
			"workload_object_id":       "k8s:deployment:prod/checkout",
			"workload_kind":            "deployments",
		}),
		mkFact("fact-vault-auth-mount", factsidentity.VaultAuthMountFactKind, vaultScope, vaultGen, map[string]any{
			"provider":                 "vault",
			"vault_cluster_id":         "vault-prod",
			"collector_instance_id":    "c1",
			"redaction_policy_version": "v1",
			"auth_method":              "kubernetes",
			"mount_join_key":           authMountJoinKey,
			"mount_path":               "auth/kubernetes/",
		}),
		mkFact("fact-vault-role", factsidentity.VaultAuthRoleFactKind, vaultScope, vaultGen, map[string]any{
			"provider":                        "vault",
			"auth_method":                     "kubernetes",
			"role_join_key":                   roleJoinKey,
			"role_name":                       "checkout-app",
			"mount_join_key":                  authMountJoinKey,
			"bound_service_account_join_keys": []string{saJoinKey},
			"token_policy_join_keys":          []string{policyJoinKey},
		}),
		mkFact("fact-vault-policy", factsidentity.VaultACLPolicyFactKind, vaultScope, vaultGen, map[string]any{
			"provider":        "vault",
			"policy_join_key": policyJoinKey,
			"policy_name":     "checkout-read",
			"rules": []map[string]any{{
				"path":             "secret/data/checkout/db",
				"path_fingerprint": kvPathFingerprint,
				"capabilities":     []string{"read"},
			}},
		}),
		mkFact("fact-vault-kv-mount", factsidentity.VaultSecretEngineMountFactKind, vaultScope, vaultGen, map[string]any{
			"provider":                 "vault",
			"vault_cluster_id":         "vault-prod",
			"collector_instance_id":    "c1",
			"redaction_policy_version": "v1",
			"mount_join_key":           kvMountJoinKey,
			"mount_path":               "secret/",
			"mount_type":               "kv",
			"kv_version":               "2",
		}),
		mkFact("fact-vault-kv-meta", factsidentity.VaultKVMetadataFactKind, vaultScope, vaultGen, map[string]any{
			"provider":            "vault",
			"mount_join_key":      kvMountJoinKey,
			"kv_path_fingerprint": kvPathFingerprint,
			"kv_path":             "checkout/db",
		}),
	}

	models, quarantined, err := secretsiam.BuildSecretsIAMTrustChainReadModels(envelopes)
	if err != nil {
		t.Fatalf("BuildSecretsIAMTrustChainReadModels: %v", err)
	}
	if len(quarantined) != 0 {
		t.Fatalf("BuildSecretsIAMTrustChainReadModels quarantined %d facts: %+v", len(quarantined), quarantined)
	}
	if len(models.IdentityTrustChains) != 1 || len(models.SecretAccessPaths) != 1 {
		t.Fatalf("want 1 chain and 1 access path, got chains=%d paths=%d", len(models.IdentityTrustChains), len(models.SecretAccessPaths))
	}
	chain := models.IdentityTrustChains[0]
	accessPath := models.SecretAccessPaths[0]

	capture := &captureVaultInventoryWriter{}
	invQuarantined, err := vaultinventory.NewProjector(stubVaultFactLoader{envelopes: envelopes}, capture, nil).ProjectVaultInventory(context.Background(), vaultScope, vaultGen)
	if err != nil {
		t.Fatalf("ProjectVaultInventory: %v", err)
	}
	if len(invQuarantined) != 0 || len(capture.writes) != 1 {
		t.Fatalf("ProjectVaultInventory quarantined=%d writes=%d, want 0/1", len(invQuarantined), len(capture.writes))
	}
	byKind := map[pgvault.EntityKind]pgvault.Entry{}
	for _, entry := range capture.writes[0].Entries {
		byKind[entry.EntityKind] = entry
	}
	for _, kind := range []pgvault.EntityKind{
		pgvault.KindAuthMount,
		pgvault.KindAuthRole,
		pgvault.KindACLPolicy,
		pgvault.KindSecretEngineMount,
		pgvault.KindKVMetadata,
	} {
		if _, ok := byKind[kind]; !ok {
			t.Fatalf("vaultinventory projector did not emit %s", kind)
		}
	}

	if got, want := byKind[pgvault.KindAuthRole].EntityKey, chain.VaultRoleJoinKey; got != want || got == "" {
		t.Fatalf("auth_role EntityKey %q != chain.VaultRoleJoinKey %q", got, want)
	}
	if got, want := byKind[pgvault.KindAuthMount].EntityKey, chain.VaultMountJoinKey; got != want || got == "" {
		t.Fatalf("auth_mount EntityKey %q != chain.VaultMountJoinKey %q", got, want)
	}
	if len(chain.VaultPolicyJoinKeys) != 1 || byKind[pgvault.KindACLPolicy].EntityKey != chain.VaultPolicyJoinKeys[0] {
		t.Fatalf("acl_policy EntityKey %q != chain.VaultPolicyJoinKeys %v", byKind[pgvault.KindACLPolicy].EntityKey, chain.VaultPolicyJoinKeys)
	}
	if got, want := byKind[pgvault.KindACLPolicy].EntityKey, accessPath.VaultPolicyJoinKey; got != want || got == "" {
		t.Fatalf("acl_policy EntityKey %q != accessPath.VaultPolicyJoinKey %q", got, want)
	}
	if got, want := byKind[pgvault.KindSecretEngineMount].EntityKey, accessPath.VaultMountJoinKey; got != want || got == "" {
		t.Fatalf("secret_engine_mount EntityKey %q != accessPath.VaultMountJoinKey %q", got, want)
	}
	wantKVKey := accessPath.VaultMountJoinKey + "|" + accessPath.KVPathFingerprint
	if got := byKind[pgvault.KindKVMetadata].EntityKey; got != wantKVKey || accessPath.KVPathFingerprint == "" {
		t.Fatalf("kv_metadata EntityKey %q != accessPath mount|fp %q", got, wantKVKey)
	}

	for _, want := range []string{
		"vi_role.scope_id = fact.scope_id",
		"vi_role.entity_kind = 'auth_role'",
		"vi_role.entity_key = fact.payload->>'vault_role_join_key'",
		"vi_mount.scope_id = fact.scope_id",
		"vi_mount.entity_kind = 'auth_mount'",
		"vi_mount.entity_key = fact.payload->>'vault_mount_join_key'",
		"vp.scope_id = fact.scope_id",
		"vp.entity_kind = 'acl_policy'",
		"jsonb_typeof(fact.payload->'vault_policy_join_keys') = 'array'",
		"jsonb_typeof(sap.payload->'capabilities') = 'array'",
	} {
		if !strings.Contains(listSecretsIAMIdentityTrustChainsQuery, want) {
			t.Fatalf("identity trust-chain query missing clause %q", want)
		}
	}
	for _, want := range []string{
		"vi_kv.scope_id = fact.scope_id",
		"vi_kv.entity_kind = 'kv_metadata'",
		"COALESCE(fact.payload->>'vault_mount_join_key', '') || '|' || COALESCE(fact.payload->>'kv_path_fingerprint', '')",
		"vi_mount.scope_id = fact.scope_id",
		"vi_mount.entity_kind = 'secret_engine_mount'",
		"vi_pol.scope_id = fact.scope_id",
		"vi_pol.entity_kind = 'acl_policy'",
		"chain_fact.fact_kind IN ('reducer_secrets_iam_identity_trust_chain', 'reducer_secrets_iam_vault_cloud_bridge')",
		"chain_fact.payload->>'bridge_id' = fact.payload->>'chain_id'",
		"jsonb_typeof(fact.payload->'capabilities') = 'array'",
	} {
		if !strings.Contains(listSecretsIAMSecretAccessPathsQuery, want) {
			t.Fatalf("secret access path query missing clause %q", want)
		}
	}
}

// TestVaultAndSecretsWireTypesClosedAndSanitized enforces the Fork 1 closed
// struct and forbidden-fragment reflection guard across all Vault and
// secrets/IAM wire types.
func TestVaultAndSecretsWireTypesClosedAndSanitized(t *testing.T) {
	t.Parallel()

	forbidden := []string{
		"secret", "token", "lease", "credential", "password",
		"value", "description", "ttl", "arn", "service_account",
	}
	allowed := map[string]bool{
		"service_account_join_key":        true,
		"ServiceAccountJoinKey":           true,
		"bound_service_account_join_keys": true,
		"BoundServiceAccountJoinKeys":     true,
	}

	checkName := func(where, name string) {
		if allowed[name] {
			return
		}
		lower := strings.ToLower(name)
		for _, frag := range forbidden {
			if strings.Contains(lower, frag) {
				t.Errorf("%s field %q contains forbidden fragment %q", where, name, frag)
			}
		}
	}

	var checkStruct func(typ reflect.Type)
	checkStruct = func(typ reflect.Type) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice {
			typ = typ.Elem()
		}
		if typ.Kind() == reflect.Map {
			t.Errorf("wire type %s contains open map field; Fork 1 requires closed structs only", typ.String())
			return
		}
		if typ.Kind() != reflect.Struct || typ == reflect.TypeOf(time.Time{}) {
			return
		}
		for i := range typ.NumField() {
			f := typ.Field(i)
			checkName(typ.Name(), f.Name)
			if tag := strings.Split(f.Tag.Get("json"), ",")[0]; tag != "" {
				checkName(typ.Name(), tag)
			}
			checkStruct(f.Type)
		}
	}

	for _, typ := range []reflect.Type{
		reflect.TypeOf(VaultInventoryItem{}),
		reflect.TypeOf(VaultInventoryRule{}),
		reflect.TypeOf(VaultInventoryMetadata{}),
		reflect.TypeOf(IAMIdentityTrustChainResult{}),
		reflect.TypeOf(IAMSecretAccessPathResult{}),
	} {
		checkStruct(typ)
	}
}

// TestVaultInventoryNegativeGoldenProvesNoARNOrSecretLeak verifies that raw
// IAM ARNs and GCP ServiceAccount names stored in pgvault.Metadata are
// stripped when projecting onto the closed wire VaultInventoryMetadata struct.
func TestVaultInventoryNegativeGoldenProvesNoARNOrSecretLeak(t *testing.T) {
	t.Parallel()

	raw := pgvault.Metadata{
		MountJoinKey:            "sha256:mnt-1",
		KVVersion:               "2",
		BoundAWSARNs:            []string{"arn:aws:iam::123456789012:role/prod-checkout"},
		BoundGCPServiceAccounts: []string{"checkout-sa@prod-proj.iam.gserviceaccount.com"},
		BoundAudiences:          []string{"vault.internal"},
	}
	projected := projectVaultInventoryMetadata(raw)
	item := VaultInventoryItem{
		ScopeID:        "scope-vault-1",
		EntityKind:     string(pgvault.KindAuthRole),
		EntityKey:      "sha256:role-1",
		VaultClusterID: "vault-prod-us",
		Namespace:      "payments",
		MountPath:      "auth/kubernetes/",
		RoleName:       "checkout-app",
		PolicyNames:    []string{"checkout-read"},
		Metadata:       &projected,
		ObservedAt:     time.Date(2026, 4, 10, 12, 0, 0, 0, time.UTC),
	}
	encoded, err := json.Marshal(item)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	body := string(encoded)
	for _, leak := range []string{
		"arn:aws:iam::123456789012:role/prod-checkout",
		"checkout-sa@prod-proj.iam.gserviceaccount.com",
		"bound_aws_arns",
		"bound_gcp_service_accounts",
		"bound_service_accounts",
	} {
		if strings.Contains(body, leak) {
			t.Fatalf("negative golden failed: wire payload leaked %q in %s", leak, body)
		}
	}
	for _, want := range []string{`"role_name":"checkout-app"`, `"mount_path":"auth/kubernetes/"`, `"kv_version":"2"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("wire payload missing structural field %q in %s", want, body)
		}
	}
}

func TestSecretsIAMAdditiveVaultFieldsOmittedWhenEmptyAndPresentWhenPopulated(t *testing.T) {
	t.Parallel()

	emptyChain := IAMIdentityTrustChainResult{
		ChainID: "c1", State: "exact", VaultRoleJoinKey: "sha256:role-1",
	}
	rawEmpty, err := json.Marshal(emptyChain)
	if err != nil {
		t.Fatalf("marshal empty chain: %v", err)
	}
	for _, omitted := range []string{"vault_role_name", "vault_mount_path", "vault_policy_names"} {
		if strings.Contains(string(rawEmpty), `"`+omitted+`":`) {
			t.Fatalf("empty additive field %q must be omitted: %s", omitted, rawEmpty)
		}
	}

	emptyPath := IAMSecretAccessPathResult{
		PathID: "p1", State: "exact", KVPathFingerprint: "sha256:kv-1",
	}
	rawEmptyPath, err := json.Marshal(emptyPath)
	if err != nil {
		t.Fatalf("marshal empty path: %v", err)
	}
	for _, omitted := range []string{"vault_cluster_id", "vault_namespace", "vault_mount_path", "vault_policy_name", "kv_path"} {
		if strings.Contains(string(rawEmptyPath), `"`+omitted+`":`) {
			t.Fatalf("empty additive field %q must be omitted: %s", omitted, rawEmptyPath)
		}
	}

	populatedPath := IAMSecretAccessPathResult{
		PathID: "p1", State: "exact", KVPathFingerprint: "sha256:kv-1",
		VaultClusterID: "vault-prod", VaultNamespace: "payments",
		VaultMountPath: "secret/", VaultPolicyName: "checkout-read", KVPath: "app/db",
	}
	rawPopulatedPath, err := json.Marshal(populatedPath)
	if err != nil {
		t.Fatalf("marshal populated path: %v", err)
	}
	for _, present := range []string{
		`"kv_path_fingerprint":"sha256:kv-1"`,
		`"vault_cluster_id":"vault-prod"`,
		`"vault_namespace":"payments"`,
		`"vault_mount_path":"secret/"`,
		`"vault_policy_name":"checkout-read"`,
		`"kv_path":"app/db"`,
	} {
		if !strings.Contains(string(rawPopulatedPath), present) {
			t.Fatalf("populated path missing %s in %s", present, rawPopulatedPath)
		}
	}
}

func TestVaultInventoryHandlerPaginationFiltersAndScopedAuthz(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 10, 12, 0, 0, 0, time.UTC)
	store := &recordingVaultInventoryStore{
		rows: []VaultInventoryItem{
			{
				ScopeID: "scope-vault-1", EntityKind: "acl_policy", EntityKey: "sha256:pol-1",
				VaultClusterID: "vault-prod", Namespace: "payments", PolicyName: "checkout-read",
				Capabilities: []string{"read"}, ObservedAt: now,
			},
			{
				ScopeID: "scope-vault-1", EntityKind: "acl_policy", EntityKey: "sha256:pol-2",
				VaultClusterID: "vault-prod", Namespace: "payments", PolicyName: "checkout-list",
				Capabilities: []string{"list"}, ObservedAt: now,
			},
		},
	}
	handler := &Handler{VaultInventory: store, Profile: querycontract.ProfileProduction}
	mux := http.NewServeMux()
	handler.Mount(mux)

	// Unscoped paged request with filters and envelope.
	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v0/vault/inventory?scope_id=scope-vault-1&entity_kind=acl_policy&policy_name=checkout-read&capability=read&limit=1",
		nil,
	)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	if store.lastFilter.ScopeID != "scope-vault-1" || store.lastFilter.EntityKind != "acl_policy" ||
		store.lastFilter.PolicyName != "checkout-read" || store.lastFilter.Capability != "read" || store.lastFilter.Limit != 2 {
		t.Fatalf("unexpected filter: %+v", store.lastFilter)
	}
	var env struct {
		Data struct {
			Items      []VaultInventoryItem `json:"items"`
			Count      int                  `json:"count"`
			Truncated  bool                 `json:"truncated"`
			NextCursor string               `json:"next_cursor"`
		} `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	if env.Truth == nil || env.Truth.Capability != VaultInventoryCapability {
		t.Fatalf("unexpected truth envelope: %+v", env.Truth)
	}
	if len(env.Data.Items) != 1 || !env.Data.Truncated || env.Data.NextCursor == "" {
		t.Fatalf("unexpected page data: %+v", env.Data)
	}

	// Follow next_cursor with matching filters.
	nextReq := httptest.NewRequest(
		http.MethodGet,
		"/api/v0/vault/inventory?scope_id=scope-vault-1&entity_kind=acl_policy&policy_name=checkout-read&capability=read&limit=1&cursor="+env.Data.NextCursor,
		nil,
	)
	nextW := httptest.NewRecorder()
	mux.ServeHTTP(nextW, nextReq)
	if nextW.Code != http.StatusOK {
		t.Fatalf("cursor follow status = %d, want 200; body = %s", nextW.Code, nextW.Body.String())
	}
	if store.lastFilter.After == nil || store.lastFilter.After.EntityKey != "sha256:pol-1" {
		t.Fatalf("cursor keyset not decoded: %+v", store.lastFilter.After)
	}

	// Mismatched filter with cursor fails closed with 400.
	badCursorReq := httptest.NewRequest(
		http.MethodGet,
		"/api/v0/vault/inventory?scope_id=scope-vault-1&entity_kind=auth_role&cursor="+env.Data.NextCursor,
		nil,
	)
	badCursorW := httptest.NewRecorder()
	mux.ServeHTTP(badCursorW, badCursorReq)
	if badCursorW.Code != http.StatusBadRequest {
		t.Fatalf("mismatched cursor status = %d, want 400", badCursorW.Code)
	}

	// Invalid entity_kind fails closed with 400.
	badKindW := httptest.NewRecorder()
	mux.ServeHTTP(badKindW, httptest.NewRequest(http.MethodGet, "/api/v0/vault/inventory?entity_kind=secret_value", nil))
	if badKindW.Code != http.StatusBadRequest {
		t.Fatalf("invalid entity_kind status = %d, want 400", badKindW.Code)
	}

	// Fork 2a scoped authz: 403 without granted scope_id, 200 with granted scope_id.
	scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"scope-vault-1"},
	})
	for _, tc := range []struct {
		name   string
		target string
		want   int
	}{
		{"missing scope_id", "/api/v0/vault/inventory?limit=10", http.StatusForbidden},
		{"ungranted scope_id", "/api/v0/vault/inventory?scope_id=scope-other&limit=10", http.StatusForbidden},
		{"granted scope_id", "/api/v0/vault/inventory?scope_id=scope-vault-1&limit=10", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tc.target, nil).WithContext(scopedCtx)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, r)
			if rec.Code != tc.want {
				t.Fatalf("scoped %s status = %d, want %d; body = %s", tc.name, rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

func TestSecretsIAMVaultFiltersThreadedOnTrustChainsAndAccessPaths(t *testing.T) {
	t.Parallel()

	chainStore := &recordingSecretsIAMIdentityTrustChainStore{}
	pathStore := &recordingSecretAccessPathStore{}
	handler := &Handler{IdentityTrustChains: chainStore, SecretAccessPaths: pathStore}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req1 := httptest.NewRequest(
		http.MethodGet,
		"/api/v0/secrets-iam/identity-trust-chains?vault_role=checkout&vault_mount=auth/k8s/&vault_policy=checkout-read&kv_path=app/db&capability=read&limit=10",
		nil,
	)
	w1 := httptest.NewRecorder()
	mux.ServeHTTP(w1, req1)
	if w1.Code != http.StatusOK {
		t.Fatalf("trust chains status = %d, want 200; body = %s", w1.Code, w1.Body.String())
	}
	if chainStore.lastFilter.VaultRole != "checkout" || chainStore.lastFilter.VaultMount != "auth/k8s/" ||
		chainStore.lastFilter.VaultPolicy != "checkout-read" || chainStore.lastFilter.KVPath != "app/db" ||
		chainStore.lastFilter.Capability != "read" {
		t.Fatalf("trust chain vault filters not threaded: %+v", chainStore.lastFilter)
	}

	req2 := httptest.NewRequest(
		http.MethodGet,
		"/api/v0/secrets-iam/secret-access-paths?vault_role=checkout&vault_mount=secret/&vault_policy=checkout-read&kv_path=app/db&capability=read&limit=10",
		nil,
	)
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("access paths status = %d, want 200; body = %s", w2.Code, w2.Body.String())
	}
	if pathStore.lastFilter.VaultRole != "checkout" || pathStore.lastFilter.VaultMount != "secret/" ||
		pathStore.lastFilter.VaultPolicy != "checkout-read" || pathStore.lastFilter.KVPath != "app/db" ||
		pathStore.lastFilter.Capability != "read" {
		t.Fatalf("access path vault filters not threaded: %+v", pathStore.lastFilter)
	}
}

func TestBuildVaultInventorySQLUsesIndexedPredicatesAndKeyset(t *testing.T) {
	t.Parallel()

	sqlText, args := buildVaultInventorySQL(VaultInventoryFilter{
		ScopeID:        "scope-1",
		VaultClusterID: "cluster-1",
		Namespace:      "ns-1",
		EntityKind:     "acl_policy",
		MountPath:      "secret/",
		RoleName:       "role-1",
		PolicyName:     "pol-1",
		KVPath:         "app/config",
		Capability:     "read",
		After:          &VaultInventoryKeyset{ScopeID: "scope-1", EntityKind: "acl_policy", EntityKey: "sha256:k1"},
		Limit:          11,
	})
	for _, want := range []string{
		"FROM vault_inventory_current",
		"scope_id = $1",
		"capabilities @> ARRAY[$9]::text[]",
		"(scope_id, entity_kind, entity_key) > ($10, $11, $12)",
		"ORDER BY scope_id ASC, entity_kind ASC, entity_key ASC",
		"LIMIT $13",
	} {
		if !strings.Contains(sqlText, want) {
			t.Fatalf("SQL missing %q:\n%s", want, sqlText)
		}
	}
	if len(args) != 13 {
		t.Fatalf("len(args) = %d, want 13", len(args))
	}
}

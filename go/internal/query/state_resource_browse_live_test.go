// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/iac"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type recordingIaCInventoryStore struct {
	iac.PostgresIaCInventoryStore
	candByUID map[string]iac.InventoryCandidate
}

func (s *recordingIaCInventoryStore) SearchActive(ctx context.Context, search iac.InventorySearch, access querycontract.RepositoryAccessFilter) ([]iac.InventoryCandidate, error) {
	rows, err := s.PostgresIaCInventoryStore.SearchActive(ctx, search, access)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		s.candByUID[row.ID] = row
	}
	return rows, nil
}

type liveIaCStateResourceGraphStub struct {
	candByUID map[string]iac.InventoryCandidate
}

func (s liveIaCStateResourceGraphStub) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	if strings.Contains(cypher, "MATCHES_STATE") {
		return nil, nil
	}
	ids, ok := params["candidate_ids"].([]string)
	if !ok {
		return nil, nil
	}
	out := make([]map[string]any, 0, len(ids))
	for _, uid := range ids {
		cand := s.candByUID[uid]
		name := cand.Name
		if name == "" {
			name = uid
		}
		out = append(out, map[string]any{
			"id":            uid,
			"name":          name,
			"generation_id": cand.GenerationID,
			"type":          "aws_s3_bucket",
			"provider":      "aws",
		})
	}
	return out, nil
}

func (s liveIaCStateResourceGraphStub) RunSingle(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
	return nil, nil
}

// TestIaCStateResourceLiveCassetteAndSharedAddressPagination proves that
// GET /api/v0/iac/resources?kind=state-resource decodes real tfstatev1 cassette
// payloads ("type" + normalized provider) and pages deterministically at limit=1
// across 73 distinct scopes sharing two Terraform addresses (3 logs + 70 lots,
// exceeding the old +64 cap) without skips or duplicates.
func TestIaCStateResourceLiveCassetteAndSharedAddressPagination(t *testing.T) {
	db, ctx := openCloudResourceDisposableQueryLiveDB(t)

	cassetteBytes, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "cassettes", "terraformstate", "supply-chain-demo.json"))
	if err != nil {
		t.Fatalf("read terraformstate cassette: %v", err)
	}
	var cassette struct {
		Scopes []struct {
			ScopeID      string `json:"scope_id"`
			GenerationID string `json:"generation_id"`
			Facts        []struct {
				FactKind      string          `json:"fact_kind"`
				StableFactKey string          `json:"stable_fact_key"`
				Payload       json.RawMessage `json:"payload"`
			} `json:"facts"`
		} `json:"scopes"`
	}
	if err := json.Unmarshal(cassetteBytes, &cassette); err != nil {
		t.Fatalf("decode terraformstate cassette: %v", err)
	}
	for sIdx, sc := range cassette.Scopes {
		if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'state_snapshot', 'terraform_state', $1, 'terraform_state', $1, now(), now(), 'active', NULL)`, sc.ScopeID); err != nil {
			t.Fatalf("insert cassette scope %s: %v", sc.ScopeID, err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, status, observed_at, ingested_at, trigger_kind)
VALUES ($1, $2, 'active', '2026-06-25T00:00:00Z'::timestamptz, '2026-06-25T00:00:00Z'::timestamptz, 'scheduled')`, sc.GenerationID, sc.ScopeID); err != nil {
			t.Fatalf("insert cassette generation %s: %v", sc.ScopeID, err)
		}
		for fIdx, f := range sc.Facts {
			factID := fmt.Sprintf("cassette:%d:%d:%s", sIdx, fIdx, f.StableFactKey)
			if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
  collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES ($1, $2, $3, $4, $5, '1.0.0', 'terraform_state', 1, 'observed', 'terraform_state', $1, now(), now(), false, $6::jsonb, fact_domain_family($4))`,
				factID, sc.ScopeID, sc.GenerationID, f.FactKind, f.StableFactKey, []byte(f.Payload),
			); err != nil {
				t.Fatalf("insert cassette fact %s: %v", f.StableFactKey, err)
			}
		}
	}

	seedSharedAddressScope := func(scopeID, genID, lineage, address string, extraFact bool) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'state_snapshot', 'terraform_state', $1, 'terraform_state', $1, now(), now(), 'active', NULL)`, scopeID); err != nil {
			t.Fatalf("insert shared scope %s: %v", scopeID, err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, status, observed_at, ingested_at, trigger_kind)
VALUES ($1, $2, 'active', '2026-07-01T00:00:00Z'::timestamptz, '2026-07-01T00:00:00Z'::timestamptz, 'scheduled')`, genID, scopeID); err != nil {
			t.Fatalf("insert shared generation %s: %v", scopeID, err)
		}
		snapPayload, _ := json.Marshal(map[string]any{"lineage": lineage})
		resPayload, _ := json.Marshal(map[string]any{
			"address":  address,
			"type":     "aws_s3_bucket",
			"provider": `provider["registry.terraform.io/hashicorp/aws"]`,
		})
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
  collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES ($1, $2, $3, 'terraform_state_snapshot', 'snap', '1.0.0', 'terraform_state', 1, 'observed', 'terraform_state', $1, now(), now(), false, $4::jsonb, fact_domain_family('terraform_state_snapshot')),
         ($5, $2, $3, 'terraform_state_resource', $6, '1.0.0', 'terraform_state', 1, 'observed', 'terraform_state', $5, now(), now(), false, $7::jsonb, fact_domain_family('terraform_state_resource'))`,
			"snap:"+scopeID, scopeID, genID, snapPayload,
			"res:"+scopeID+":1", "res:1:"+address, resPayload,
		); err != nil {
			t.Fatalf("insert shared facts for %s: %v", scopeID, err)
		}
		if extraFact {
			if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
  collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES ($1, $2, $3, 'terraform_state_resource', $4, '1.0.0', 'terraform_state', 1, 'observed', 'terraform_state', $1, now(), now(), false, $5::jsonb, fact_domain_family('terraform_state_resource'))`,
				"res:"+scopeID+":2", scopeID, genID, "res:2:"+address, resPayload,
			); err != nil {
				t.Fatalf("insert duplicate shared fact for %s: %v", scopeID, err)
			}
		}
	}

	for i, lineage := range []string{"lin-a", "lin-b", "lin-c"} {
		seedSharedAddressScope(fmt.Sprintf("state_snapshot:shared:logs:%d", i), fmt.Sprintf("gen-logs-%d", i), lineage, "aws_s3_bucket.logs", i == 0)
	}
	for i := range 70 {
		seedSharedAddressScope(fmt.Sprintf("state_snapshot:shared:lots:%03d", i), fmt.Sprintf("gen-lots-%03d", i), fmt.Sprintf("lin-lot-%03d", i), "aws_s3_bucket.lots", false)
	}

	candByUID := map[string]iac.InventoryCandidate{}
	mux := http.NewServeMux()
	h := &iac.Handler{
		Inventory: &recordingIaCInventoryStore{
			PostgresIaCInventoryStore: iac.NewPostgresIaCInventoryStore(db),
			candByUID:                 candByUID,
		},
		Graph: liveIaCStateResourceGraphStub{candByUID: candByUID},
	}
	h.Mount(mux)

	getPage := func(params url.Values, authCtx *AuthContext) struct {
		Resources []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"resources"`
		Truncated bool                 `json:"truncated"`
		Summary   iac.InventorySummary `json:"summary"`
	} {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v0/iac/resources?"+params.Encode(), nil)
		if authCtx != nil {
			req = req.WithContext(ContextWithAuthContext(req.Context(), *authCtx))
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/v0/iac/resources?%s status = %d, body = %s", params.Encode(), rec.Code, rec.Body.String())
		}
		var resp struct {
			Resources []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"resources"`
			Truncated bool                 `json:"truncated"`
			Summary   iac.InventorySummary `json:"summary"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		return resp
	}

	ecsResp := getPage(url.Values{
		"kind":     {"state-resource"},
		"type":     {"aws_ecs_cluster"},
		"provider": {"aws"},
		"limit":    {"10"},
	}, nil)
	if len(ecsResp.Resources) != 1 || ecsResp.Resources[0].Name != "module.ecs.aws_ecs_cluster.supply-chain-demo" {
		t.Fatalf("cassette state-resource search = %#v, want [module.ecs.aws_ecs_cluster.supply-chain-demo]", ecsResp.Resources)
	}

	seenLogs := make(map[string]struct{}, 3)
	seenLots := make(map[string]struct{}, 70)
	var afterName, afterID, prevName, prevID string
	for page := range 200 {
		q := url.Values{
			"kind":     {"state-resource"},
			"type":     {"aws_s3_bucket"},
			"provider": {"aws"},
			"limit":    {"1"},
		}
		if afterName != "" {
			q.Set("after_name", afterName)
			q.Set("after_id", afterID)
		}
		resp := getPage(q, nil)
		if len(resp.Resources) == 0 {
			break
		}
		row := resp.Resources[0]
		if prevName != "" && (row.Name < prevName || (row.Name == prevName && row.ID <= prevID)) {
			t.Fatalf("non-monotonic order at page %d: prev=(%q,%q) cur=(%q,%q)", page, prevName, prevID, row.Name, row.ID)
		}
		prevName, prevID = row.Name, row.ID
		afterName, afterID = row.Name, row.ID
		switch row.Name {
		case "aws_s3_bucket.logs":
			seenLogs[row.ID] = struct{}{}
		case "aws_s3_bucket.lots":
			seenLots[row.ID] = struct{}{}
		}
	}
	if len(seenLogs) != 3 {
		t.Fatalf("aws_s3_bucket.logs paged count = %d, want 3", len(seenLogs))
	}
	if len(seenLots) != 70 {
		t.Fatalf("aws_s3_bucket.lots paged count = %d, want 70 (exceeding old +64 cap)", len(seenLots))
	}

	// Prove Finding 3 live on Postgres 18: seed one active TerraformResource and one
	// TerraformBackend, then assert CTE + read-model table parity and scoped isolation.
	const repoScope = "git-repository-scope:repository:infra-live"
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, 'repository', 'git', 'repository:infra-live', 'git', $1, now(), now(), 'active', NULL)`, repoScope); err != nil {
		t.Fatalf("insert repo scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, status, observed_at, ingested_at, trigger_kind)
VALUES ('gen-repo-live', $1, 'active', now(), now(), 'scheduled')`, repoScope); err != nil {
		t.Fatalf("insert repo generation: %v", err)
	}
	for _, ent := range []struct{ factID, entID, name, etype, rtype, provider string }{
		{"fact-res-live", "ce-res-live", "aws_s3_bucket.app", "TerraformResource", "aws_s3_bucket", "aws"},
		{"fact-be-live", "ce-be-live", "s3", "TerraformBackend", "s3", "terraform"},
	} {
		payload, _ := json.Marshal(map[string]any{
			"entity_id":     ent.entID,
			"entity_name":   ent.name,
			"entity_type":   ent.etype,
			"repo_id":       "repository:infra-live",
			"relative_path": "main.tf",
			"entity_metadata": map[string]any{
				"resource_type": ent.rtype,
				"provider":      ent.provider,
			},
		})
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
  collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES ($1, $2, 'gen-repo-live', 'content_entity', $1, '1.0.0', 'git', 1, 'declared', 'git', $1, now(), now(), false, $3::jsonb, fact_domain_family('content_entity'))`,
			ent.factID, repoScope, payload); err != nil {
			t.Fatalf("insert content entity %s: %v", ent.factID, err)
		}
	}

	// 1. CTE path: fence the read model so unscoped reads exercise the CTE path;
	// kind=backend and kind=state-resource include backend=1 and state-resource=81 (8 cassette + 73 shared)
	if _, err := db.ExecContext(ctx, `
INSERT INTO infra_resource_entity_dirty_repos (repo_id, marked_at)
VALUES ('repository:infra-live', now())`); err != nil {
		t.Fatalf("seed dirty fence mark: %v", err)
	}
	cteBackend := getPage(url.Values{"kind": {"backend"}, "include_facets": {"true"}, "limit": {"10"}}, nil)
	if cteBackend.Summary.ByKind["backend"] != 1 || cteBackend.Summary.ByKind["state-resource"] != 81 || cteBackend.Summary.ByKind["resource"] != 1 || cteBackend.Summary.Total != 83 {
		t.Fatalf("CTE backend summary = %+v, want backend=1 state-resource=81 resource=1 total=83", cteBackend.Summary)
	}
	cteState := getPage(url.Values{"kind": {"state-resource"}, "include_facets": {"true"}, "limit": {"10"}}, nil)
	if cteState.Summary.ByKind["backend"] != 1 || cteState.Summary.ByKind["state-resource"] != 81 || cteState.Summary.Total != 83 {
		t.Fatalf("CTE state-resource summary = %+v, want backend=1 state-resource=81 total=83", cteState.Summary)
	}

	// 2. Default kind=resource preserves legacy three-kind totals (B-7 snapshot contract)
	legacyRes := getPage(url.Values{"kind": {"resource"}, "include_facets": {"true"}, "limit": {"10"}}, nil)
	if legacyRes.Summary.Total != 1 || legacyRes.Summary.ByKind["resource"] != 1 {
		t.Fatalf("legacy kind=resource summary = %+v, want total=1 resource=1", legacyRes.Summary)
	}
	if _, hasBackend := legacyRes.Summary.ByKind["backend"]; hasBackend {
		t.Fatalf("legacy kind=resource summary unexpectedly included backend: %+v", legacyRes.Summary.ByKind)
	}

	// 3. Scoped token with repo grant only fails closed on non-repo-bound state-resource rows
	scopedState := getPage(url.Values{"kind": {"state-resource"}, "include_facets": {"true"}, "limit": {"10"}}, &AuthContext{
		Mode:                 AuthModeScoped,
		TenantID:             "tenant-live",
		AllowedRepositoryIDs: []string{"repository:infra-live"},
	})
	if scopedState.Summary.ByKind["state-resource"] != 0 || scopedState.Summary.ByKind["backend"] != 1 || scopedState.Summary.Total != 2 {
		t.Fatalf("scoped repo-only state-resource summary = %+v, want state-resource=0 backend=1 total=2", scopedState.Summary)
	}

	// 4. Read-model table path: mark infra_resource_entities ready and prove list.go TerraformBackend CASE fires with CTE parity
	if _, err := db.ExecContext(ctx, `
INSERT INTO infra_resource_entities (entity_id, repo_id, relative_path, label, entity_name, resource_type, provider, updated_at)
VALUES ('ce-res-live', 'repository:infra-live', 'main.tf', 'TerraformResource', 'aws_s3_bucket.app', 'aws_s3_bucket', 'aws', now()),
       ('ce-be-live', 'repository:infra-live', 'main.tf', 'TerraformBackend', 's3', 's3', 'terraform', now())`); err != nil {
		t.Fatalf("seed infra_resource_entities: %v", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM infra_resource_entity_dirty_repos`); err != nil {
		t.Fatalf("clear dirty fence marks: %v", err)
	}
	tableBackend := getPage(url.Values{"kind": {"backend"}, "include_facets": {"true"}, "limit": {"10"}}, nil)
	if tableBackend.Summary.ByKind["backend"] != 1 || tableBackend.Summary.ByKind["state-resource"] != 81 || tableBackend.Summary.ByKind["resource"] != 1 || tableBackend.Summary.Total != 83 {
		t.Fatalf("read-model table backend summary = %+v, want backend=1 state-resource=81 resource=1 total=83", tableBackend.Summary)
	}
}

func openCloudResourceDisposableQueryLiveDB(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_TEST_CONTENT_INDEX_POSTGRES_DSN"))
	optIn := strings.TrimSpace(os.Getenv("ESHU_TEST_CONTENT_INDEX_POSTGRES_DISPOSABLE"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DSN"))
		optIn = strings.TrimSpace(os.Getenv("ESHU_TEST_DOCUMENTATION_INDEX_POSTGRES_DISPOSABLE"))
	}
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
		optIn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DISPOSABLE"))
	}
	adminDSN := dsn
	if adminDSN != "" {
		var err error
		adminDSN, err = postgresproof.WithDatabase(adminDSN, "postgres")
		if err != nil {
			t.Fatalf("derive admin DSN: %v", err)
		}
	}
	_, database := postgresproof.OpenDisposableBootstrapDatabase(t, adminDSN, optIn, 5*time.Minute, func(ctx context.Context, database *sql.DB) error {
		return storagepostgres.ApplyBootstrap(ctx, storagepostgres.SQLDB{DB: database})
	})
	database.SetMaxOpenConns(8)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return database, ctx
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12223 disposable PostgreSQL 18.6 proof of real tfstatev1 cassette state-resource decoding and 73-scope shared-address limit=1 keyset pagination through GET /api/v0/iac/resources
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_POSTGRES_DISPOSABLE

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/iac"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type recordingIaCInventoryStore struct {
	inner     iac.InventoryStore
	candByUID map[string]iac.InventoryCandidate
}

func (s *recordingIaCInventoryStore) SearchActive(ctx context.Context, search iac.InventorySearch, access querycontract.RepositoryAccessFilter) ([]iac.InventoryCandidate, error) {
	rows, err := s.inner.SearchActive(ctx, search, access)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		s.candByUID[row.ID] = row
	}
	return rows, nil
}

func (s *recordingIaCInventoryStore) Summary(ctx context.Context, access querycontract.RepositoryAccessFilter, limit int) (iac.InventorySummary, error) {
	return s.inner.Summary(ctx, access, limit)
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
	db, ctx := openAWSServiceSliceLiveDB(t)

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
  observed_at, ingested_at, is_tombstone, payload
) VALUES ($1, $2, $3, $4, $5, '1.0.0', 'terraform_state', 1, 'observed', 'terraform_state', $1, now(), now(), false, $6::jsonb)`,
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
  observed_at, ingested_at, is_tombstone, payload
) VALUES ($1, $2, $3, 'terraform_state_snapshot', 'snap', '1.0.0', 'terraform_state', 1, 'observed', 'terraform_state', $1, now(), now(), false, $4::jsonb),
         ($5, $2, $3, 'terraform_state_resource', $6, '1.0.0', 'terraform_state', 1, 'observed', 'terraform_state', $5, now(), now(), false, $7::jsonb)`,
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
  observed_at, ingested_at, is_tombstone, payload
) VALUES ($1, $2, $3, 'terraform_state_resource', $4, '1.0.0', 'terraform_state', 1, 'observed', 'terraform_state', $1, now(), now(), false, $5::jsonb)`,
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
			inner:     iac.NewPostgresIaCInventoryStore(db),
			candByUID: candByUID,
		},
		Graph: liveIaCStateResourceGraphStub{candByUID: candByUID},
	}
	h.Mount(mux)

	getPage := func(params url.Values) struct {
		Resources []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"resources"`
		Truncated bool `json:"truncated"`
	} {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v0/iac/resources?"+params.Encode(), nil)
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
			Truncated bool `json:"truncated"`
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
	})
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
		resp := getPage(q)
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
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12770 disposable PostgreSQL 18 least-privilege proof of the scope_retirements manifest: verifies dry-run preview, mark-and-fence enqueue, status readback, same-key resume, different-key conflict, denied statements outside the manifest, and ProbeSchema compatibility under all plan_cache_modes
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/query"
)

func TestScopeRetirementsLeastPrivilegeLive(t *testing.T) {
	db := openLiveDatabase(t)
	grants := operationGrants(t, mutation.ScopeRetirements)
	auditRole := db.createRole(t, mutation.AuditAppendGrants())

	for _, mode := range planModes {
		t.Run("sufficient/"+mode, func(t *testing.T) {
			scopeID := fmt.Sprintf("oci-registry://ghcr.io/acme/lp-%s-%s", mode, randomHex(t, 4))
			genID := "gen-" + randomHex(t, 6)
			now := time.Now().UTC()
			db.exec(`INSERT INTO ingestion_scopes
				(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
				VALUES ($1, 'container_registry_repository', 'oci_registry', $1, 'oci_registry', $1, $2, $2, 'active', $3, '{}'::jsonb)`,
				scopeID, now, genID)
			db.exec(`INSERT INTO scope_generations
				(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
				VALUES ($1, $2, 'snapshot', $3, $3, 'active', '{}'::jsonb)`,
				genID, scopeID, now)

			opRole := db.createRole(t, grants)
			mux := opMux(t, db, mutation.MountScopeRetirements, opRole, auditRole, mode, nil)

			// 1. Dry-run preview (default dry_run=true).
			dryRec := postSharedJSON(mux, scopeRetirementsRoute, fmt.Sprintf(`{"scope_ids":[%q]}`, scopeID))
			if dryRec.Code != http.StatusOK {
				t.Fatalf("dry_run status = %d body=%s, want 200", dryRec.Code, dryRec.Body.String())
			}

			// 2. Real enqueue (dry_run=false + confirm_scope_ids).
			idemKey := "key-" + randomHex(t, 6)
			enqBody := fmt.Sprintf(`{"scope_ids":[%q],"reason":"orphan scope","idempotency_key":%q,"dry_run":false,"confirm_scope_ids":[%q]}`,
				scopeID, idemKey, scopeID)
			enqRec := postSharedJSON(mux, scopeRetirementsRoute, enqBody)
			if enqRec.Code != http.StatusAccepted {
				t.Fatalf("enqueue status = %d body=%s, want 202", enqRec.Code, enqRec.Body.String())
			}
			var enqResp struct {
				Duplicate   bool `json:"duplicate"`
				Retirements []struct {
					RetirementID string `json:"retirement_id"`
					State        string `json:"state"`
					Phase        string `json:"phase"`
				} `json:"retirements"`
			}
			if err := json.Unmarshal(enqRec.Body.Bytes(), &enqResp); err != nil {
				t.Fatalf("decode enqueue: %v", err)
			}
			if enqResp.Duplicate || len(enqResp.Retirements) != 1 || enqResp.Retirements[0].Phase != "fenced" {
				t.Fatalf("unexpected enqueue response: %+v", enqResp)
			}
			retID := enqResp.Retirements[0].RetirementID

			// 3. Same-key re-POST resumes with duplicate=true.
			dupRec := postSharedJSON(mux, scopeRetirementsRoute, enqBody)
			if dupRec.Code != http.StatusAccepted || !strings.Contains(dupRec.Body.String(), `"duplicate":true`) {
				t.Fatalf("same-key re-POST status=%d body=%s, want 202 duplicate=true", dupRec.Code, dupRec.Body.String())
			}

			// 4. Different-key re-POST returns 409.
			diffBody := fmt.Sprintf(`{"scope_ids":[%q],"reason":"orphan scope","idempotency_key":"other-key","dry_run":false,"confirm_scope_ids":[%q]}`,
				scopeID, scopeID)
			diffRec := postSharedJSON(mux, scopeRetirementsRoute, diffBody)
			if diffRec.Code != http.StatusConflict {
				t.Fatalf("different-key status=%d body=%s, want 409", diffRec.Code, diffRec.Body.String())
			}

			// 5. GET status readback returns 200.
			getReq := httptest.NewRequest(http.MethodGet, scopeRetirementsRoute+"/"+retID, nil)
			getReq = getReq.WithContext(query.ContextWithSharedAuthContext(getReq.Context()))
			getRec := httptest.NewRecorder()
			mux.ServeHTTP(getRec, getReq)
			if getRec.Code != http.StatusOK || !strings.Contains(getRec.Body.String(), retID) {
				t.Fatalf("GET status=%d body=%s, want 200 containing %s", getRec.Code, getRec.Body.String(), retID)
			}
		})
	}

	t.Run("denied outside manifest", func(t *testing.T) {
		opPool := db.rolePool(t, db.createRole(t, grants), minimalityMode)
		requireDenied(t, db, opPool, "scope_retirements role", []string{
			`DELETE FROM ingestion_scopes WHERE scope_id = 'denied'`,
			`DELETE FROM scope_retirements WHERE retirement_id = 'denied'`,
			`UPDATE scope_retirements SET state = 'complete' WHERE retirement_id = 'denied'`,
			`SELECT payload FROM ingestion_scopes LIMIT 1`,
			`SELECT payload FROM fact_records LIMIT 1`,
		})
	})

	t.Run("schema probe", func(t *testing.T) {
		requireFindings(t, db.probeAs(t, probedGrants(grants), grants), mutation.SchemaCompatible)
		seq := findUnit(t, grants, epochSequence, mutation.PrivilegeUsage, "")
		requireFindings(t, db.probeAs(t, probedGrants(withoutUnit(grants, seq)), grants), mutation.SchemaIncompatible,
			mutation.SchemaFinding{
				Kind: mutation.FindingPrivilegeMissing, Schema: "public", Relation: epochSequence, Privilege: mutation.PrivilegeUsage,
			})
	})
}

func postSharedJSON(mux *http.ServeMux, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(query.ContextWithSharedAuthContext(req.Context()))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

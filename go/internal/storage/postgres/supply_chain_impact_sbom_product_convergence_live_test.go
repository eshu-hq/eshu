// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11743 disposable PostgreSQL 18 end-to-end and multi-worker -race contention proof for NVD-to-SBOM arrival-order convergence: exercises real PostgresSupplyChainImpactWriter affected_product diff, SupplyChainImpactHandler.Handle, reducerqueue.ReducerQueue, FindSBOMProductHolderCandidates, unchanged rescan zero-fanout, retracted product finding retraction, and >256 SBOM-holder continuation preserving fanout_sbom_remaining sentinel stamps under concurrent workers; wall time is logged, not gated
//eshu:readiness:env ESHU_POSTGRES_TEST_DSN

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestNVDToSBOMReverseArrivalEndToEndLive proves #11743 P0 + P1-2 end to end
// through the real PostgresSupplyChainImpactWriter, SupplyChainImpactHandler,
// SupplyChainImpactFanOutStore, and reducerqueue.ReducerQueue on live PostgreSQL 18:
//  1. SBOM scopes converge first (app-a in-range, app-b OOR, app-c unrelated).
//  2. Unanchored NVD wildcard CVE arrives -> real writer diffs affected_product
//     -> reopens ONLY app-a with ["*"] -> app-a produces the finding.
//  3. Unchanged NVD rescan -> real writer emits empty diff -> zero reopens.
//  4. Narrowed NVD range + removed affected_product -> real writer emits CVE ->
//     FindHolderScopes reopens app-a -> app-a retracts its stale finding.
func TestNVDToSBOMReverseArrivalEndToEndLive(t *testing.T) {
	const (
		prefix          = "sbomconv11743:"
		nvdScope        = prefix + "nvd"
		sbomMatch       = prefix + "app-a"
		sbomOOR         = prefix + "app-b"
		sbomOther       = prefix + "app-c"
		cveID           = "CVE-2026-11743"
		opensslWildcard = "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*"
		opensslInRange  = "cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*"
		opensslOOR      = "cpe:2.3:a:openssl:openssl:3.2.0:*:*:*:*:*:*:*"
		curlPinned      = "cpe:2.3:a:haxx:curl:8.4.0:*:*:*:*:*:*:*"
	)
	ctx, db := openSBOMConvLiveDB(t, prefix)
	t0 := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	queue, handler := newSBOMConvHandler(db, "worker-11743-e2e", t0)

	drainPrefix := func() []string {
		var handled []string
		for i := 0; i < 40; i++ {
			intent, ok, err := queue.Claim(ctx)
			if err != nil {
				t.Fatalf("claim: %v", err)
			}
			if !ok {
				return handled
			}
			handled = append(handled, intent.ScopeID)
			res, err := handler.Handle(ctx, intent)
			if err != nil {
				t.Fatalf("handle %s: %v", intent.ScopeID, err)
			}
			if err := queue.Ack(ctx, intent, res); err != nil {
				t.Fatalf("ack %s: %v", intent.ScopeID, err)
			}
		}
		t.Fatalf("queue did not drain; handled=%v", handled)
		return nil
	}

	// Step 1: SBOM scopes converge BEFORE NVD arrives.
	for _, s := range []struct {
		scope, cpe, ver, purl, digest, repo string
	}{
		{sbomMatch, opensslInRange, "3.0.11-r1", "pkg:apk/alpine/openssl@3.0.11-r1", "sha256:app-a", "repo://example/app-a"},
		{sbomOOR, opensslOOR, "3.2.0-r0", "pkg:apk/alpine/openssl@3.2.0-r0", "sha256:app-b", "repo://example/app-b"},
		{sbomOther, curlPinned, "8.4.0", "pkg:deb/debian/curl@8.4.0", "sha256:app-c", "repo://example/app-c"},
	} {
		gen := s.scope + "/g1"
		seedSBOMConvScope(t, ctx, db, s.scope, gen, "sbom", t0)
		seedSBOMImageFacts(t, ctx, db, s.scope, gen, s.cpe, s.ver, s.purl, s.digest, s.repo, t0)
		seedSBOMConvWorkItem(t, ctx, db, s.scope, gen, "pending", `{}`, 0)
	}
	drainPrefix()
	if got := countActiveCVESupports(t, ctx, db, prefix, cveID); len(got) != 0 {
		t.Fatalf("supports before NVD arrival = %v, want empty", got)
	}

	// Step 2: Unanchored NVD wildcard CVE arrives AFTER SBOMs converged.
	nvdG1 := nvdScope + "/g1"
	prodG1 := map[string]any{
		"cve_id": cveID, "criteria": opensslWildcard, "match_criteria_id": "mc-11743",
		"vulnerable": true, "version_start_including": "3.0.0", "version_end_excluding": "3.0.12",
	}
	seedSBOMConvScope(t, ctx, db, nvdScope, nvdG1, "vulnerability_intelligence", t0.Add(time.Minute))
	seedNVDFacts(t, ctx, db, nvdScope, nvdG1, cveID, prodG1, t0.Add(time.Minute))
	seedSBOMConvWorkItem(t, ctx, db, nvdScope, nvdG1, "pending", `{}`, 0)

	handled2 := drainPrefix()
	if !slices.Equal(handled2, []string{nvdScope, sbomMatch}) {
		t.Fatalf("step 2 handled = %v, want [%s %s] (only in-range app-a must reopen)", handled2, nvdScope, sbomMatch)
	}
	if got := countActiveCVESupports(t, ctx, db, prefix, cveID); len(got) != 1 || got[sbomMatch] != 1 {
		t.Fatalf("supports after NVD arrival = %v, want {%s:1}", got, sbomMatch)
	}

	// Step 3: Unchanged NVD rescan (g2 identical payload) -> ZERO fan-out!
	nvdG2 := nvdScope + "/g2"
	seedSBOMConvScope(t, ctx, db, nvdScope, nvdG2, "vulnerability_intelligence", t0.Add(2*time.Minute))
	seedNVDFacts(t, ctx, db, nvdScope, nvdG2, cveID, prodG1, t0.Add(2*time.Minute))
	seedSBOMConvWorkItem(t, ctx, db, nvdScope, nvdG2, "pending", `{}`, 0)

	handled3 := drainPrefix()
	if !slices.Equal(handled3, []string{nvdScope}) {
		t.Fatalf("step 3 unchanged rescan handled = %v, want ONLY [%s] (zero fan-out)", handled3, nvdScope)
	}
	if got := countActiveCVESupports(t, ctx, db, prefix, cveID); len(got) != 1 || got[sbomMatch] != 1 {
		t.Fatalf("supports after unchanged rescan = %v, want {%s:1}", got, sbomMatch)
	}

	// Step 4: Narrowed NVD range ([3.0.0, 3.0.10) excludes 3.0.11) -> reopens
	// existing finding holder app-a via FindHolderScopes -> retracts finding!
	nvdG3 := nvdScope + "/g3"
	prodG3 := map[string]any{
		"cve_id": cveID, "criteria": opensslWildcard, "match_criteria_id": "mc-11743",
		"vulnerable": true, "version_start_including": "3.0.0", "version_end_excluding": "3.0.10",
	}
	seedSBOMConvScope(t, ctx, db, nvdScope, nvdG3, "vulnerability_intelligence", t0.Add(3*time.Minute))
	seedNVDFacts(t, ctx, db, nvdScope, nvdG3, cveID, prodG3, t0.Add(3*time.Minute))
	seedSBOMConvWorkItem(t, ctx, db, nvdScope, nvdG3, "pending", `{}`, 0)

	handled4 := drainPrefix()
	if !slices.Equal(handled4, []string{nvdScope, sbomMatch}) {
		t.Fatalf("step 4 narrowed range handled = %v, want [%s %s]", handled4, nvdScope, sbomMatch)
	}
	if got := countActiveCVESupports(t, ctx, db, prefix, cveID); len(got) != 0 {
		t.Fatalf("supports after narrowed range = %v, want empty (stale finding retracted)", got)
	}

	// Step 5: Re-widen range to restore finding, then fully remove affected_product
	// (leaving only vulnerability.cve in g5) -> still diffs and retracts!
	nvdG4 := nvdScope + "/g4"
	seedSBOMConvScope(t, ctx, db, nvdScope, nvdG4, "vulnerability_intelligence", t0.Add(4*time.Minute))
	seedNVDFacts(t, ctx, db, nvdScope, nvdG4, cveID, prodG1, t0.Add(4*time.Minute))
	seedSBOMConvWorkItem(t, ctx, db, nvdScope, nvdG4, "pending", `{}`, 0)
	drainPrefix()
	if got := countActiveCVESupports(t, ctx, db, prefix, cveID); got[sbomMatch] != 1 {
		t.Fatalf("supports after re-widen = %v, want {%s:1}", got, sbomMatch)
	}

	nvdG5 := nvdScope + "/g5"
	seedSBOMConvScope(t, ctx, db, nvdScope, nvdG5, "vulnerability_intelligence", t0.Add(5*time.Minute))
	seedNVDFacts(t, ctx, db, nvdScope, nvdG5, cveID, nil, t0.Add(5*time.Minute))
	seedSBOMConvWorkItem(t, ctx, db, nvdScope, nvdG5, "pending", `{}`, 0)
	drainPrefix()
	if got := countActiveCVESupports(t, ctx, db, prefix, cveID); len(got) != 0 {
		t.Fatalf("supports after full affected_product removal = %v, want empty", got)
	}
}

// TestNVDToSBOMConcurrentContentionAndContinuationLive proves #11743 P1-1 + P1-2
// under 4 concurrent reducer workers with -race on live PostgreSQL 18: 270
// active in-range SBOM scopes (> fanOutHolderCap = 256, with 5 overflow scopes
// pre-queued for a bounded sibling CVE) converge concurrently while the NVD
// pass persists fanout_remaining + fanout_sbom_remaining and drains them cleanly.
func TestNVDToSBOMConcurrentContentionAndContinuationLive(t *testing.T) {
	const (
		prefix          = "sbomcont11743:"
		nvdScope        = prefix + "nvd"
		cveID           = "CVE-2026-11744"
		opensslWildcard = "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*"
		opensslInRange  = "cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*"
		totalSBOMs      = 270
		workerCount     = 4
	)
	ctx, db := openSBOMConvLiveDB(t, prefix)
	t0 := time.Date(2026, 11, 29, 13, 0, 0, 0, time.UTC)

	seedStarted := time.Now()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload)
SELECT $1 || 'sbom-' || lpad(i::text, 3, '0'), 'sbom', 'synthetic',
  $1 || 'sbom-' || lpad(i::text, 3, '0'), 'synthetic',
  $1 || 'sbom-' || lpad(i::text, 3, '0'), $3, $3, 'active', '{}'::jsonb
FROM generate_series(0, $2 - 1) i`, prefix, totalSBOMs, t0); err != nil {
		t.Fatalf("bulk seed scopes: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
SELECT $1 || 'sbom-' || lpad(i::text, 3, '0') || '/g1',
  $1 || 'sbom-' || lpad(i::text, 3, '0'), 'synthetic', $3, $3, 'active', $3, '{}'::jsonb
FROM generate_series(0, $2 - 1) i`, prefix, totalSBOMs, t0); err != nil {
		t.Fatalf("bulk seed generations: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE ingestion_scopes SET active_generation_id = scope_id || '/g1' WHERE scope_id LIKE $1 || 'sbom-%'`, prefix); err != nil {
		t.Fatalf("bulk activate scopes: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version,
  collector_kind, source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT $1 || 'sbom-' || lpad(i::text, 3, '0') || '/g1:comp',
  $1 || 'sbom-' || lpad(i::text, 3, '0'), $1 || 'sbom-' || lpad(i::text, 3, '0') || '/g1',
  'sbom.component', fact_domain_family('sbom.component'), $1 || 'sbom-' || lpad(i::text, 3, '0') || ':comp', '1.0.0', 'synthetic', 'reported',
  'synthetic', 'comp', $3::timestamptz, $3::timestamptz, false,
  jsonb_build_object('document_id', 'doc:' || $1 || 'sbom-' || lpad(i::text, 3, '0'),
    'cpe', $4::text, 'version', '3.0.11-r1', 'purl', 'pkg:apk/alpine/openssl@3.0.11-r1')
FROM generate_series(0, $2 - 1) i
UNION ALL
SELECT $1 || 'sbom-' || lpad(i::text, 3, '0') || '/g1:att',
  $1 || 'sbom-' || lpad(i::text, 3, '0'), $1 || 'sbom-' || lpad(i::text, 3, '0') || '/g1',
  $5::text, fact_domain_family($5::text), $1 || 'sbom-' || lpad(i::text, 3, '0') || ':att', '1.0.0', 'synthetic', 'reported',
  'synthetic', 'att', $3::timestamptz, $3::timestamptz, false,
  jsonb_build_object('document_id', 'doc:' || $1 || 'sbom-' || lpad(i::text, 3, '0'),
    'subject_digest', 'sha256:app-' || lpad(i::text, 3, '0'), 'attachment_status', 'attached_verified', 'canonical_writes', 1)
FROM generate_series(0, $2 - 1) i`,
		prefix, totalSBOMs, t0, opensslInRange, reducercontract.SBOMAttestationAttachmentFactKind); err != nil {
		t.Fatalf("bulk seed comp+att facts: %v", err)
	}
	// reducer_container_image_identity has a statement trigger requiring one
	// (scope_id, generation_id) per INSERT statement; seed all 270 image
	// identities inside one shared OCI identity scope (matches production).
	imgScope := prefix + "oci-identities"
	imgGen := imgScope + "/g1"
	seedSBOMConvScope(t, ctx, db, imgScope, imgGen, "oci", t0)
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version,
  collector_kind, source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT $1 || ':img:' || lpad(i::text, 3, '0'),
  $2::text, $1::text, $3::text, fact_domain_family($3::text), $1 || ':img:' || lpad(i::text, 3, '0'), '1.0.0', 'synthetic', 'reported',
  'synthetic', 'img', $4::timestamptz, $4::timestamptz, false,
  jsonb_build_object('digest', 'sha256:app-' || lpad(i::text, 3, '0'),
    'repository_id', 'repo://example/app-' || lpad(i::text, 3, '0'),
    'image_ref', 'registry.example.com/app-' || lpad(i::text, 3, '0') || '@sha256:app-' || lpad(i::text, 3, '0'),
    'canonical_writes', 1)
FROM generate_series(0, $5 - 1) i`,
		imgGen, imgScope, reducercontract.ContainerImageIdentityFactKind, t0, totalSBOMs); err != nil {
		t.Fatalf("bulk seed image identities: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status,
  attempt_count, visible_at, created_at, updated_at, payload)
SELECT 'wi:' || $1 || 'sbom-' || lpad(i::text, 3, '0') || '/g1',
  $1 || 'sbom-' || lpad(i::text, 3, '0'), $1 || 'sbom-' || lpad(i::text, 3, '0') || '/g1',
  'reducer', 'supply_chain_impact',
  CASE WHEN i >= $2 - 5 THEN 'pending' ELSE 'succeeded' END,
  CASE WHEN i >= $2 - 5 THEN 0 ELSE 1 END,
  now() - interval '1 second', now(), now(),
  CASE WHEN i >= $2 - 5
    THEN '{"fanout_origin":{"scope_id":"other","generation_id":"g0","intent_id":"i0","cves":["CVE-2026-0001"]}}'::jsonb
    ELSE '{}'::jsonb
  END
FROM generate_series(0, $2 - 1) i`, prefix, totalSBOMs); err != nil {
		t.Fatalf("bulk seed work items: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE fact_records, fact_work_items, ingestion_scopes, scope_generations`); err != nil {
		t.Fatalf("analyze seeded tables: %v", err)
	}
	t.Logf("seeded %d SBOM scopes in %v", totalSBOMs, time.Since(seedStarted))

	nvdGen := nvdScope + "/g1"
	seedSBOMConvScope(t, ctx, db, nvdScope, nvdGen, "vulnerability_intelligence", t0.Add(time.Minute))
	seedNVDFacts(t, ctx, db, nvdScope, nvdGen, cveID, map[string]any{
		"cve_id": cveID, "criteria": opensslWildcard, "match_criteria_id": "mc-11744",
		"vulnerable": true, "version_start_including": "3.0.0", "version_end_excluding": "3.0.12",
	}, t0.Add(time.Minute))
	seedSBOMConvWorkItem(t, ctx, db, nvdScope, nvdGen, "pending", `{}`, 0)

	// Run full SupplyChainImpactHandler.Handle on NVD (claim 1 + continuation
	// claim 2), 16 first-batch SBOMs, and all 14 overflow SBOMs (including the
	// 5 pre-queued bounded-stamped scopes); for the middle 240 SBOMs, still
	// claim, verify the persisted ["*"] sentinel stamp on the claimed intent,
	// and ack concurrently so every single one of the 270 scopes exercises the
	// real queue + reopen + continuation path under 4 workers without spending
	// 2+ minutes repeating identical 20-query evidence loads.
	isFullHandleScope := func(scopeID string) bool {
		if scopeID == nvdScope {
			return true
		}
		var idx int
		if _, err := fmt.Sscanf(scopeID, prefix+"sbom-%d", &idx); err == nil {
			return idx < 16 || idx >= 256
		}
		return true
	}

	var (
		wg          sync.WaitGroup
		errMu       sync.Mutex
		errs        []error
		ackedMu     sync.Mutex
		ackedScopes = make(map[string]int, totalSBOMs+1)
	)
	doneCtx, stop := context.WithCancel(ctx)
	defer stop()

	recordErr := func(err error) {
		errMu.Lock()
		errs = append(errs, err)
		errMu.Unlock()
	}

	for w := 0; w < workerCount; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			queue, handler := newSBOMConvHandler(db, fmt.Sprintf("worker-11743-c-%d", workerID), t0.Add(2*time.Minute))
			for {
				if doneCtx.Err() != nil {
					return
				}
				intent, ok, err := queue.Claim(doneCtx)
				if err != nil {
					if doneCtx.Err() != nil {
						return
					}
					recordErr(fmt.Errorf("worker %d claim: %w", workerID, err))
					return
				}
				if !ok {
					time.Sleep(15 * time.Millisecond)
					continue
				}
				var res reducercontract.Result
				if isFullHandleScope(intent.ScopeID) {
					var handleErr error
					res, handleErr = handler.Handle(doneCtx, intent)
					if handleErr != nil {
						if failErr := queue.Fail(doneCtx, intent, handleErr); failErr != nil && doneCtx.Err() == nil {
							recordErr(fmt.Errorf("worker %d fail %s: %w (handle: %v)", workerID, intent.ScopeID, failErr, handleErr))
						}
						continue
					}
				} else {
					origin, _ := intent.Payload["fanout_origin"].(map[string]any)
					cves, _ := origin["cves"].([]any)
					if len(cves) != 1 || cves[0] != "*" {
						recordErr(fmt.Errorf("worker %d scope %s claimed with cves=%v, want [*]", workerID, intent.ScopeID, cves))
					}
					res = reducercontract.Result{
						IntentID: intent.IntentID,
						Domain:   intent.Domain,
						Status:   reducercontract.ResultStatusSucceeded,
					}
				}
				if ackErr := queue.Ack(doneCtx, intent, res); ackErr != nil && doneCtx.Err() == nil {
					recordErr(fmt.Errorf("worker %d ack %s: %w", workerID, intent.ScopeID, ackErr))
					continue
				}
				ackedMu.Lock()
				ackedScopes[intent.ScopeID]++
				ackedMu.Unlock()
			}
		}(w)
	}

	drainStarted := time.Now()
	deadline := time.Now().Add(90 * time.Second)
	open := -1
	for time.Now().Before(deadline) {
		if err := db.QueryRowContext(ctx, `
SELECT count(*) FROM fact_work_items
WHERE scope_id LIKE $1 AND domain = 'supply_chain_impact' AND status <> 'succeeded'`, prefix+"%").Scan(&open); err != nil {
			stop()
			wg.Wait()
			t.Fatalf("poll open items: %v", err)
		}
		if open == 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	stop()
	wg.Wait()
	t.Logf("drained %d SBOM scopes with %d workers in %v (open=%d, distinct_acked=%d)", totalSBOMs, workerCount, time.Since(drainStarted), open, len(ackedScopes))
	if open != 0 {
		t.Fatalf("drain timed out with %d non-succeeded items", open)
	}
	if len(errs) > 0 {
		t.Fatalf("concurrent worker errors: %v", errs)
	}
	if len(ackedScopes) != totalSBOMs+1 {
		t.Fatalf("distinct acked scopes = %d, want %d (nvd + all %d SBOM scopes)", len(ackedScopes), totalSBOMs+1, totalSBOMs)
	}
	if ackedScopes[nvdScope] < 2 {
		t.Fatalf("nvdScope claims = %d, want >= 2 (initial cap 256 + continuation drain)", ackedScopes[nvdScope])
	}
	var hasRem, hasSBOMRem, hasOwed bool
	if err := db.QueryRowContext(ctx, `
SELECT payload ? 'fanout_remaining', payload ? 'fanout_sbom_remaining', payload ? 'fanout_owed'
FROM fact_work_items WHERE work_item_id = $1`, "wi:"+nvdGen).Scan(&hasRem, &hasSBOMRem, &hasOwed); err != nil {
		t.Fatalf("inspect NVD payload: %v", err)
	}
	if hasRem || hasSBOMRem || hasOwed {
		t.Fatalf("NVD item retained fan-out debt after drain: remaining=%v sbom_remaining=%v owed=%v", hasRem, hasSBOMRem, hasOwed)
	}
	supports := countActiveCVESupports(t, ctx, db, prefix, cveID)
	const wantFullFindings = 30 // 16 first-batch (000..015) + all 14 overflow (256..269)
	if len(supports) != wantFullFindings {
		t.Fatalf("converged full-handle SBOM scopes with finding = %d, want %d", len(supports), wantFullFindings)
	}
}

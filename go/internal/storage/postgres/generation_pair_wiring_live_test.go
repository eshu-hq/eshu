// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/impact"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

// pairWiringCountingDB records every query the handler's loaders issue
// through the factstore.FactStore ExecQueryer, so the wiring proof can attribute the
// scanner-analysis stage to one batched statement instead of inferring it
// from timings. It embeds SQLDB so the authorized loader still sees the
// full beginner surface SQLDB carries.
type pairWiringCountingDB struct {
	SQLDB

	mu      sync.Mutex
	queries []pairWiringQuery
}

type pairWiringQuery struct {
	query string
	args  []any
}

func (c *pairWiringCountingDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	c.mu.Lock()
	c.queries = append(c.queries, pairWiringQuery{query: query, args: append([]any(nil), args...)})
	c.mu.Unlock()
	return c.SQLDB.QueryContext(ctx, query, args...)
}

func (c *pairWiringCountingDB) batchedPairQueries() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	count := 0
	for _, q := range c.queries {
		if strings.Contains(q.query, "UNNEST($1::text[], $2::text[]) WITH ORDINALITY AS pair(scope_id, generation_id, ord)") {
			count++
		}
	}
	return count
}

// serialScannerQueries counts per-pair ListFactsByKind first-page reads
// carrying the scanner analysis kind — the pre-#13036 shape the batched
// statement replaces.
func (c *pairWiringCountingDB) serialScannerQueries() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	count := 0
	for _, q := range c.queries {
		if !strings.Contains(q.query, "fact_kind = ANY($3::text[])") {
			continue
		}
		for _, arg := range q.args {
			if kinds, ok := arg.([]string); ok && slices.Contains(kinds, facts.ScannerWorkerAnalysisFactKind) {
				count++
			}
		}
	}
	return count
}

// pairWiringCapturingWriter records the write a pass derived before
// delegating to the real Postgres writer, so the proof can read the
// findings' subject digests.
type pairWiringCapturingWriter struct {
	inner supplychaincore.PostgresSupplyChainImpactWriter
	write supplychaincore.SupplyChainImpactWrite
}

func (c *pairWiringCapturingWriter) WriteSupplyChainImpactFindings(
	ctx context.Context,
	write supplychaincore.SupplyChainImpactWrite,
) (supplychaincore.SupplyChainImpactWriteResult, error) {
	c.write = write
	return c.inner.WriteSupplyChainImpactFindings(ctx, write)
}

func pairWiringScanScope(i int) string      { return fmt.Sprintf("scan-target:13036:%03d", i) }
func pairWiringScanGeneration(i int) string { return fmt.Sprintf("generation:13036:%03d", i) }
func pairWiringDigest(i int) string         { return fmt.Sprintf("sha256:%064d", i+1) }

const (
	pairWiringIntelScope = "vuln-intel:13036"
	pairWiringIntelGen   = "gen:13036:intel"
)

// seedPairWiringScanScope registers one active scan scope holding a debian
// os_package fact for pkg-<i> and its sibling scanner_worker.analysis fact.
func seedPairWiringScanScope(t *testing.T, ctx context.Context, database *sql.DB, i int) {
	t.Helper()
	scopeID := pairWiringScanScope(i)
	generationID := pairWiringScanGeneration(i)
	seedPairScopeGeneration(t, ctx, database, scopeID, generationID)
	seedPairFactPayload(t, ctx, database, fmt.Sprintf("os-package:13036:%03d", i), scopeID, generationID,
		"vulnerability.os_package", false, pairLiveNow,
		fmt.Sprintf(`{"distro":"debian","distro_version":"12","package_manager":"dpkg","name":"pkg-%04d","arch":"amd64","repository_class":"vendor","vendor_advisory_source":"debian","installed_version_raw":"1.0-1","purl":"pkg:deb/debian/pkg-%04d@1.0-1?arch=amd64"}`, i, i))
	digest := pairWiringDigest(i)
	seedPairFactPayload(t, ctx, database, fmt.Sprintf("scanner-analysis:13036:%03d", i), scopeID, generationID,
		facts.ScannerWorkerAnalysisFactKind, false, pairLiveNow,
		fmt.Sprintf(`{"analyzer":"os-package","target_kind":"container_image","target_locator_hash":"hash-%03d","analysis_status":"completed","coverage_status":"scanned","result_count":1,"fact_count":1,"image_reference":"registry.example/pair13036-%03d@%s","image_digest":%q,"evidence_source":"registry","extraction_reason":"scheduled_scan"}`, i, i, digest, digest))
}

// TestScannerAnalysisPairBatchDisengagedWiringLive proves #13036 in
// production wiring: an impact pass over 50 os_package scan scopes, driven
// through the disengaged authorized loader over a query-counting factstore.FactStore
// on the bootstrapped schema, loads every sibling scanner_worker.analysis
// through ONE batched UNNEST/LATERAL statement and zero per-pair kind reads,
// and the derived findings carry the digests those batched rows resolved.
func TestScannerAnalysisPairBatchDisengagedWiringLive(t *testing.T) {
	ctx, database := openPairProofDB(t)
	const scopes = 50

	seedPairScopeGeneration(t, ctx, database, pairWiringIntelScope, pairWiringIntelGen)
	seedPairFactPayload(t, ctx, database, "vuln-cve:13036", pairWiringIntelScope, pairWiringIntelGen,
		"vulnerability.cve", false, pairLiveNow,
		`{"cve_id":"CVE-2026-13036","advisory_id":"DSA-2026-13036","source":"debian","cvss_score":7.5,"cvss_vector":"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:N/A:N","severity_label":"HIGH","modified_at":"2026-06-05T12:00:00Z","aliases":["CVE-2026-13036","DSA-2026-13036"]}`)
	for i := range scopes {
		seedPairWiringScanScope(t, ctx, database, i)
		seedPairFactPayload(t, ctx, database, fmt.Sprintf("vuln-affected:13036:%03d", i), pairWiringIntelScope, pairWiringIntelGen,
			"vulnerability.affected_package", false, pairLiveNow,
			fmt.Sprintf(`{"cve_id":"CVE-2026-13036","advisory_id":"DSA-2026-13036","source":"debian","package_id":"pkg:deb/debian/pkg-%04d","ecosystem":"deb","package_name":"pkg-%04d","affected_versions":["1.0-1"],"fixed_versions":["1.0-2"]}`, i, i))
	}

	counter := &pairWiringCountingDB{SQLDB: SQLDB{DB: database}}
	capture := &pairWiringCapturingWriter{inner: supplychaincore.PostgresSupplyChainImpactWriter{
		DB:  supplywinners.SupplyChainImpactBeginner{Beginner: SQLDB{DB: database}},
		Now: func() time.Time { return pairLiveNow },
	}}
	handler := supplychaincore.SupplyChainImpactHandler{
		FencingTokenIssuer:              supplywinners.PostgresSupplyChainImpactFencingTokenIssuer{DB: SQLDB{DB: database}},
		FactLoader:                      factstore.NewFactStore(counter),
		AuthorizedEvidenceLoader:        supplyimpact.NewAuthorizedSupplyChainImpactEvidenceLoader(counter, factstore.AuthorizedImpactFactStoreSeams()),
		RequireAuthorizedEvidenceLoader: true,
		Writer:                          capture,
	}
	result, err := handler.Handle(ctx, reducercontract.Intent{
		IntentID:     "intent:13036-pair-batch",
		ScopeID:      pairWiringIntelScope,
		GenerationID: pairWiringIntelGen,
		SourceSystem: "vulnerability_intelligence",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "synthetic #13036 batched pair wiring proof",
	})
	if err != nil {
		t.Fatalf("Handle() through disengaged authorized loader: %v", err)
	}
	if got := result.SubSignals["scanner_analysis_scope_facts"]; got != scopes {
		t.Fatalf("scanner_analysis_scope_facts = %v, want %d (one analysis per scan scope)", got, scopes)
	}
	if got := counter.batchedPairQueries(); got != 1 {
		t.Fatalf("batched pair statements = %d, want 1 for %d pairs in one chunk", got, scopes)
	}
	if got := counter.serialScannerQueries(); got != 0 {
		t.Fatalf("per-pair scanner kind reads = %d, want 0 (the stage must not fall back serially)", got)
	}

	digests := make(map[string]struct{}, scopes)
	for i := range scopes {
		digests[pairWiringDigest(i)] = struct{}{}
	}
	matchedDigests := make(map[string]struct{}, scopes)
	withSeededDigest := 0
	for _, finding := range capture.write.Findings {
		if _, ok := digests[finding.SubjectDigest]; ok {
			withSeededDigest++
			matchedDigests[finding.SubjectDigest] = struct{}{}
		}
	}
	t.Logf("findings=%d with seeded scanner digest=%d distinct=%d over %d scan scopes, batched statements=1, serial scanner reads=0",
		len(capture.write.Findings), withSeededDigest, len(matchedDigests), scopes)
	if len(capture.write.Findings) != scopes {
		t.Fatalf("findings = %d, want %d (one finding per scan scope)", len(capture.write.Findings), scopes)
	}
	if withSeededDigest != scopes {
		t.Fatalf("findings with seeded scanner digest = %d, want %d", withSeededDigest, scopes)
	}
	if len(matchedDigests) != scopes {
		t.Fatalf("distinct seeded scanner digests = %d, want %d", len(matchedDigests), scopes)
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
)

type stubOrgImpactReadiness struct {
	state ImpactProducerState
	calls int
}

func (s *stubOrgImpactReadiness) ImpactProducerState(context.Context, string, string) (ImpactProducerState, error) {
	s.calls++
	return s.state, nil
}

type orgScaleAlertLoader struct {
	scopeFacts      []facts.Envelope
	repositoryFacts []facts.Envelope
	activeFacts     []facts.Envelope
	manifestFacts   []facts.Envelope
	activeFilters   []SecurityAlertReconciliationFactFilter
	manifestCalls   int
	repositoryCalls int
}

func (l *orgScaleAlertLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return append([]facts.Envelope(nil), l.scopeFacts...), nil
}

func (l *orgScaleAlertLoader) ListFactsByKind(context.Context, string, string, []string) ([]facts.Envelope, error) {
	return append([]facts.Envelope(nil), l.scopeFacts...), nil
}

func (l *orgScaleAlertLoader) ListActiveRepositoryFacts(context.Context) ([]facts.Envelope, error) {
	l.repositoryCalls++
	return append([]facts.Envelope(nil), l.repositoryFacts...), nil
}

func (l *orgScaleAlertLoader) ListActiveSecurityAlertReconciliationFacts(
	_ context.Context,
	filter SecurityAlertReconciliationFactFilter,
) ([]facts.Envelope, error) {
	l.activeFilters = append(l.activeFilters, filter)
	return append([]facts.Envelope(nil), l.activeFacts...), nil
}

func (l *orgScaleAlertLoader) ListActivePackageManifestDependencyFacts(
	context.Context,
	[]string,
	[]string,
) ([]facts.Envelope, error) {
	l.manifestCalls++
	return append([]facts.Envelope(nil), l.manifestFacts...), nil
}

func makeOrgAlertEnvelope(factID, scopeID, genID, repoID, repoName, pkgID, pkgName, cveID, state string, num int64) facts.Envelope {
	return facts.Envelope{
		FactID:        factID,
		ScopeID:       scopeID,
		GenerationID:  genID,
		FactKind:      facts.SecurityAlertRepositoryAlertFactKind,
		SchemaVersion: facts.SecurityAlertSchemaVersionV1,
		Payload: map[string]any{
			"provider":              "github_dependabot",
			"provider_alert_id":     fmt.Sprintf("github_dependabot:%s:%d", repoID, num),
			"provider_alert_number": num,
			"provider_state":        state,
			"repository_id":         repoID,
			"repository_name":       repoName,
			"package_id":            pkgID,
			"package_name":          pkgName,
			"ecosystem":             "npm",
			"manifest_path":         "package-lock.json",
			"cve_ids":               []string{cveID},
		},
	}
}

func makeOrgConsumptionEnvelope(factID, repoID, repoName, pkgID string) facts.Envelope {
	return facts.Envelope{
		FactID:     factID,
		FactKind:   factschema.FactKindReducerPackageConsumptionCorrelation,
		ObservedAt: time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC),
		Payload: map[string]any{
			"repository_id":    repoID,
			"repository_name":  repoName,
			"package_id":       pkgID,
			"relative_path":    "package-lock.json",
			"observed_version": "1.0.0",
		},
	}
}

func makeOrgImpactEnvelope(factID, repoID, pkgID, cveID string) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: facts.ReducerSupplyChainImpactFindingFactKind,
		Payload: map[string]any{
			"repository_id":    repoID,
			"package_id":       pkgID,
			"cve_id":           cveID,
			"impact_status":    "affected_exact",
			"observed_version": "1.0.0",
		},
	}
}

// TestHandlePublishesReadyDecisionsBeforeDeferringWaitingOrgAlerts reproduces
// the live #12475 starvation mode: an org-wide security_alert generation has
// alerts that are already ready (matched, dismissed, fixed, provider_only)
// alongside alerts waiting on a backlogged supply_chain_impact item. Previously
// Handle deferred the entire pass with zero writes, leaving
// reducer_readback=pending and prior_reducer_fact_count=0 across consecutive
// 30-minute generations.
func TestHandlePublishesReadyDecisionsBeforeDeferringWaitingOrgAlerts(t *testing.T) {
	t.Parallel()

	const (
		scopeID = "security-alert:github-org:example-org"
		genID   = "security_alert:gen-org-starved"
	)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	repoReady := "security-alert:github:example-org/service-ready"
	repoWaiting := "security-alert:github:example-org/service-waiting"
	canonicalReady := "repository:r_ready"
	canonicalWaiting := "repository:r_waiting"
	pkgReady := "npm://registry.npmjs.org/ready-lib"
	pkgWaiting := "npm://registry.npmjs.org/waiting-lib"

	loader := &orgScaleAlertLoader{
		scopeFacts: []facts.Envelope{
			makeOrgAlertEnvelope("alert-matched", scopeID, genID, repoReady, "example-org/service-ready", pkgReady, "ready-lib", "CVE-2026-1001", "open", 1),
			makeOrgAlertEnvelope("alert-fixed", scopeID, genID, repoReady, "example-org/service-ready", pkgReady, "ready-lib", "CVE-2026-1002", "fixed", 2),
			makeOrgAlertEnvelope("alert-waiting", scopeID, genID, repoWaiting, "example-org/service-waiting", pkgWaiting, "waiting-lib", "CVE-2026-1003", "open", 3),
		},
		repositoryFacts: []facts.Envelope{
			{FactID: "repo-1", FactKind: factload.FactKindRepository, Payload: map[string]any{"graph_id": canonicalReady, "repo_slug": "example-org/service-ready"}},
			{FactID: "repo-2", FactKind: factload.FactKindRepository, Payload: map[string]any{"graph_id": canonicalWaiting, "repo_slug": "example-org/service-waiting"}},
		},
		activeFacts: []facts.Envelope{
			makeOrgConsumptionEnvelope("cons-ready", canonicalReady, "example-org/service-ready", pkgReady),
			makeOrgImpactEnvelope("impact-ready", canonicalReady, pkgReady, "CVE-2026-1001"),
			makeOrgConsumptionEnvelope("cons-waiting", canonicalWaiting, "example-org/service-waiting", pkgWaiting),
		},
	}
	writer := &recordingSecurityAlertReconciliationWriter{}
	var logs bytes.Buffer
	handler := SecurityAlertReconciliationHandler{
		FactLoader:                  loader,
		Writer:                      writer,
		ExtractManifestConsumptions: func([]ProviderSecurityAlert, []facts.Envelope) []SecurityAlertConsumption { return nil },
		ImpactProducerReadiness: &stubOrgImpactReadiness{state: ImpactProducerState{
			Pending:                  1,
			Total:                    1,
			NewestInFlightWorkableAt: now.Add(-5 * time.Minute),
		}},
		Now:    func() time.Time { return now },
		Logger: slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo})),
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-org-mixed",
		ScopeID:      scopeID,
		GenerationID: genID,
		SourceSystem: "security_alert",
		Domain:       reducercontract.DomainSecurityAlertReconciliation,
		Cause:        "provider security alert evidence observed",
		AttemptCount: 1,
	})
	if err == nil {
		t.Fatal("Handle() error = nil, want non-counting impact-in-flight deferral for the waiting alert")
	}
	var classified interface{ FailureClass() string }
	if !strings.Contains(err.Error(), "supply chain impact work in flight") {
		t.Fatalf("Handle() error = %v, want impactInFlightError", err)
	}
	_ = classified

	// Ready decisions (matched + fixed) MUST be persisted immediately so
	// reducer_readback flips available instead of staying at 0 writes.
	if writer.calls != 1 {
		t.Fatalf("writer.calls = %d, want 1 incremental write of ready decisions before deferral", writer.calls)
	}
	if len(writer.write.Decisions) != 2 {
		t.Fatalf("written decisions = %d, want 2 ready decisions (matched + fixed), never the waiting alert", len(writer.write.Decisions))
	}
	for _, d := range writer.write.Decisions {
		if decisionWaitsOnImpactEvidence(d) {
			t.Fatalf("waiting decision %q was prematurely written before impact settled", d.ProviderAlertFactID)
		}
	}
	if !strings.Contains(logs.String(), `"decisions_written":2`) {
		t.Fatalf("progress log missing decisions_written=2:\n%s", logs.String())
	}
}

// TestHandleRespectsPartitionScopeAndIgnoresForeignActiveAlerts verifies that a
// partitioned org-wide intent reconciles ONLY its assigned repositories,
// ignores foreign security_alert facts returned by active evidence queries, and
// emits progress logs + sub-durations/sub-signals.
func TestHandleRespectsPartitionScopeAndIgnoresForeignActiveAlerts(t *testing.T) {
	t.Parallel()

	const (
		scopeID = "security-alert:github-org:example-org"
		genID   = "security_alert:gen-org-part"
	)
	repoA := "security-alert:github:example-org/repo-a"
	repoB := "security-alert:github:example-org/repo-b"
	pkgID := "npm://registry.npmjs.org/shared-lib"

	loader := &orgScaleAlertLoader{
		scopeFacts: []facts.Envelope{
			makeOrgAlertEnvelope("alert-a1", scopeID, genID, repoA, "example-org/repo-a", pkgID, "shared-lib", "CVE-2026-2001", "fixed", 1),
			makeOrgAlertEnvelope("alert-b1", scopeID, genID, repoB, "example-org/repo-b", pkgID, "shared-lib", "CVE-2026-2001", "fixed", 2),
		},
		// Simulate Postgres active-evidence query returning repoB's alert via
		// the shared package_id/cve_id OR arm.
		activeFacts: []facts.Envelope{
			makeOrgAlertEnvelope("alert-b1", scopeID, genID, repoB, "example-org/repo-b", pkgID, "shared-lib", "CVE-2026-2001", "fixed", 2),
		},
	}
	writer := &recordingSecurityAlertReconciliationWriter{}
	var logs bytes.Buffer
	handler := SecurityAlertReconciliationHandler{
		FactLoader:                  loader,
		Writer:                      writer,
		ExtractManifestConsumptions: func([]ProviderSecurityAlert, []facts.Envelope) []SecurityAlertConsumption { return nil },
		Logger:                      slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo})),
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-org-part-0",
		ScopeID:      scopeID,
		GenerationID: genID,
		SourceSystem: "security_alert",
		Domain:       reducercontract.DomainSecurityAlertReconciliation,
		Cause:        "provider security alert evidence observed",
		AttemptCount: 1,
		Payload: map[string]any{
			"partition_index":          float64(0), // JSON round-trip shape from Postgres jsonb
			"partition_count":          float64(2),
			"partition_repository_ids": []any{repoA},
			"include_unscoped_alerts":  false,
		},
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if writer.calls != 1 || len(writer.write.Decisions) != 1 {
		t.Fatalf("writer calls=%d decisions=%d, want 1 write of 1 decision (repoA only)", writer.calls, len(writer.write.Decisions))
	}
	if got := writer.write.Decisions[0].ProviderAlertFactID; got != "alert-a1" {
		t.Fatalf("reconciled alert = %q, want %q", got, "alert-a1")
	}
	if len(loader.activeFilters) != 1 || len(loader.activeFilters[0].RepositoryIDs) != 1 || loader.activeFilters[0].RepositoryIDs[0] != repoA {
		t.Fatalf("activeFilters = %#v, want single filter scoped strictly to %q", loader.activeFilters, repoA)
	}
	for _, key := range []string{"load", "match", "write"} {
		if _, ok := result.SubDurations[key]; !ok {
			t.Fatalf("result.SubDurations missing %q: %#v", key, result.SubDurations)
		}
	}
	for _, key := range []string{"alerts_loaded", "alerts_admitted", "decisions_written", "batches"} {
		if _, ok := result.SubSignals[key]; !ok {
			t.Fatalf("result.SubSignals missing %q: %#v", key, result.SubSignals)
		}
	}
	if !strings.Contains(logs.String(), `"partition_count":2`) || !strings.Contains(logs.String(), `"alerts_admitted":1`) {
		t.Fatalf("progress log missing partition/admitted fields:\n%s", logs.String())
	}
}

// TestHandleChunksUnpartitionedOrgWideScopeIntoBoundedBatches proves that even
// when Handle receives an unpartitioned large org-wide intent (e.g., legacy
// queued row during rolling upgrade), active-evidence queries are split into
// bounded batches rather than one unbounded query over all repositories.
func TestHandleChunksUnpartitionedOrgWideScopeIntoBoundedBatches(t *testing.T) {
	t.Parallel()

	const (
		scopeID   = "security-alert:github-org:example-org"
		genID     = "security_alert:gen-org-unpartitioned"
		repoCount = 25
		perRepo   = 15
	)
	scopeFacts := make([]facts.Envelope, 0, repoCount*perRepo)
	for r := 0; r < repoCount; r++ {
		repoID := fmt.Sprintf("security-alert:github:example-org/svc-%02d", r)
		for a := 0; a < perRepo; a++ {
			scopeFacts = append(scopeFacts, makeOrgAlertEnvelope(
				fmt.Sprintf("alert-%02d-%02d", r, a),
				scopeID,
				genID,
				repoID,
				fmt.Sprintf("example-org/svc-%02d", r),
				fmt.Sprintf("npm://registry.npmjs.org/pkg-%02d", a),
				fmt.Sprintf("pkg-%02d", a),
				fmt.Sprintf("CVE-2026-%04d", a),
				"fixed",
				int64(a+1),
			))
		}
	}
	loader := &orgScaleAlertLoader{scopeFacts: scopeFacts}
	writer := &recordingSecurityAlertReconciliationWriter{}
	handler := SecurityAlertReconciliationHandler{
		FactLoader:                  loader,
		Writer:                      writer,
		ExtractManifestConsumptions: func([]ProviderSecurityAlert, []facts.Envelope) []SecurityAlertConsumption { return nil },
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-org-unpartitioned",
		ScopeID:      scopeID,
		GenerationID: genID,
		SourceSystem: "security_alert",
		Domain:       reducercontract.DomainSecurityAlertReconciliation,
		Cause:        "provider security alert evidence observed",
		AttemptCount: 1,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if len(loader.activeFilters) < 2 {
		t.Fatalf("active evidence calls = %d, want >= 2 bounded batches for %d alerts across %d repos", len(loader.activeFilters), len(scopeFacts), repoCount)
	}
	for i, filter := range loader.activeFilters {
		if len(filter.RepositoryIDs) > 10 {
			t.Fatalf("batch %d filter.RepositoryIDs = %d, exceeds bound 10", i, len(filter.RepositoryIDs))
		}
	}
	if loader.repositoryCalls != 1 {
		t.Fatalf("repository catalog loads = %d, want 1 shared load across all batches", loader.repositoryCalls)
	}
	if len(writer.write.Decisions) != len(scopeFacts) {
		t.Fatalf("written decisions = %d, want %d", len(writer.write.Decisions), len(scopeFacts))
	}
	if got := result.SubSignals["batches"]; got < 2 {
		t.Fatalf("result.SubSignals[batches] = %v, want >= 2", got)
	}
}

// TestHandleQuarantinesUnscopedAlertOnlyOnOwningPartition verifies that a
// malformed alert missing repository_id is quarantined once by partition 0
// (include_unscoped_alerts=true) and ignored by sibling partitions
// (include_unscoped_alerts=false).
func TestHandleQuarantinesUnscopedAlertOnlyOnOwningPartition(t *testing.T) {
	t.Parallel()

	const (
		scopeID = "security-alert:github-org:example-org"
		genID   = "security_alert:gen-org-quarantine"
	)
	repoA := "security-alert:github:example-org/repo-a"
	repoB := "security-alert:github:example-org/repo-b"
	pkgID := "npm://registry.npmjs.org/example-lib"

	scopeFacts := []facts.Envelope{
		makeOrgAlertEnvelope("alert-a", scopeID, genID, repoA, "example-org/repo-a", pkgID, "example-lib", "CVE-2026-3001", "fixed", 1),
		makeOrgAlertEnvelope("alert-b", scopeID, genID, repoB, "example-org/repo-b", pkgID, "example-lib", "CVE-2026-3002", "fixed", 2),
		{
			FactID:        "alert-malformed-unscoped",
			ScopeID:       scopeID,
			GenerationID:  genID,
			FactKind:      facts.SecurityAlertRepositoryAlertFactKind,
			SchemaVersion: facts.SecurityAlertSchemaVersionV1,
			Payload: map[string]any{
				"provider": "github_dependabot",
			},
		},
	}

	runPart := func(idx int, repoID string, includeUnscoped bool) (reducercontract.Result, *recordingSecurityAlertReconciliationWriter) {
		t.Helper()
		loader := &orgScaleAlertLoader{scopeFacts: scopeFacts}
		writer := &recordingSecurityAlertReconciliationWriter{}
		handler := SecurityAlertReconciliationHandler{
			FactLoader:                  loader,
			Writer:                      writer,
			ExtractManifestConsumptions: func([]ProviderSecurityAlert, []facts.Envelope) []SecurityAlertConsumption { return nil },
		}
		res, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     fmt.Sprintf("intent-part-%d", idx),
			ScopeID:      scopeID,
			GenerationID: genID,
			SourceSystem: "security_alert",
			Domain:       reducercontract.DomainSecurityAlertReconciliation,
			Cause:        "provider security alert evidence observed",
			AttemptCount: 1,
			Payload: map[string]any{
				"partition_index":          idx,
				"partition_count":          2,
				"partition_repository_ids": []string{repoID},
				"include_unscoped_alerts":  includeUnscoped,
			},
		})
		if err != nil {
			t.Fatalf("partition %d Handle() error = %v", idx, err)
		}
		return res, writer
	}

	res0, writer0 := runPart(0, repoA, true)
	if got := res0.SubSignals["input_invalid_facts"]; got != 1 {
		t.Fatalf("partition 0 input_invalid_facts = %v, want 1", got)
	}
	if len(writer0.write.Decisions) != 1 || writer0.write.Decisions[0].ProviderAlertFactID != "alert-a" {
		t.Fatalf("partition 0 wrote %+v, want alert-a only", writer0.write.Decisions)
	}

	res1, writer1 := runPart(1, repoB, false)
	if got := res1.SubSignals["input_invalid_facts"]; got != 0 {
		t.Fatalf("partition 1 input_invalid_facts = %v, want 0 (already owned by partition 0)", got)
	}
	if len(writer1.write.Decisions) != 1 || writer1.write.Decisions[0].ProviderAlertFactID != "alert-b" {
		t.Fatalf("partition 1 wrote %+v, want alert-b only", writer1.write.Decisions)
	}
}

func BenchmarkBuildSecurityAlertReconciliationsOrgScale(b *testing.B) {
	const (
		repoCount     = 50
		alertsPerRepo = 40 // 2,000 alerts across 50 repos
	)
	envelopes := make([]facts.Envelope, 0, repoCount*alertsPerRepo*3)
	for r := 0; r < repoCount; r++ {
		repoID := fmt.Sprintf("repository:r_bench_%03d", r)
		repoName := fmt.Sprintf("example-org/service-%03d", r)
		for a := 0; a < alertsPerRepo; a++ {
			pkgID := fmt.Sprintf("npm://registry.npmjs.org/pkg-%03d", a)
			cveID := fmt.Sprintf("CVE-2026-%04d", a)
			envelopes = append(envelopes,
				makeOrgAlertEnvelope(fmt.Sprintf("alert-%03d-%03d", r, a), "security-alert:github-org:example-org", "gen-bench", repoID, repoName, pkgID, fmt.Sprintf("pkg-%03d", a), cveID, "open", int64(a+1)),
				makeOrgConsumptionEnvelope(fmt.Sprintf("cons-%03d-%03d", r, a), repoID, repoName, pkgID),
				makeOrgImpactEnvelope(fmt.Sprintf("imp-%03d-%03d", r, a), repoID, pkgID, cveID),
			)
		}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		decisions, quarantined, err := BuildSecurityAlertReconciliationsWithQuarantine(envelopes, nil)
		if err != nil {
			b.Fatalf("build error = %v", err)
		}
		if len(decisions) != repoCount*alertsPerRepo || len(quarantined) != 0 {
			b.Fatalf("decisions=%d quarantined=%d, want %d/0", len(decisions), len(quarantined), repoCount*alertsPerRepo)
		}
	}
}

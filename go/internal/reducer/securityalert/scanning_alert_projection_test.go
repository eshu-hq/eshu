// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/readmodel"
	pgsupply "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
)

// kindFilteringAlertLoader returns only the requested kinds, as the Postgres
// fact store does.
type kindFilteringAlertLoader struct {
	scopeFacts      []facts.Envelope
	scanningLoadErr error
}

func (l *kindFilteringAlertLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return append([]facts.Envelope(nil), l.scopeFacts...), nil
}

func (l *kindFilteringAlertLoader) ListFactsByKind(_ context.Context, _, _ string, kinds []string) ([]facts.Envelope, error) {
	if l.scanningLoadErr != nil && slices.Contains(kinds, facts.SecurityAlertCodeScanningAlertFactKind) {
		return nil, l.scanningLoadErr
	}
	var out []facts.Envelope
	for _, env := range l.scopeFacts {
		if slices.Contains(kinds, env.FactKind) {
			out = append(out, env)
		}
	}
	return out, nil
}

type recordingScanningAlertProjector struct {
	requests []supplyreadmodel.ScanningAlertsRequest
	purges   [][2]string
	result   supplyreadmodel.Result
	err      error
	purgeErr error
}

func (p *recordingScanningAlertProjector) ProjectScanningAlerts(_ context.Context, req supplyreadmodel.ScanningAlertsRequest) (supplyreadmodel.Result, error) {
	p.requests = append(p.requests, req)
	return p.result, p.err
}

func (p *recordingScanningAlertProjector) PurgeRetiredScopeScanningAlerts(_ context.Context, scopeID, generationID string) (supplyreadmodel.Result, error) {
	p.purges = append(p.purges, [2]string{scopeID, generationID})
	return p.result, p.purgeErr
}

// TestSecurityAlertReconciliationProjectsScanningAlerts proves the handler
// loads the scanning alert kinds and projects them once per generation: on
// the unpartitioned intent and on partition 0, never on another partition.
func TestSecurityAlertReconciliationProjectsScanningAlerts(t *testing.T) {
	t.Parallel()

	const scopeID, genID = "security-alert://github/example-org", "gen-1"
	code := facts.Envelope{
		FactID: "code-1", ScopeID: scopeID, GenerationID: genID, FactKind: facts.SecurityAlertCodeScanningAlertFactKind,
		Payload: map[string]any{"repository_id": "repository:r1", "rule_id": "js/xss"},
	}
	secret := facts.Envelope{
		FactID: "secret-1", ScopeID: scopeID, GenerationID: genID, FactKind: facts.SecurityAlertSecretScanningAlertFactKind,
		Payload: map[string]any{"repository_id": "repository:r1", "secret_type": "example_token"},
	}
	noop := func([]ProviderSecurityAlert, []facts.Envelope) []SecurityAlertConsumption { return nil }
	intent := func(payload map[string]any) reducercontract.Intent {
		return reducercontract.Intent{
			IntentID: "intent-scan", ScopeID: scopeID, GenerationID: genID,
			Domain: reducercontract.DomainSecurityAlertReconciliation, AttemptCount: 1, Payload: payload,
		}
	}
	cases := []struct {
		name    string
		payload map[string]any
		want    int
	}{
		{"unpartitioned", nil, 1},
		{"partition zero", map[string]any{"partition_index": 0, "partition_count": 2, "partition_repository_ids": []any{"repository:r1"}, "include_unscoped_alerts": true}, 1},
		{"later partition", map[string]any{"partition_index": 1, "partition_count": 2, "partition_repository_ids": []any{"repository:r2"}, "include_unscoped_alerts": false}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			projector := &recordingScanningAlertProjector{result: supplyreadmodel.Result{Quarantined: []factdecode.QuarantinedFact{
				{FactID: "secret-bad", FactKind: facts.SecurityAlertSecretScanningAlertFactKind, Classification: "input_invalid"},
			}}}
			handler := SecurityAlertReconciliationHandler{
				FactLoader:                  &kindFilteringAlertLoader{scopeFacts: []facts.Envelope{code, secret}},
				Writer:                      &recordingSecurityAlertReconciliationWriter{},
				ExtractManifestConsumptions: noop,
				ScanningAlertProjector:      projector,
			}
			res, err := handler.Handle(context.Background(), intent(tc.payload))
			if err != nil {
				t.Fatalf("Handle: %v", err)
			}
			if len(projector.requests) != tc.want {
				t.Fatalf("projector calls = %d, want %d", len(projector.requests), tc.want)
			}
			if tc.want == 0 {
				return
			}
			if got := len(projector.requests[0].Envelopes); got != 2 {
				t.Fatalf("projected envelopes = %d, want the code and secret alerts", got)
			}
			if !projector.requests[0].WholeGeneration {
				t.Fatal("WholeGeneration = false, want true: the handler loads the whole generation (#12785)")
			}
			if got := res.SubSignals["input_invalid_facts"]; got != 1 {
				t.Fatalf("input_invalid_facts = %v, want the projector's quarantine recorded", got)
			}
		})
	}

	loadSentinel := errors.New("scanning load unavailable")
	failingLoad := SecurityAlertReconciliationHandler{
		FactLoader:                  &kindFilteringAlertLoader{scopeFacts: []facts.Envelope{code}, scanningLoadErr: loadSentinel},
		Writer:                      &recordingSecurityAlertReconciliationWriter{},
		ExtractManifestConsumptions: noop,
		ScanningAlertProjector:      &recordingScanningAlertProjector{},
	}
	if _, err := failingLoad.Handle(context.Background(), intent(nil)); !errors.Is(err, loadSentinel) {
		t.Fatalf("Handle() error = %v, want %v wrapped when loading scanning alerts fails", err, loadSentinel)
	}

	projectSentinel := errors.New("store down")
	failing := SecurityAlertReconciliationHandler{
		FactLoader:                  &kindFilteringAlertLoader{scopeFacts: []facts.Envelope{code}},
		Writer:                      &recordingSecurityAlertReconciliationWriter{},
		ExtractManifestConsumptions: noop,
		ScanningAlertProjector:      &recordingScanningAlertProjector{err: projectSentinel},
	}
	if _, err := failing.Handle(context.Background(), intent(nil)); !errors.Is(err, projectSentinel) {
		t.Fatalf("Handle() error = %v, want %v wrapped when scanning alert projection fails", err, projectSentinel)
	}
}

// capturingScanningAlertWriter records the scanning alert write the real
// supply-chain read model projector hands its store.
type capturingScanningAlertWriter struct {
	writes []pgsupply.ScanningAlertWrite
	purges [][3]string
}

func (w *capturingScanningAlertWriter) ReplaceSBOMComponents(context.Context, pgsupply.SBOMComponentWrite) (pgsupply.WriteResult, error) {
	return pgsupply.WriteResult{}, nil
}

func (w *capturingScanningAlertWriter) UpsertScanningAlerts(_ context.Context, write pgsupply.ScanningAlertWrite) (pgsupply.WriteResult, error) {
	w.writes = append(w.writes, write)
	return pgsupply.WriteResult{}, nil
}

func (w *capturingScanningAlertWriter) PurgeRetiredScopeScanningAlerts(_ context.Context, scopeID, generationID, retirementHint string) (pgsupply.WriteResult, error) {
	w.purges = append(w.purges, [3]string{scopeID, generationID, retirementHint})
	return pgsupply.WriteResult{}, nil
}

func (w *capturingScanningAlertWriter) UpsertCICD(context.Context, pgsupply.CICDWrite) (pgsupply.WriteResult, error) {
	return pgsupply.WriteResult{}, nil
}

// TestSecurityAlertReconciliationScanningAlertsCanonicalRepository proves
// #12784: a Code Scanning and a Secret Scanning alert that carry the
// provider-scoped repository_id security-alert:github:<org>/<repo> project
// into security_scanning_alerts_current under the canonical repository:r_<hex>
// id the active repository catalog names, so the read-model queries and
// scoped repository grants that filter on the canonical id find them. The
// raw provider id is preserved on ProviderRepositoryID (filled from the
// pre-resolution repository_id when the fact carries none) and on
// SupersededRepositoryID, the store's alias-cleanup key. A tombstone
// canonicalizes the same way, and an unresolved or ambiguous repository is
// kept raw, never dropped or quarantined. The read model and the alert graph
// share one active repository catalog read.
func TestSecurityAlertReconciliationScanningAlertsCanonicalRepository(t *testing.T) {
	t.Parallel()

	const scopeID, genID = "security-alert://github/example-org", "gen-1"
	observed := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	alert := func(id, kind, repoID string, extra map[string]any, tombstone bool) facts.Envelope {
		payload := map[string]any{"repository_id": repoID, "provider": "github", "provider_alert_id": id}
		if kind == facts.SecurityAlertCodeScanningAlertFactKind {
			payload["rule_id"] = "js/xss"
		} else {
			payload["secret_type"] = "example_token"
		}
		for k, v := range extra {
			payload[k] = v
		}
		return facts.Envelope{
			FactID: "fact-" + id, ScopeID: scopeID, GenerationID: genID, FactKind: kind,
			FencingToken: 1, ObservedAt: observed, IsTombstone: tombstone, Payload: payload,
		}
	}
	const raw = "security-alert:github:example-org/api"
	loader := &repositoryAlertLoader{
		kindFilteringAlertLoader: kindFilteringAlertLoader{scopeFacts: []facts.Envelope{
			alert("1", facts.SecurityAlertCodeScanningAlertFactKind, raw, nil, false),
			alert("2", facts.SecurityAlertSecretScanningAlertFactKind, raw, map[string]any{"provider_repository_id": "123456"}, false),
			alert("3", facts.SecurityAlertCodeScanningAlertFactKind, raw, nil, true),
			alert("4", facts.SecurityAlertCodeScanningAlertFactKind, "security-alert:github:example-org/missing", nil, false),
			alert("5", facts.SecurityAlertCodeScanningAlertFactKind, "security-alert:github:example-org/lib", nil, false),
			alert("6", facts.SecurityAlertCodeScanningAlertFactKind, "repository:r_web00001", nil, false),
		}},
		repositories: []facts.Envelope{
			activeRepositoryFact("repository:r_api00001", "api", "example-org/api"),
			activeRepositoryFact("repository:r_lib00001", "lib", "example-org/lib"),
			activeRepositoryFact("repository:r_lib00002", "lib", "example-org/lib"),
		},
	}
	writer := &capturingScanningAlertWriter{}
	handler := SecurityAlertReconciliationHandler{
		FactLoader: loader, Writer: &recordingSecurityAlertReconciliationWriter{},
		ExtractManifestConsumptions: func([]ProviderSecurityAlert, []facts.Envelope) []SecurityAlertConsumption { return nil },
		ScanningAlertProjector:      supplyreadmodel.NewProjector(writer, nil),
		GraphProjector:              &recordingAlertGraphProjector{},
	}
	res, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "intent-scan-canonical", ScopeID: scopeID, GenerationID: genID,
		Domain: reducercontract.DomainSecurityAlertReconciliation, AttemptCount: 1,
	})
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if got := res.SubSignals["input_invalid_facts"]; got != 0 {
		t.Fatalf("input_invalid_facts = %v, want no unresolved or ambiguous alert quarantined", got)
	}
	if len(writer.writes) != 1 {
		t.Fatalf("scanning alert writes = %d, want 1", len(writer.writes))
	}
	byKey := map[string]pgsupply.ScanningAlert{}
	for _, a := range writer.writes[0].Alerts {
		byKey[a.AlertKey] = a
	}
	type want struct{ repo, provider, superseded string }
	for key, w := range map[string]want{
		"1": {"repository:r_api00001", raw, raw},
		"2": {"repository:r_api00001", "123456", raw},
		"4": {"security-alert:github:example-org/missing", "security-alert:github:example-org/missing", ""},
		"5": {"security-alert:github:example-org/lib", "security-alert:github:example-org/lib", ""},
		"6": {"repository:r_web00001", "", ""},
	} {
		got, ok := byKey[key]
		if !ok {
			t.Fatalf("alert %s missing from the write: %#v", key, writer.writes[0].Alerts)
		}
		if got.RepositoryID != w.repo || got.ProviderRepositoryID != w.provider || got.SupersededRepositoryID != w.superseded {
			t.Errorf("alert %s: repository_id=%q provider_repository_id=%q superseded=%q, want %q %q %q",
				key, got.RepositoryID, got.ProviderRepositoryID, got.SupersededRepositoryID, w.repo, w.provider, w.superseded)
		}
	}
	if len(writer.writes[0].Deletions) != 1 {
		t.Fatalf("deletions = %#v, want the one tombstone", writer.writes[0].Deletions)
	}
	del := writer.writes[0].Deletions[0]
	if del.RepositoryID != "repository:r_api00001" || del.SupersededRepositoryID != raw {
		t.Fatalf("tombstone = %#v, want the canonical key plus the raw provider alias", del)
	}
	if loader.calls != 1 {
		t.Fatalf("catalog loads = %d, want one load shared by the read model and the graph", loader.calls)
	}
}

// TestHasNonCanonicalScanningRepository proves the scanning read model reads
// the repository catalog only when some alert, a tombstone included, names a
// non-canonical repository_id: the read model keys a tombstone's delete by
// repository_id, unlike the graph.
func TestHasNonCanonicalScanningRepository(t *testing.T) {
	t.Parallel()

	env := func(repo string, tombstone bool) facts.Envelope {
		return facts.Envelope{IsTombstone: tombstone, Payload: map[string]any{"repository_id": repo}}
	}
	for _, tc := range []struct {
		name string
		envs []facts.Envelope
		want bool
	}{
		{"none", nil, false},
		{"all canonical", []facts.Envelope{env("repository:r_1", false), env("repository:r_2", true)}, false},
		{"scanning coverage only without repository_id", []facts.Envelope{{
			FactKind: facts.SecurityAlertScanningCoverageFactKind,
			Payload: map[string]any{
				"alert_kind":                "code_scanning",
				"provider":                  "github_code_scanning",
				"collection_coverage_state": "complete",
				"collection_truncated":      false,
			},
		}}, false},
		{"canonical alert plus scanning coverage", []facts.Envelope{
			env("repository:r_1", false),
			{FactKind: facts.SecurityAlertScanningCoverageFactKind, Payload: map[string]any{"alert_kind": "secret_scanning"}},
		}, false},
		{"provider alert", []facts.Envelope{env("repository:r_1", false), env("security-alert:github:o/api", false)}, true},
		{"provider tombstone only", []facts.Envelope{env("repository:r_1", false), env("security-alert:github:o/api", true)}, true},
	} {
		if got := hasNonCanonicalScanningRepository(tc.envs); got != tc.want {
			t.Errorf("%s: hasNonCanonicalScanningRepository = %v, want %v", tc.name, got, tc.want)
		}
	}
	if hasNonCanonicalAlertRepository([]facts.Envelope{env("security-alert:github:o/api", true)}) {
		t.Error("graph check = true for a tombstone-only provider id, want false: the graph never needs the catalog for it")
	}
}

// TestSecurityAlertReconciliationZeroScanningAlertsFailsClosedWithoutSweep pins
// the fail-closed contract for zero-envelope scanning generations: when a
// generation carries no scanning-alert facts, the handler never synthesizes a
// complete coverage verdict and the real supply-chain read-model projector
// skips UpsertScanningAlerts so stored rows stay untouched until an explicit
// collector coverage-summary fact exists (#12785,
// eshu-collector-security-alerts#38).
func TestSecurityAlertReconciliationZeroScanningAlertsFailsClosedWithoutSweep(t *testing.T) {
	t.Parallel()

	const scopeID, genID = "security-alert://github/example-org", "gen-empty-scan"
	loader := &repositoryAlertLoader{
		kindFilteringAlertLoader: kindFilteringAlertLoader{scopeFacts: nil},
	}
	writer := &capturingScanningAlertWriter{}
	handler := SecurityAlertReconciliationHandler{
		FactLoader:                  loader,
		Writer:                      &recordingSecurityAlertReconciliationWriter{},
		ExtractManifestConsumptions: func([]ProviderSecurityAlert, []facts.Envelope) []SecurityAlertConsumption { return nil },
		ScanningAlertProjector:      supplyreadmodel.NewProjector(writer, nil),
		GraphProjector:              &recordingAlertGraphProjector{},
	}
	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "intent-empty-scan", ScopeID: scopeID, GenerationID: genID,
		Domain: reducercontract.DomainSecurityAlertReconciliation, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(writer.writes) != 0 {
		t.Fatalf("UpsertScanningAlerts writes = %d, want 0 on zero scanning-alert envelopes", len(writer.writes))
	}
}

// TestSecurityAlertReconciliationCoverageOnlyGenerationSkipsCatalogLoad proves
// #13065: a literal zero-alert generation carrying only
// security_alert.scanning_coverage projects its complete verdict into the
// store without loading the active repository catalog (coverage facts carry no
// repository_id).
func TestSecurityAlertReconciliationCoverageOnlyGenerationSkipsCatalogLoad(t *testing.T) {
	t.Parallel()

	const scopeID, genID = "security-alert://github/example-org", "gen-coverage-only"
	observed := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	cov := facts.Envelope{
		FactID: "cov-1", ScopeID: scopeID, GenerationID: genID,
		FactKind: facts.SecurityAlertScanningCoverageFactKind, SchemaVersion: "1.0.0",
		FencingToken: 1, ObservedAt: observed,
		Payload: map[string]any{
			"alert_kind":                "code_scanning",
			"provider":                  "github_code_scanning",
			"collection_coverage_state": "complete",
			"collection_truncated":      false,
			"collection_pages_fetched":  int64(1),
			"collection_state_filter":   "all",
			"source_freshness":          "active",
			"alert_count":               int64(0),
		},
	}
	loader := &repositoryAlertLoader{
		kindFilteringAlertLoader: kindFilteringAlertLoader{scopeFacts: []facts.Envelope{cov}},
	}
	writer := &capturingScanningAlertWriter{}
	handler := SecurityAlertReconciliationHandler{
		FactLoader:                  loader,
		Writer:                      &recordingSecurityAlertReconciliationWriter{},
		ExtractManifestConsumptions: func([]ProviderSecurityAlert, []facts.Envelope) []SecurityAlertConsumption { return nil },
		ScanningAlertProjector:      supplyreadmodel.NewProjector(writer, nil),
		GraphProjector:              &recordingAlertGraphProjector{},
	}
	res, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "intent-coverage-only", ScopeID: scopeID, GenerationID: genID,
		Domain: reducercontract.DomainSecurityAlertReconciliation, AttemptCount: 1,
	})
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if got := res.SubSignals["input_invalid_facts"]; got != 0 {
		t.Fatalf("input_invalid_facts = %v, want 0", got)
	}
	if loader.calls != 0 {
		t.Fatalf("catalog loads = %d, want 0 (scanning_coverage carries no repository_id)", loader.calls)
	}
	if len(writer.writes) != 1 {
		t.Fatalf("UpsertScanningAlerts writes = %d, want 1", len(writer.writes))
	}
	w := writer.writes[0]
	if len(w.Alerts) != 0 || len(w.Deletions) != 0 || len(w.Coverage) != 1 {
		t.Fatalf("write = %+v, want 0 alerts, 0 deletions, 1 coverage verdict", w)
	}
	if c := w.Coverage[0]; c.AlertKind != pgsupply.AlertKindCodeScanning || c.Provider != "github_code_scanning" ||
		c.State != pgsupply.CoverageStateComplete || !c.WholeGeneration || c.QuarantineCount != 0 {
		t.Fatalf("coverage = %+v, want complete whole-generation verdict", c)
	}
}

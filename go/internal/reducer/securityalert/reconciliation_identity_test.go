// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestSecurityAlertReconciliationFactIdentitySurvivesProviderOnlyToMatched(t *testing.T) {
	t.Parallel()

	write := SecurityAlertReconciliationWrite{
		ScopeID:      "package:npm/left-pad",
		GenerationID: "package-generation-1",
		IntentID:     "intent-1",
		SourceSystem: "security_alert",
		Cause:        "provider security alert evidence observed",
	}
	providerOnly := SecurityAlertReconciliationDecision{
		Provider:                  "github_dependabot",
		ProviderAlertID:           "github_dependabot:security-alert:github:acme/api:42",
		ProviderAlertNumber:       42,
		ProviderAlertFactID:       "security-alert-fact-42",
		ProviderAlertScopeID:      "security-alert:github:acme/api",
		ProviderAlertGenerationID: "security-alert-generation-1",
		ProviderState:             "open",
		RepositoryID:              "security-alert:github:acme/api",
		ProviderRepositoryID:      "security-alert:github:acme/api",
		PackageID:                 "npm://registry.npmjs.org/left-pad",
		GHSAIDs:                   []string{"GHSA-abcd-1234"},
		CVEIDs:                    []string{"CVE-2026-0001"},
		Status:                    SecurityAlertReconciliationProviderOnly,
		Reason:                    "provider alert has no matching owned dependency evidence",
		EvidenceFactIDs:           []string{"security-alert-fact-42"},
	}
	matched := providerOnly
	matched.RepositoryID = "repository:r_api"
	matched.Status = SecurityAlertReconciliationMatched
	matched.EshuImpactStatus = "affected_exact"
	matched.EshuImpactFindingID = "impact-1"
	matched.DependencyEvidenceID = "consume-1"
	matched.ImpactEvidenceID = "impact-1"
	matched.Reason = "provider alert matches owned dependency and reducer impact evidence"
	matched.EvidenceFactIDs = []string{"security-alert-fact-42", "consume-1", "impact-1"}

	if got, want := securityAlertReconciliationFactID(write, matched), securityAlertReconciliationFactID(write, providerOnly); got != want {
		t.Fatalf("matched fact id = %q, want provider-only replacement id %q", got, want)
	}
	if got, want := securityAlertReconciliationStableFactKey(write, matched), securityAlertReconciliationStableFactKey(write, providerOnly); got != want {
		t.Fatalf("matched stable_fact_key = %q, want provider-only replacement key %q", got, want)
	}

	payload := securityAlertReconciliationPayload(write, matched)
	if got, want := payload["reconciliation_status"], string(SecurityAlertReconciliationMatched); got != want {
		t.Fatalf("payload reconciliation_status = %q, want %q", got, want)
	}
	if got, want := payload["reason"], "provider alert matches owned dependency and reducer impact evidence"; got != want {
		t.Fatalf("payload reason = %q, want %q", got, want)
	}
	wantEvidence := []string{"consume-1", "impact-1", "security-alert-fact-42"}
	if got := payload["evidence_fact_ids"]; !reflect.DeepEqual(got, wantEvidence) {
		t.Fatalf("payload evidence_fact_ids = %#v, want %#v", got, wantEvidence)
	}
}

func TestSecurityAlertReconciliationFactIdentitySurvivesMatchedToStale(t *testing.T) {
	t.Parallel()

	write := SecurityAlertReconciliationWrite{
		ScopeID:      "security-alert:github:acme/api",
		GenerationID: "security-alert-generation-1",
		IntentID:     "intent-2",
		SourceSystem: "security_alert",
		Cause:        "provider security alert evidence observed",
	}
	matched := SecurityAlertReconciliationDecision{
		Provider:                  "github_dependabot",
		ProviderAlertID:           "github_dependabot:security-alert:github:acme/api:43",
		ProviderAlertNumber:       43,
		ProviderAlertFactID:       "security-alert-fact-43",
		ProviderAlertScopeID:      "security-alert:github:acme/api",
		ProviderAlertGenerationID: "security-alert-generation-1",
		ProviderState:             "open",
		RepositoryID:              "repository:r_api",
		ProviderRepositoryID:      "security-alert:github:acme/api",
		PackageID:                 "npm://registry.npmjs.org/left-pad",
		GHSAIDs:                   []string{"GHSA-abcd-1234"},
		CVEIDs:                    []string{"CVE-2026-0001"},
		Status:                    SecurityAlertReconciliationMatched,
		EshuImpactStatus:          "affected_exact",
		EshuImpactFindingID:       "impact-43",
		DependencyEvidenceID:      "consume-43",
		ImpactEvidenceID:          "impact-43",
		Reason:                    "provider alert matches owned dependency and reducer impact evidence",
		EvidenceFactIDs:           []string{"security-alert-fact-43", "consume-43", "impact-43"},
	}
	stale := matched
	stale.ProviderAlertFactID = "security-alert-fact-43-refresh"
	stale.Status = SecurityAlertReconciliationStale
	stale.EshuImpactStatus = ""
	stale.EshuImpactFindingID = ""
	stale.DependencyEvidenceID = "consume-43-newer"
	stale.ImpactEvidenceID = ""
	stale.Reason = "newer owned dependency evidence no longer matches the provider alert manifest path"
	stale.EvidenceFactIDs = []string{"security-alert-fact-43-refresh", "consume-43-newer"}

	if got, want := securityAlertReconciliationFactID(write, stale), securityAlertReconciliationFactID(write, matched); got != want {
		t.Fatalf("stale fact id = %q, want matched replacement id %q", got, want)
	}

	payload := securityAlertReconciliationPayload(write, stale)
	if got, want := payload["reconciliation_status"], string(SecurityAlertReconciliationStale); got != want {
		t.Fatalf("payload reconciliation_status = %q, want %q", got, want)
	}
	if got, want := payload["reason"], "newer owned dependency evidence no longer matches the provider alert manifest path"; got != want {
		t.Fatalf("payload reason = %q, want %q", got, want)
	}
	wantEvidence := []string{"consume-43-newer", "security-alert-fact-43-refresh"}
	if got := payload["evidence_fact_ids"]; !reflect.DeepEqual(got, wantEvidence) {
		t.Fatalf("payload evidence_fact_ids = %#v, want %#v", got, wantEvidence)
	}
}

type scopedManifestTestLoader struct {
	triggerEnvelopes []facts.Envelope
	repoEnvelopes    []facts.Envelope
	activeEnvelopes  []facts.Envelope
	byScope          map[string][]facts.Envelope
	fleetEnvelopes   []facts.Envelope
	scopedErr        error

	scopedCalls [][]string
	fleetCalls  int
}

func (l *scopedManifestTestLoader) ListFacts(_ context.Context, _, _ string) ([]facts.Envelope, error) {
	return l.triggerEnvelopes, nil
}

func (l *scopedManifestTestLoader) ListActiveRepositoryFacts(_ context.Context) ([]facts.Envelope, error) {
	return l.repoEnvelopes, nil
}

func (l *scopedManifestTestLoader) ListActiveSecurityAlertReconciliationFacts(_ context.Context, _ SecurityAlertReconciliationFactFilter) ([]facts.Envelope, error) {
	return l.activeEnvelopes, nil
}

func (l *scopedManifestTestLoader) ListActivePackageManifestDependencyFacts(_ context.Context, _, _ []string) ([]facts.Envelope, error) {
	l.fleetCalls++
	return l.fleetEnvelopes, nil
}

func (l *scopedManifestTestLoader) ListActivePackageManifestDependencyFactsByScopes(_ context.Context, scopeIDs []string) ([]facts.Envelope, error) {
	l.scopedCalls = append(l.scopedCalls, append([]string(nil), scopeIDs...))
	if l.scopedErr != nil {
		return nil, l.scopedErr
	}
	var out []facts.Envelope
	for _, scopeID := range scopeIDs {
		out = append(out, l.byScope[scopeID]...)
	}
	return out, nil
}

type fleetOnlyManifestTestLoader struct {
	triggerEnvelopes []facts.Envelope
	repoEnvelopes    []facts.Envelope
	fleetCalls       int
}

func (l *fleetOnlyManifestTestLoader) ListFacts(_ context.Context, _, _ string) ([]facts.Envelope, error) {
	return l.triggerEnvelopes, nil
}

func (l *fleetOnlyManifestTestLoader) ListActiveRepositoryFacts(_ context.Context) ([]facts.Envelope, error) {
	return l.repoEnvelopes, nil
}

func (l *fleetOnlyManifestTestLoader) ListActivePackageManifestDependencyFacts(_ context.Context, _, _ []string) ([]facts.Envelope, error) {
	l.fleetCalls++
	return nil, nil
}

func newTestScopedHandler(
	loader interface {
		ListFacts(context.Context, string, string) ([]facts.Envelope, error)
	},
	logs *bytes.Buffer,
	extract ManifestConsumptionExtractor,
) SecurityAlertReconciliationHandler {
	if extract == nil {
		extract = func([]ProviderSecurityAlert, []facts.Envelope) []SecurityAlertConsumption { return nil }
	}
	return SecurityAlertReconciliationHandler{
		FactLoader:                  loader,
		Writer:                      &recordingSecurityAlertReconciliationWriter{},
		Logger:                      slog.New(slog.NewTextHandler(logs, nil)),
		ExtractManifestConsumptions: extract,
	}
}

func testScopedIntent(id, scopeID, sourceSystem string) reducercontract.Intent {
	return reducercontract.Intent{
		IntentID:     id,
		ScopeID:      scopeID,
		GenerationID: "gen-alerts",
		SourceSystem: sourceSystem,
		Domain:       reducercontract.DomainSecurityAlertReconciliation,
	}
}

func testScopedAlertEnvelope(num int, repoID, repoName, pkg string) facts.Envelope {
	return facts.Envelope{
		FactID:       fmt.Sprintf("alert-%04d", num),
		ScopeID:      "security-alert:github:org:acme",
		GenerationID: "gen-alerts",
		FactKind:     facts.SecurityAlertRepositoryAlertFactKind,
		ObservedAt:   time.Date(2026, time.May, 14, 10, 0, num%60, 0, time.UTC),
		Payload: map[string]any{
			"provider":        "github_dependabot",
			"alert_number":    num,
			"state":           "open",
			"repository_id":   repoID,
			"repository_name": repoName,
			"ecosystem":       "npm",
			"package_name":    pkg,
			"package_id":      "npm://registry.npmjs.org/" + pkg,
			"ghsa_id":         "GHSA-1111-2222-3333",
		},
	}
}

func testScopedRepoEnvelope(scopeID, repoID, name, fullName string) facts.Envelope {
	return facts.Envelope{
		FactID:       "repo-fact-" + repoID,
		ScopeID:      scopeID,
		GenerationID: "gen-repo",
		FactKind:     "repository",
		Payload: map[string]any{
			"graph_id":  repoID,
			"name":      name,
			"full_name": fullName,
		},
	}
}

func TestSecurityAlertReconciliationScopedManifestLoadUsesMatchedScopesAndCachesBatches(t *testing.T) {
	t.Parallel()

	alerts := make([]facts.Envelope, 0, reconciliationBatchMaxAlerts+10)
	for i := 1; i <= reconciliationBatchMaxAlerts+10; i++ {
		alerts = append(alerts, testScopedAlertEnvelope(i, "github:acme/api", "acme/api", "left-pad"))
	}
	depEnv := facts.Envelope{
		FactID:   "dep-api-1",
		ScopeID:  "git-repository-scope:repository:r_api",
		FactKind: "content_entity",
	}
	loader := &scopedManifestTestLoader{
		triggerEnvelopes: alerts,
		repoEnvelopes: []facts.Envelope{
			testScopedRepoEnvelope("git-repository-scope:repository:r_api", "repository:r_api", "api", "acme/api"),
			testScopedRepoEnvelope("git-repository-scope:repository:r_other", "repository:r_other", "other", "acme/other"),
		},
		byScope: map[string][]facts.Envelope{
			"git-repository-scope:repository:r_api": {depEnv},
		},
	}
	var sawDepBatches int
	var logs bytes.Buffer
	handler := newTestScopedHandler(loader, &logs, func(_ []ProviderSecurityAlert, envs []facts.Envelope) []SecurityAlertConsumption {
		for _, env := range envs {
			if env.FactID == depEnv.FactID {
				sawDepBatches++
				break
			}
		}
		return nil
	})

	res, err := handler.Handle(context.Background(), testScopedIntent("intent-scoped-cache", "security-alert:github:org:acme", "security_alert"))
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if res.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("status = %q, want succeeded", res.Status)
	}
	if loader.fleetCalls != 0 {
		t.Fatalf("fleet manifest calls = %d, want 0", loader.fleetCalls)
	}
	wantScoped := [][]string{{"git-repository-scope:repository:r_api"}}
	if !reflect.DeepEqual(loader.scopedCalls, wantScoped) {
		t.Fatalf("scoped manifest calls = %#v, want %#v (second batch must hit pass cache)", loader.scopedCalls, wantScoped)
	}
	if sawDepBatches != 2 {
		t.Fatalf("batches seeing scoped dependency fact = %d, want 2", sawDepBatches)
	}
	if !strings.Contains(logs.String(), "manifest_load=repository_scoped") {
		t.Fatalf("log output missing manifest_load=repository_scoped:\n%s", logs.String())
	}
}

func TestSecurityAlertReconciliationScopedManifestLoadFallsBackOnUnmatchedRepo(t *testing.T) {
	t.Parallel()

	loader := &scopedManifestTestLoader{
		triggerEnvelopes: []facts.Envelope{
			testScopedAlertEnvelope(1, "github:acme/uncloned", "acme/uncloned", "left-pad"),
		},
		repoEnvelopes: []facts.Envelope{
			testScopedRepoEnvelope("git-repository-scope:repository:r_other", "repository:r_other", "other", "acme/other"),
		},
	}
	var logs bytes.Buffer
	handler := newTestScopedHandler(loader, &logs, nil)
	if _, err := handler.Handle(context.Background(), testScopedIntent("intent-unmatched-repo", "security-alert:github:org:acme", "security_alert")); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if loader.fleetCalls != 1 || len(loader.scopedCalls) != 0 {
		t.Fatalf("fleet=%d scoped=%#v, want 1/none when repo is absent from active catalog", loader.fleetCalls, loader.scopedCalls)
	}
	if !strings.Contains(logs.String(), "manifest_load=package_fleet") {
		t.Fatalf("log output missing manifest_load=package_fleet:\n%s", logs.String())
	}
}

func TestSecurityAlertReconciliationScopedManifestLoadFallbacksMultiRepoAndError(t *testing.T) {
	t.Parallel()

	t.Run("unscoped alert falls back to fleet read", func(t *testing.T) {
		t.Parallel()
		unscoped := testScopedAlertEnvelope(1, "", "", "left-pad")
		unscoped.Payload["repository_id"] = ""
		unscoped.Payload["repository_name"] = ""
		loader := &scopedManifestTestLoader{
			triggerEnvelopes: []facts.Envelope{unscoped},
			repoEnvelopes:    []facts.Envelope{testScopedRepoEnvelope("git-repository-scope:repository:r_api", "repository:r_api", "api", "acme/api")},
		}
		var logs bytes.Buffer
		if _, err := newTestScopedHandler(loader, &logs, nil).Handle(context.Background(), testScopedIntent("intent-unscoped", "security-alert:github:org:acme", "security_alert")); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(loader.scopedCalls) != 0 || loader.fleetCalls != 1 {
			t.Fatalf("scoped=%#v fleet=%d, want none/1", loader.scopedCalls, loader.fleetCalls)
		}
		if !strings.Contains(logs.String(), "manifest_load=package_fleet") {
			t.Fatalf("log output missing manifest_load=package_fleet:\n%s", logs.String())
		}
	})

	t.Run("empty active repo catalog falls back to fleet read", func(t *testing.T) {
		t.Parallel()
		loader := &scopedManifestTestLoader{
			triggerEnvelopes: []facts.Envelope{testScopedAlertEnvelope(1, "github:acme/api", "acme/api", "left-pad")},
		}
		var logs bytes.Buffer
		if _, err := newTestScopedHandler(loader, &logs, nil).Handle(context.Background(), testScopedIntent("intent-empty-catalog", "security-alert:github:org:acme", "security_alert")); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if loader.fleetCalls != 1 || len(loader.scopedCalls) != 0 {
			t.Fatalf("fleet=%d scoped=%#v, want 1/none", loader.fleetCalls, loader.scopedCalls)
		}
		if !strings.Contains(logs.String(), "manifest_load=package_fleet") {
			t.Fatalf("log output missing manifest_load=package_fleet:\n%s", logs.String())
		}
	})

	t.Run("loader without scoped method falls back to fleet read", func(t *testing.T) {
		t.Parallel()
		loader := &fleetOnlyManifestTestLoader{
			triggerEnvelopes: []facts.Envelope{testScopedAlertEnvelope(1, "github:acme/api", "acme/api", "left-pad")},
			repoEnvelopes:    []facts.Envelope{testScopedRepoEnvelope("git-repository-scope:repository:r_api", "repository:r_api", "api", "acme/api")},
		}
		var logs bytes.Buffer
		if _, err := newTestScopedHandler(loader, &logs, nil).Handle(context.Background(), testScopedIntent("intent-fleet-only", "security-alert:github:org:acme", "security_alert")); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if loader.fleetCalls != 1 || !strings.Contains(logs.String(), "manifest_load=package_fleet") {
			t.Fatalf("fleet=%d logs=%s, want 1 + manifest_load=package_fleet", loader.fleetCalls, logs.String())
		}
	})

	t.Run("multi-repo batch sorts and deduplicates matched scopes and propagates errors", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("scoped read failed")
		loader := &scopedManifestTestLoader{
			triggerEnvelopes: []facts.Envelope{
				testScopedAlertEnvelope(1, "github:acme/zeta", "acme/zeta", "left-pad"),
				testScopedAlertEnvelope(2, "repository:r_alpha", "", "axios"),
			},
			repoEnvelopes: []facts.Envelope{
				testScopedRepoEnvelope("git-repository-scope:repository:r_zeta", "repository:r_zeta", "zeta", "acme/zeta"),
				testScopedRepoEnvelope("git-repository-scope:repository:r_alpha", "repository:r_alpha", "alpha", "acme/alpha"),
			},
			scopedErr: boom,
		}
		var logs bytes.Buffer
		_, err := newTestScopedHandler(loader, &logs, nil).Handle(context.Background(), testScopedIntent("intent-multi-err", "security-alert:github:org:acme", "security_alert"))
		if !errors.Is(err, boom) {
			t.Fatalf("Handle() error = %v, want %v", err, boom)
		}
		wantScopes := [][]string{{"git-repository-scope:repository:r_alpha", "git-repository-scope:repository:r_zeta"}}
		if !reflect.DeepEqual(loader.scopedCalls, wantScopes) {
			t.Fatalf("scoped calls = %#v, want %#v", loader.scopedCalls, wantScopes)
		}
	})

	t.Run("package-registry trigger keeps selective fleet read", func(t *testing.T) {
		t.Parallel()
		loader := &scopedManifestTestLoader{
			triggerEnvelopes: []facts.Envelope{{
				FactID: "pkg-1", ScopeID: "package:npm/left-pad", GenerationID: "gen-pkg",
				FactKind: "package_registry.package", Payload: map[string]any{"package_id": "npm://registry.npmjs.org/left-pad"},
			}},
			activeEnvelopes: []facts.Envelope{testScopedAlertEnvelope(1, "github:acme/api", "acme/api", "left-pad")},
			repoEnvelopes:   []facts.Envelope{testScopedRepoEnvelope("git-repository-scope:repository:r_api", "repository:r_api", "api", "acme/api")},
		}
		var logs bytes.Buffer
		if _, err := newTestScopedHandler(loader, &logs, nil).Handle(context.Background(), testScopedIntent("intent-pkg-trigger", "package:npm/left-pad", "package_registry")); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if loader.fleetCalls != 1 || len(loader.scopedCalls) != 0 || !strings.Contains(logs.String(), "manifest_load=package_fleet") {
			t.Fatalf("fleet=%d scoped=%#v logs=%s, want 1/none/package_fleet", loader.fleetCalls, loader.scopedCalls, logs.String())
		}
	})

	t.Run("mixed multi-batch pass reports package_fleet when any batch falls back", func(t *testing.T) {
		t.Parallel()
		alerts := make([]facts.Envelope, 0, reconciliationBatchMaxAlerts+2)
		for i := 1; i <= reconciliationBatchMaxAlerts+1; i++ {
			alerts = append(alerts, testScopedAlertEnvelope(i, "github:acme/api", "acme/api", "left-pad"))
		}
		unscoped := testScopedAlertEnvelope(reconciliationBatchMaxAlerts+2, "", "", "axios")
		delete(unscoped.Payload, "repository_id")
		delete(unscoped.Payload, "repository_name")
		alerts = append(alerts, unscoped)
		loader := &scopedManifestTestLoader{
			triggerEnvelopes: alerts,
			repoEnvelopes:    []facts.Envelope{testScopedRepoEnvelope("git-repository-scope:repository:r_api", "repository:r_api", "api", "acme/api")},
		}
		var logs bytes.Buffer
		res, err := newTestScopedHandler(loader, &logs, nil).Handle(context.Background(), testScopedIntent("intent-mixed-batch", "security-alert:github:org:acme", "security_alert"))
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if loader.fleetCalls != 1 || len(loader.scopedCalls) != 1 || !strings.Contains(logs.String(), "manifest_load=package_fleet") {
			t.Fatalf("fleet=%d scoped=%#v logs=%s, want 1/1/package_fleet", loader.fleetCalls, loader.scopedCalls, logs.String())
		}
		if got, want := res.SubSignals["alerts_loaded"], float64(reconciliationBatchMaxAlerts+3); got != want {
			t.Fatalf("alerts_loaded = %v, want %v", got, want)
		}
	})

	t.Run("repo index id-only, empty package names, and build error wrap", func(t *testing.T) {
		t.Parallel()
		idx := newSecurityAlertActiveRepoIndex([]facts.Envelope{
			testScopedRepoEnvelope("git-repository-scope:repository:r_idonly", "repository:r_idonly", "", ""),
		})
		if got, want := idx.matchingIDs("repository:r_idonly", ""), []string{"repository:r_idonly"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("matchingIDs = %#v, want %#v", got, want)
		}
		if got, want := idx.matchingScopeIDs("repository:r_idonly", ""), []string{"git-repository-scope:repository:r_idonly"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("matchingScopeIDs = %#v, want %#v", got, want)
		}
		noPkg := testScopedAlertEnvelope(1, "github:acme/api", "acme/api", "")
		noPkg.Payload["package_id"] = ""
		fleet := &fleetOnlyManifestTestLoader{triggerEnvelopes: []facts.Envelope{noPkg}}
		var logs bytes.Buffer
		if _, err := newTestScopedHandler(fleet, &logs, nil).Handle(context.Background(), testScopedIntent("intent-no-pkg", "security-alert:github:org:acme", "security_alert")); err != nil {
			t.Fatalf("Handle(noPkg) error = %v", err)
		}
		if fleet.fleetCalls != 0 {
			t.Fatalf("fleetCalls = %d, want 0 when packageNames is empty", fleet.fleetCalls)
		}
		badSchema := testScopedAlertEnvelope(2, "github:acme/api", "acme/api", "left-pad")
		badSchema.SchemaVersion = "99.0.0"
		wrapLoader := &fleetOnlyManifestTestLoader{triggerEnvelopes: []facts.Envelope{testScopedAlertEnvelope(1, "github:acme/api", "acme/api", "left-pad"), badSchema}}
		_, err := newTestScopedHandler(wrapLoader, &logs, nil).Handle(context.Background(), testScopedIntent("intent-wrap-err", "security-alert:github:org:acme", "security_alert"))
		if err == nil || errors.Unwrap(err) == nil {
			t.Fatalf("Handle(badSchema) error = %v (unwrap=%v), want wrapped error", err, errors.Unwrap(err))
		}
	})
}

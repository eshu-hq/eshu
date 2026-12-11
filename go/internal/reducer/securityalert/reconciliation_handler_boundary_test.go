// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

type boundaryAlertLoader struct {
	scopeFacts    []facts.Envelope
	activeFacts   []facts.Envelope
	manifestFacts []facts.Envelope
	activeErr     error
	manifestErr   error
}

func (l *boundaryAlertLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return append([]facts.Envelope(nil), l.scopeFacts...), nil
}

func (l *boundaryAlertLoader) ListFactsByKind(context.Context, string, string, []string) ([]facts.Envelope, error) {
	return append([]facts.Envelope(nil), l.scopeFacts...), nil
}

func (l *boundaryAlertLoader) ListActiveSecurityAlertReconciliationFacts(
	context.Context,
	SecurityAlertReconciliationFactFilter,
) ([]facts.Envelope, error) {
	if l.activeErr != nil {
		return nil, l.activeErr
	}
	return append([]facts.Envelope(nil), l.activeFacts...), nil
}

func (l *boundaryAlertLoader) ListActivePackageManifestDependencyFacts(
	context.Context,
	[]string,
	[]string,
) ([]facts.Envelope, error) {
	if l.manifestErr != nil {
		return nil, l.manifestErr
	}
	return append([]facts.Envelope(nil), l.manifestFacts...), nil
}

type boundaryAlertWriter struct {
	result SecurityAlertReconciliationWriteResult
	err    error
}

func (w *boundaryAlertWriter) WriteSecurityAlertReconciliations(
	context.Context,
	SecurityAlertReconciliationWrite,
) (SecurityAlertReconciliationWriteResult, error) {
	if w.err != nil {
		return SecurityAlertReconciliationWriteResult{}, w.err
	}
	return w.result, nil
}

func TestSelectSecurityAlertConsumptionForImpactCandidatesBoundaries(t *testing.T) {
	t.Parallel()

	alert := ProviderSecurityAlert{}
	fallback := SecurityAlertConsumption{FactID: "cons-fallback", ObservedVersion: "4.17.20"}
	matching := SecurityAlertConsumption{FactID: "cons-match", ObservedVersion: "4.17.21"}
	candidates := []SecurityAlertConsumption{fallback, matching}

	// Empty FactID with non-empty ObservedVersion must also keep fallback without scanning.
	got := selectSecurityAlertConsumptionForImpactCandidates(
		alert,
		candidates,
		fallback,
		SecurityAlertImpact{FactID: "", ObservedVersion: "4.17.21"},
	)
	if got.FactID != fallback.FactID {
		t.Fatalf("empty impact FactID picked %q, want fallback %q", got.FactID, fallback.FactID)
	}

	// Empty ObservedVersion with non-empty FactID must keep fallback without scanning.
	got = selectSecurityAlertConsumptionForImpactCandidates(
		alert,
		candidates,
		fallback,
		SecurityAlertImpact{FactID: "impact-1", ObservedVersion: ""},
	)
	if got.FactID != fallback.FactID {
		t.Fatalf("empty impact ObservedVersion picked %q, want fallback %q", got.FactID, fallback.FactID)
	}

	// Fallback already matching impact ObservedVersion must return fallback directly
	// even if another candidate shares the same version (would look ambiguous if rescanned).
	got = selectSecurityAlertConsumptionForImpactCandidates(
		alert,
		[]SecurityAlertConsumption{matching, {FactID: "cons-dup", ObservedVersion: "4.17.21"}},
		matching,
		SecurityAlertImpact{FactID: "impact-2", ObservedVersion: "4.17.21"},
	)
	if got.FactID != matching.FactID {
		t.Fatalf("matching fallback picked %q, want %q", got.FactID, matching.FactID)
	}

	// Non-matching fallback with a unique same-version candidate selects that candidate.
	got = selectSecurityAlertConsumptionForImpactCandidates(
		alert,
		candidates,
		fallback,
		SecurityAlertImpact{FactID: "impact-3", ObservedVersion: "4.17.21"},
	)
	if got.FactID != matching.FactID {
		t.Fatalf("unique same-version candidate picked %q, want %q", got.FactID, matching.FactID)
	}
}

func TestSecurityAlertReconciliationHandlerErrorWrappingAndSignals(t *testing.T) {
	t.Parallel()

	const (
		scopeID = "security-alert:github-org:example-org"
		genID   = "gen-boundary"
	)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	noopExtractor := func([]ProviderSecurityAlert, []facts.Envelope) []SecurityAlertConsumption { return nil }

	t.Run("partial write error preserves both write cause and deferral error", func(t *testing.T) {
		t.Parallel()

		writeErr := errors.New("partial writer unavailable")
		loader := &boundaryAlertLoader{
			scopeFacts: []facts.Envelope{
				makeOrgAlertEnvelope("a-ready", scopeID, genID, "repository:r1", "example-org/r1", "pkg:npm/ready", "ready", "CVE-2026-1001", "dismissed", 1),
				makeOrgAlertEnvelope("a-wait", scopeID, genID, "repository:r2", "example-org/r2", "pkg:npm/wait", "wait", "CVE-2026-1002", "open", 2),
			},
			activeFacts: []facts.Envelope{
				makeOrgConsumptionEnvelope("cons-wait", "repository:r2", "example-org/r2", "pkg:npm/wait"),
			},
		}
		handler := SecurityAlertReconciliationHandler{
			FactLoader:                  loader,
			Writer:                      &boundaryAlertWriter{err: writeErr},
			ExtractManifestConsumptions: noopExtractor,
			ImpactProducerReadiness: &stubOrgImpactReadiness{
				state: ImpactProducerState{
					Pending:                  1,
					Total:                    1,
					NewestInFlightWorkableAt: now.Add(-5 * time.Minute),
				},
			},
			Now: func() time.Time { return now },
		}
		_, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-partial-err",
			ScopeID:      scopeID,
			GenerationID: genID,
			SourceSystem: "security_alert",
			Domain:       reducercontract.DomainSecurityAlertReconciliation,
			Cause:        "provider security alert evidence observed",
			AttemptCount: 1,
		})
		if !errors.Is(err, writeErr) {
			t.Fatalf("Handle() error = %v, want wrapped %v", err, writeErr)
		}
		if !strings.Contains(err.Error(), "supply chain impact work in flight") {
			t.Fatalf("Handle() error = %v, want impact-in-flight deferral cause preserved via errors.Join", err)
		}
	})

	t.Run("succeeded pass preserves positive FactsWritten in decisions_written subsignal", func(t *testing.T) {
		t.Parallel()

		loader := &boundaryAlertLoader{
			scopeFacts: []facts.Envelope{
				makeOrgAlertEnvelope("a-1", scopeID, genID, "repository:r1", "example-org/r1", "pkg:npm/ready", "ready", "CVE-2026-1001", "dismissed", 1),
			},
		}
		handler := SecurityAlertReconciliationHandler{
			FactLoader:                  loader,
			Writer:                      &boundaryAlertWriter{result: SecurityAlertReconciliationWriteResult{FactsWritten: 7, CanonicalWrites: 7}},
			ExtractManifestConsumptions: noopExtractor,
		}
		res, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-written-count",
			ScopeID:      scopeID,
			GenerationID: genID,
			Domain:       reducercontract.DomainSecurityAlertReconciliation,
			AttemptCount: 1,
		})
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if got := res.SubSignals["decisions_written"]; got != 7 {
			t.Fatalf("decisions_written = %v, want 7", got)
		}
	})

	t.Run("non-alert trigger path wraps active and manifest errors and sums loaded alerts", func(t *testing.T) {
		t.Parallel()

		pkgTrigger := []facts.Envelope{{
			FactID:       "pkg-1",
			ScopeID:      "npm://registry.npmjs.org/lodash",
			GenerationID: "gen-pkg",
			FactKind:     chain.PackageRegistryPackageFactKind,
			Payload:      map[string]any{"package_id": "npm://registry.npmjs.org/lodash"},
		}}
		intent := reducercontract.Intent{
			IntentID:     "intent-pkg-trigger",
			ScopeID:      "package-registry:npm",
			GenerationID: "gen-pkg",
			Domain:       reducercontract.DomainSecurityAlertReconciliation,
			AttemptCount: 1,
		}

		activeErr := errors.New("active evidence boom")
		h1 := SecurityAlertReconciliationHandler{
			FactLoader:                  &boundaryAlertLoader{scopeFacts: pkgTrigger, activeErr: activeErr},
			Writer:                      &boundaryAlertWriter{},
			ExtractManifestConsumptions: noopExtractor,
		}
		if _, err := h1.Handle(context.Background(), intent); !errors.Is(err, activeErr) {
			t.Fatalf("active load err = %v, want wrapped %v", err, activeErr)
		}

		manifestErr := errors.New("manifest deps boom")
		h2 := SecurityAlertReconciliationHandler{
			FactLoader: &boundaryAlertLoader{
				scopeFacts: pkgTrigger,
				activeFacts: []facts.Envelope{
					makeOrgAlertEnvelope("a-for-manifest", scopeID, genID, "repository:r1", "example-org/r1", "pkg:npm/lodash", "lodash", "CVE-2026-2001", "dismissed", 1),
				},
				manifestErr: manifestErr,
			},
			Writer:                      &boundaryAlertWriter{},
			ExtractManifestConsumptions: noopExtractor,
		}
		if _, err := h2.Handle(context.Background(), intent); !errors.Is(err, manifestErr) {
			t.Fatalf("manifest load err = %v, want wrapped %v", err, manifestErr)
		}

		// 1 valid active alert + 1 malformed (quarantined) active alert => alerts_loaded = 2 (kills + -> -).
		h3 := SecurityAlertReconciliationHandler{
			FactLoader: &boundaryAlertLoader{
				scopeFacts: pkgTrigger,
				activeFacts: []facts.Envelope{
					makeOrgAlertEnvelope("a-valid", scopeID, genID, "repository:r1", "example-org/r1", "pkg:npm/lodash", "lodash", "CVE-2026-2001", "dismissed", 1),
					{
						FactID:        "a-malformed",
						ScopeID:       scopeID,
						GenerationID:  genID,
						FactKind:      facts.SecurityAlertRepositoryAlertFactKind,
						SchemaVersion: facts.SecurityAlertSchemaVersionV1,
						Payload:       map[string]any{"provider": ""},
					},
				},
			},
			Writer:                      &boundaryAlertWriter{},
			ExtractManifestConsumptions: noopExtractor,
		}
		res, err := h3.Handle(context.Background(), intent)
		if err != nil {
			t.Fatalf("Handle(valid+malformed) error = %v", err)
		}
		if got := res.SubSignals["alerts_loaded"]; got != 2 {
			t.Fatalf("alerts_loaded = %v, want 2 (1 admitted + 1 quarantined)", got)
		}
		// Fatal decode error (unsupported schema version) must be wrapped with %w.
		h4 := SecurityAlertReconciliationHandler{
			FactLoader: &boundaryAlertLoader{
				scopeFacts: pkgTrigger,
				activeFacts: []facts.Envelope{{
					FactID:        "a-fatal-schema",
					ScopeID:       scopeID,
					GenerationID:  genID,
					FactKind:      facts.SecurityAlertRepositoryAlertFactKind,
					SchemaVersion: "999",
					Payload:       map[string]any{"provider": "github_dependabot"},
				}},
			},
			Writer:                      &boundaryAlertWriter{},
			ExtractManifestConsumptions: noopExtractor,
		}
		if _, err := h4.Handle(context.Background(), intent); err == nil || errors.Unwrap(err) == nil {
			t.Fatalf("fatal decode err = %v (unwrap=%v), want wrapped fatal schema decode error", err, errors.Unwrap(err))
		}
	})

	t.Run("unpartitioned single-batch alert pass retains sibling active alerts", func(t *testing.T) {
		t.Parallel()

		loader := &boundaryAlertLoader{
			scopeFacts: []facts.Envelope{
				makeOrgAlertEnvelope("a-trigger", scopeID, genID, "repository:r1", "example-org/r1", "pkg:npm/ready", "ready", "CVE-2026-3001", "dismissed", 1),
			},
			activeFacts: []facts.Envelope{
				makeOrgAlertEnvelope("a-sibling", scopeID, genID, "repository:r1", "example-org/r1", "pkg:npm/ready", "ready", "CVE-2026-3002", "dismissed", 2),
			},
		}
		handler := SecurityAlertReconciliationHandler{
			FactLoader:                  loader,
			Writer:                      &boundaryAlertWriter{},
			ExtractManifestConsumptions: noopExtractor,
		}
		res, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-single-batch",
			ScopeID:      scopeID,
			GenerationID: genID,
			Domain:       reducercontract.DomainSecurityAlertReconciliation,
			AttemptCount: 1,
		})
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if got := res.SubSignals["alerts_admitted"]; got != 2 {
			t.Fatalf("alerts_admitted = %v, want 2 (unpartitioned single batch must not strip sibling active alerts)", got)
		}

		// Alert-trigger path also wraps active-evidence and manifest-dependency load errors with %w.
		batchActiveErr := errors.New("batch active load boom")
		hErrA := SecurityAlertReconciliationHandler{
			FactLoader: &boundaryAlertLoader{
				scopeFacts: []facts.Envelope{
					makeOrgAlertEnvelope("a-err-1", scopeID, genID, "repository:r1", "example-org/r1", "pkg:npm/ready", "ready", "CVE-2026-3003", "dismissed", 3),
				},
				activeErr: batchActiveErr,
			},
			Writer:                      &boundaryAlertWriter{},
			ExtractManifestConsumptions: noopExtractor,
		}
		if _, err := hErrA.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-batch-active-err",
			ScopeID:      scopeID,
			GenerationID: genID,
			Domain:       reducercontract.DomainSecurityAlertReconciliation,
			AttemptCount: 1,
		}); !errors.Is(err, batchActiveErr) {
			t.Fatalf("batch active err = %v, want wrapped %v", err, batchActiveErr)
		}
	})

	t.Run("partitioned pass retains same-partition active-only alerts while stripping foreign active alerts", func(t *testing.T) {
		t.Parallel()

		writer := &recordingSecurityAlertReconciliationWriter{}
		loader := &boundaryAlertLoader{
			scopeFacts: []facts.Envelope{
				makeOrgAlertEnvelope("a-part-trigger", scopeID, genID, "repository:r1", "example-org/r1", "pkg:npm/ready", "ready", "CVE-2026-4001", "dismissed", 1),
				makeOrgAlertEnvelope("a-other-part-trigger", scopeID, genID, "repository:r2", "example-org/r2", "pkg:npm/ready", "ready", "CVE-2026-4002", "dismissed", 2),
			},
			activeFacts: []facts.Envelope{
				// Same-partition active-only alert (different alert ID, same repo r1) MUST be retained.
				makeOrgAlertEnvelope("a-part-active-only", "security-alert:github-org:other-scope", "gen-other", "repository:r1", "example-org/r1", "pkg:npm/ready", "ready", "CVE-2026-4003", "dismissed", 3),
				// Foreign-repo active alert (r2) MUST be stripped.
				makeOrgAlertEnvelope("a-foreign-active", "security-alert:github-org:other-scope", "gen-other", "repository:r2", "example-org/r2", "pkg:npm/ready", "ready", "CVE-2026-4004", "dismissed", 4),
				// Unscoped active alert MUST be stripped when batch has no unscoped alert.
				{
					FactID:        "a-unscoped-active",
					ScopeID:       "security-alert:github-org:other-scope",
					GenerationID:  "gen-other",
					FactKind:      facts.SecurityAlertRepositoryAlertFactKind,
					SchemaVersion: facts.SecurityAlertSchemaVersionV1,
					Payload:       map[string]any{"provider": "github_dependabot"},
				},
			},
		}
		handler := SecurityAlertReconciliationHandler{
			FactLoader:                  loader,
			Writer:                      writer,
			ExtractManifestConsumptions: noopExtractor,
		}
		_, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-part-same-repo-active",
			ScopeID:      scopeID,
			GenerationID: genID,
			Domain:       reducercontract.DomainSecurityAlertReconciliation,
			AttemptCount: 1,
			Payload: map[string]any{
				"partition_index":          float64(0),
				"partition_count":          float64(2),
				"partition_repository_ids": []any{"repository:r1"},
				"include_unscoped_alerts":  false,
			},
		})
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(writer.write.Decisions) != 2 {
			t.Fatalf("decisions = %d, want 2 (trigger + same-repo active-only, excluding foreign/unscoped)", len(writer.write.Decisions))
		}
		seen := map[string]bool{}
		for _, d := range writer.write.Decisions {
			seen[d.ProviderAlertFactID] = true
		}
		if !seen["a-part-trigger"] || !seen["a-part-active-only"] || seen["a-foreign-active"] {
			t.Fatalf("reconciled alerts = %v, want a-part-trigger and a-part-active-only only", seen)
		}
	})

	t.Run("stripForeignActiveSecurityAlerts preserves unscoped active alerts when batch includes unscoped alerts", func(t *testing.T) {
		t.Parallel()

		batch := []facts.Envelope{
			{FactID: "non-alert-trigger", FactKind: chain.PackageRegistryPackageFactKind},
			{FactID: "unscoped-trigger", FactKind: facts.SecurityAlertRepositoryAlertFactKind, Payload: map[string]any{}},
		}
		active := []facts.Envelope{
			{FactID: "active-cons", FactKind: facts.ReducerSupplyChainImpactFindingFactKind},
			{FactID: "active-unscoped", FactKind: facts.SecurityAlertRepositoryAlertFactKind, Payload: map[string]any{}},
			{FactID: "active-foreign", FactKind: facts.SecurityAlertRepositoryAlertFactKind, Payload: map[string]any{"repository_id": "repository:foreign"}},
		}
		got := stripForeignActiveSecurityAlerts(active, batch)
		if len(got) != 2 || got[0].FactID != "active-cons" || got[1].FactID != "active-unscoped" {
			t.Fatalf("stripForeignActiveSecurityAlerts() = %#v, want [active-cons, active-unscoped]", got)
		}
	})
}

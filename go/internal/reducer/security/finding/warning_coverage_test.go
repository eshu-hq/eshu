// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

const (
	warningScopeID = "aws:123456789012:us-east-1"
	warningGenID   = "gen-2"
)

// kindFilteringFactLoader serves only the fact kinds the handler asks for, as
// the production FactStore.ListFactsByKind does, so a kind missing from the
// handler's load list cannot reach it.
type kindFilteringFactLoader struct{ stubFactLoader }

func (l kindFilteringFactLoader) ListFactsByKind(
	ctx context.Context,
	scopeID, generationID string,
	factKinds []string,
) ([]facts.Envelope, error) {
	return l.LoadFactsByScopeGeneration(ctx, scopeID, generationID, factKinds)
}

func warningEnvelope(factID, service, warningKind, errorClass string) facts.Envelope {
	return facts.Envelope{
		FactID:        factID,
		FactKind:      cloud.AWSWarningFactKind,
		SchemaVersion: "1.0.0",
		ScopeID:       warningScopeID,
		GenerationID:  warningGenID,
		Payload: map[string]any{
			"account_id":   "123456789012",
			"region":       "us-east-1",
			"service_kind": service,
			"warning_kind": warningKind,
			"error_class":  errorClass,
		},
	}
}

func warningFindingEnvelope(factID, service string) facts.Envelope {
	return facts.Envelope{
		FactID:        factID,
		FactKind:      cloud.SecurityFindingFactKind,
		SchemaVersion: "1.0.0",
		ScopeID:       warningScopeID,
		GenerationID:  warningGenID,
		Payload: baseFindingPayload(
			factID, service+":"+factID, service, "HIGH", "ACTIVE", nil,
		),
	}
}

func warningResourceEnvelope(factID, resourceType string) facts.Envelope {
	return facts.Envelope{
		FactID:        factID,
		FactKind:      cloud.AWSResourceFactKind,
		SchemaVersion: "1.0.0",
		ScopeID:       warningScopeID,
		GenerationID:  warningGenID,
		Payload: map[string]any{
			"account_id":    "123456789012",
			"region":        "us-east-1",
			"resource_type": resourceType,
			"resource_id":   factID,
		},
	}
}

type warningRun struct {
	writer   *extendedRecordingGraphWriter
	findings *stubFindingStore
	postures *stubPostureStore
	result   reducercontract.Result
}

// retractedSources lists the retracted source services in call order and the
// number of active finding UIDs each retract kept.
func (r warningRun) retractedSources() ([]string, map[string]int) {
	var services []string
	active := make(map[string]int)
	for _, call := range r.writer.retracts {
		services = append(services, call.sourceService)
		active[call.sourceService] = len(call.activeUIDs)
	}
	return services, active
}

func newWarningHandler(
	envelopes []facts.Envelope,
	existing []string,
) (Handler, warningRun) {
	run := warningRun{
		writer:   &extendedRecordingGraphWriter{listedScopeSources: existing},
		findings: &stubFindingStore{},
		postures: &stubPostureStore{},
	}
	return Handler{
		FactLoader:   kindFilteringFactLoader{stubFactLoader{envelopes: envelopes}},
		GraphWriter:  run.writer,
		FindingStore: run.findings,
		PostureStore: run.postures,
	}, run
}

func warningIntent(scopeID string) reducercontract.Intent {
	return reducercontract.Intent{
		IntentID:     "intent-warning",
		Domain:       reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID:      scopeID,
		GenerationID: warningGenID,
	}
}

func reduceWarningGeneration(
	t *testing.T,
	envelopes []facts.Envelope,
	existing []string,
) warningRun {
	t.Helper()
	handler, run := newWarningHandler(envelopes, existing)
	result, err := handler.Handle(context.Background(), warningIntent(warningScopeID))
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	run.result = result
	return run
}

// requireNoRetraction fails unless the run retracted no source service and
// wrote nothing to the finding store.
func requireNoRetraction(t *testing.T, run warningRun) {
	t.Helper()
	if got, _ := run.retractedSources(); len(got) != 0 {
		t.Fatalf("retracted sources = %v, want none", got)
	}
	if len(run.findings.writes) != 0 {
		t.Fatalf("finding store writes = %+v, want none", run.findings.writes)
	}
}

// TestWarningNamesFindingServiceCountsAsRetractionCoverage covers the unsliced
// scope: a warning naming a finding service is coverage for it. A pass with
// other finding evidence retracts every listed service anyway, as absent, so
// each warned row checks coverage_reason to prove the warning is what covered
// the service. Carried rows stay in the generation and therefore in the active
// set. It captures the default logger, so it cannot run parallel.
func TestWarningNamesFindingServiceCountsAsRetractionCoverage(t *testing.T) {
	records := captureRetractionRecords(t)

	prior := []string{"guardduty", "securityhub"}
	tests := []struct {
		name       string
		envelopes  []facts.Envelope
		existing   []string
		want       []string
		wantActive map[string]int
		// wantReasons is the coverage_reason each retracted service must log.
		wantReasons map[string]string
		// noRetraction also requires that the finding store is never written.
		noRetraction bool
	}{
		{
			name: "access denied warning retracts the denied service next to a live sibling",
			envelopes: []facts.Envelope{
				warningFindingEnvelope("sh-1", "securityhub"),
				warningEnvelope("w-gd", "guardduty", "loader_failed", "access_denied"),
			},
			existing:    prior,
			want:        []string{"guardduty", "securityhub"},
			wantActive:  map[string]int{"guardduty": 0, "securityhub": 1},
			wantReasons: map[string]string{"guardduty": "warning", "securityhub": "facts"},
		},
		{
			name: "throttled warning with a carried finding keeps it active",
			envelopes: []facts.Envelope{
				warningFindingEnvelope("gd-1", "guardduty"),
				warningEnvelope("w-gd", "guardduty", "loader_failed", "throttled"),
			},
			existing:    []string{"guardduty"},
			want:        []string{"guardduty"},
			wantActive:  map[string]int{"guardduty": 1},
			wantReasons: map[string]string{"guardduty": "facts"},
		},
		{
			name: "throttled warning with no carried rows retracts to an empty set",
			envelopes: []facts.Envelope{
				warningFindingEnvelope("sh-1", "securityhub"),
				warningResourceEnvelope("bucket-1", "aws_s3_bucket"),
				warningEnvelope("w-gd", "guardduty", "loader_failed", "throttled"),
			},
			existing:    prior,
			want:        []string{"guardduty", "securityhub"},
			wantActive:  map[string]int{"guardduty": 0, "securityhub": 1},
			wantReasons: map[string]string{"guardduty": "warning", "securityhub": "facts"},
		},
		{
			name: "not subscribed skip retracts securityhub",
			envelopes: []facts.Envelope{
				warningFindingEnvelope("gd-1", "guardduty"),
				warningEnvelope("w-sh", "securityhub", "service_skipped", "not_found"),
			},
			existing:    prior,
			want:        []string{"guardduty", "securityhub"},
			wantActive:  map[string]int{"guardduty": 1, "securityhub": 0},
			wantReasons: map[string]string{"guardduty": "facts", "securityhub": "warning"},
		},
		{
			name: "legacy inspector service kind counts as inspector2",
			envelopes: []facts.Envelope{
				warningFindingEnvelope("gd-1", "guardduty"),
				warningEnvelope("w-insp", " Inspector ", "loader_failed", "access_denied"),
			},
			existing:    []string{"guardduty", "inspector2"},
			want:        []string{"guardduty", "inspector2"},
			wantActive:  map[string]int{"guardduty": 1, "inspector2": 0},
			wantReasons: map[string]string{"guardduty": "facts", "inspector2": "warning"},
		},
		{
			name: "warning for a non-finding service adds no retraction",
			envelopes: []facts.Envelope{
				warningResourceEnvelope("org-1", "aws_organizations_account"),
				warningEnvelope("w-s3", "s3", "loader_failed", "access_denied"),
			},
			existing:     prior,
			noRetraction: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			run := reduceWarningGeneration(t, tt.envelopes, tt.existing)
			logged := records()
			if tt.noRetraction {
				requireNoRetraction(t, run)
				return
			}
			got, active := run.retractedSources()
			if !slices.Equal(got, tt.want) {
				t.Fatalf("retracted sources = %v, want %v", got, tt.want)
			}
			for service, want := range tt.wantActive {
				if active[service] != want {
					t.Fatalf("%s active UIDs = %d, want %d", service, active[service], want)
				}
			}
			for service, want := range tt.wantReasons {
				if reason := logged[service]["coverage_reason"]; reason != want {
					t.Fatalf("%s coverage_reason = %v, want %q", service, reason, want)
				}
			}
		})
	}
}

// TestInspector2WarningRetractsPostures proves an inspector2 warning also
// covers vulnerability postures, in the graph and in the posture store.
func TestInspector2WarningRetractsPostures(t *testing.T) {
	t.Parallel()

	run := reduceWarningGeneration(t, []facts.Envelope{
		warningFindingEnvelope("gd-1", "guardduty"),
		warningEnvelope("w-insp", "inspector2", "permission_denied", "inspector2-account-status-unavailable"),
	}, []string{"guardduty", "inspector2"})

	if len(run.writer.postureRetracts) != 1 || len(run.writer.postureRetracts[0]) != 0 {
		t.Fatalf("posture retracts = %v, want one retract with no active UIDs", run.writer.postureRetracts)
	}
	if len(run.postures.writes) != 1 {
		t.Fatalf("posture store writes = %d, want 1", len(run.postures.writes))
	}
	if write := run.postures.writes[0]; !write.Complete || len(write.Rows) != 0 {
		t.Fatalf("posture write = %+v, want complete and empty", write)
	}
}

// TestWarningOnlyGenerationRetractsNamedAndAbsentServices proves a
// warning-only generation retracts the warned service and, as absent, every
// other listed service. The finding store write is complete and empty, and the
// absent inspector2 keeps no postures. It captures the default logger, so it
// cannot run parallel.
func TestWarningOnlyGenerationRetractsNamedAndAbsentServices(t *testing.T) {
	records := captureRetractionRecords(t)

	run := reduceWarningGeneration(t, []facts.Envelope{
		warningEnvelope("w-gd", "guardduty", "loader_failed", "access_denied"),
	}, []string{"guardduty", "securityhub"})

	got, active := run.retractedSources()
	if !slices.Equal(got, []string{"guardduty", "securityhub"}) {
		t.Fatalf("retracted sources = %v, want [guardduty securityhub]", got)
	}
	for _, service := range got {
		if active[service] != 0 {
			t.Fatalf("%s active UIDs = %d, want 0", service, active[service])
		}
	}
	logged := records()
	for service, want := range map[string]string{"guardduty": "warning", "securityhub": "absent"} {
		if reason := logged[service]["coverage_reason"]; reason != want {
			t.Fatalf("%s coverage_reason = %v, want %q", service, reason, want)
		}
	}
	if len(run.findings.writes) != 1 {
		t.Fatalf("finding store writes = %d, want 1", len(run.findings.writes))
	}
	if write := run.findings.writes[0]; !write.Complete || len(write.Rows) != 0 {
		t.Fatalf("finding write = %+v, want complete and empty", write)
	}
	if len(run.writer.postureRetracts) != 1 || len(run.writer.postureRetracts[0]) != 0 {
		t.Fatalf("posture retracts = %v, want one retract with no active UIDs", run.writer.postureRetracts)
	}
	if len(run.postures.writes) != 1 || !run.postures.writes[0].Complete || len(run.postures.writes[0].Rows) != 0 {
		t.Fatalf("posture writes = %+v, want one complete, empty replace", run.postures.writes)
	}
}

// TestWarningIsOnlyFindingEvidenceNextToOrganizationsResource proves warning
// coverage is not redundant with the vanished-source rule. An organizations
// account resource makes the generation non-empty but names no finding service,
// so without the warning nothing retracts; with it, the warned service and the
// absent one both do.
func TestWarningIsOnlyFindingEvidenceNextToOrganizationsResource(t *testing.T) {
	t.Parallel()

	prior := []string{"guardduty", "securityhub"}

	t.Run("with a guardduty warning", func(t *testing.T) {
		t.Parallel()
		run := reduceWarningGeneration(t, []facts.Envelope{
			warningResourceEnvelope("org-1", "aws_organizations_account"),
			warningEnvelope("w-gd", "guardduty", "loader_failed", "access_denied"),
		}, prior)

		got, active := run.retractedSources()
		if !slices.Equal(got, prior) {
			t.Fatalf("retracted sources = %v, want %v", got, prior)
		}
		for _, service := range got {
			if active[service] != 0 {
				t.Fatalf("%s active UIDs = %d, want 0", service, active[service])
			}
		}
		if len(run.findings.writes) != 1 || !run.findings.writes[0].Complete || len(run.findings.writes[0].Rows) != 0 {
			t.Fatalf("finding writes = %+v, want one complete and empty write", run.findings.writes)
		}
	})

	t.Run("without the warning", func(t *testing.T) {
		t.Parallel()
		requireNoRetraction(t, reduceWarningGeneration(t, []facts.Envelope{
			warningResourceEnvelope("org-1", "aws_organizations_account"),
		}, prior))
	})
}

// TestTombstonedAndUndecodableWarningsDoNotCover proves neither a tombstoned
// warning nor one the contract cannot decode marks a service observed, and the
// undecodable one is quarantined as input_invalid.
func TestTombstonedAndUndecodableWarningsDoNotCover(t *testing.T) {
	t.Parallel()

	tombstoned := warningEnvelope("w-tomb", "guardduty", "loader_failed", "access_denied")
	tombstoned.IsTombstone = true
	undecodable := warningEnvelope("w-bad", "guardduty", "loader_failed", "access_denied")
	delete(undecodable.Payload, "region")

	run := reduceWarningGeneration(t, []facts.Envelope{
		warningResourceEnvelope("org-1", "aws_organizations_account"), tombstoned, undecodable,
	}, []string{"guardduty", "securityhub"})

	requireNoRetraction(t, run)
	if count := run.result.SubSignals["input_invalid_facts"]; count != 1 {
		t.Fatalf("input_invalid_facts = %v, want 1", count)
	}
}

// TestUnsupportedWarningSchemaMajorFailsTheWorkItem proves version skew is not
// quarantined per fact: the pass fails and retracts nothing.
func TestUnsupportedWarningSchemaMajorFailsTheWorkItem(t *testing.T) {
	t.Parallel()

	future := warningEnvelope("w-future", "guardduty", "loader_failed", "access_denied")
	future.SchemaVersion = "2.0.0"
	handler, run := newWarningHandler(
		[]facts.Envelope{warningFindingEnvelope("sh-1", "securityhub"), future},
		[]string{"guardduty", "securityhub"},
	)
	if _, err := handler.Handle(context.Background(), warningIntent(warningScopeID)); err == nil {
		t.Fatal("Handle() error = nil, want an unsupported schema major failure")
	}
	if len(run.writer.retracts) != 0 {
		t.Fatalf("retracts = %v, want none", run.writer.retracts)
	}
}

// TestWarningOnSlicedScopeCountsOnlyForItsSlice keeps the 4-part scope
// behavior: only the slice's own service retracts, whatever a warning names.
func TestWarningOnSlicedScopeCountsOnlyForItsSlice(t *testing.T) {
	t.Parallel()

	const slicedScope = warningScopeID + ":guardduty"
	for _, tt := range []struct {
		name    string
		service string
	}{
		{name: "warning for another service", service: "securityhub"},
		{name: "warning for the slice service", service: "guardduty"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			warning := warningEnvelope("w-1", tt.service, "loader_failed", "access_denied")
			warning.ScopeID = slicedScope
			handler, run := newWarningHandler([]facts.Envelope{warning}, []string{"guardduty", "securityhub"})
			if _, err := handler.Handle(context.Background(), warningIntent(slicedScope)); err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			got, _ := run.retractedSources()
			if !slices.Equal(got, []string{"guardduty"}) {
				t.Fatalf("retracted sources = %v, want [guardduty]", got)
			}
			if len(run.findings.writes) != 1 || !run.findings.writes[0].Complete {
				t.Fatalf("finding writes = %+v, want one complete slice write", run.findings.writes)
			}
		})
	}
}

// TestWarningRetractionReplayAndFirstGeneration pins replay: the same intent
// retracts the same set twice, a retry attempt still retracts, and a first
// generation still skips retraction. The organizations account names no finding
// service, so the warning is the only finding evidence and every retraction
// here depends on it.
func TestWarningRetractionReplayAndFirstGeneration(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		warningResourceEnvelope("org-1", "aws_organizations_account"),
		warningEnvelope("w-gd", "guardduty", "loader_failed", "access_denied"),
	}
	existing := []string{"guardduty", "securityhub"}

	t.Run("same intent twice retracts the same set", func(t *testing.T) {
		t.Parallel()
		handler, run := newWarningHandler(envelopes, existing)
		var passes [2][]string
		for i := range passes {
			run.writer.retracts = nil
			if _, err := handler.Handle(context.Background(), warningIntent(warningScopeID)); err != nil {
				t.Fatalf("Handle() pass %d error = %v", i+1, err)
			}
			passes[i], _ = run.retractedSources()
		}
		if !slices.Equal(passes[0], []string{"guardduty", "securityhub"}) || !slices.Equal(passes[0], passes[1]) {
			t.Fatalf("retract sets = %v, want [guardduty securityhub] twice", passes)
		}
	})

	for _, tt := range []struct {
		name    string
		attempt int
		want    []string
	}{
		{name: "first generation skips retraction", attempt: 1},
		{name: "retry attempt retracts the warned and absent services", attempt: 2, want: []string{"guardduty", "securityhub"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			handler, run := newWarningHandler(envelopes, existing)
			handler.PriorGenerationCheck = func(context.Context, string, string) (bool, error) { return false, nil }
			intent := warningIntent(warningScopeID)
			intent.AttemptCount = tt.attempt
			if _, err := handler.Handle(context.Background(), intent); err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			if got, _ := run.retractedSources(); !slices.Equal(got, tt.want) {
				t.Fatalf("retracted sources = %v, want %v", got, tt.want)
			}
		})
	}
}

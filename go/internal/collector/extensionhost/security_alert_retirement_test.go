// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/scope/org/shard"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
)

type spyTokenProvider struct {
	calls int
}

func (p *spyTokenProvider) provider() TokenProvider {
	return func(context.Context, workflow.WorkItem) (string, error) {
		p.calls++
		return "ghs_minted", nil
	}
}

type spyResultRecorder struct {
	recordingStatusRecorder
	results []ResultRecord
}

func (r *spyResultRecorder) RecordExtensionResult(_ context.Context, record ResultRecord) {
	r.results = append(r.results, record)
}

type spyOutcomeRecorder struct {
	outcomes []ClaimOutcome
}

func (r *spyOutcomeRecorder) RecordClaimOutcome(_ context.Context, outcome ClaimOutcome) error {
	r.outcomes = append(r.outcomes, outcome)
	return nil
}

func (r *spyOutcomeRecorder) RecordClaimCommitted(context.Context, ClaimOutcome) error { return nil }

func (r *spyOutcomeRecorder) RecordClaimRefused(context.Context, ClaimOutcome, collector.CommitRefusal) error {
	return nil
}

type spyCommitExec struct {
	queries []string
	args    [][]any
}

func (e *spyCommitExec) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	e.queries = append(e.queries, query)
	e.args = append(e.args, slices.Clone(args))
	return nil, nil
}

func securityAlertManifest() component.Manifest {
	m := testManifest()
	m.Metadata.ID = "dev.eshu.collectors.security-alerts"
	m.Spec.CollectorKinds = []string{string(scope.CollectorSecurityAlert)}
	return m
}

func securityAlertWorkItem(scopeID, acceptanceUnitID string) workflow.WorkItem {
	item := testWorkItem()
	item.CollectorKind = scope.CollectorSecurityAlert
	item.CollectorInstanceID = "security-alert-primary"
	item.SourceSystem = string(scope.CollectorSecurityAlert)
	item.ScopeID = scopeID
	item.AcceptanceUnitID = acceptanceUnitID
	item.GenerationID = "security_alert:gen-retire-1"
	item.SourceRunID = item.GenerationID
	item.FairnessKey = "security_alert:security-alert-primary:retired"
	return item
}

func newSecurityAlertSource(
	t *testing.T,
	runner Runner,
	tokens TokenProvider,
	recorder StatusRecorder,
	outcomes ClaimOutcomeRecorder,
	cfg map[string]any,
) *Source {
	t.Helper()
	src, err := NewSource(Config{
		Manifest:             securityAlertManifest(),
		CollectorInstanceID:  "security-alert-primary",
		ScopeKind:            scope.KindSecurityAlert,
		ConfigHandle:         "cfg-security-alerts",
		Config:               cfg,
		Runner:               runner,
		TokenProvider:        tokens,
		StatusRecorder:       recorder,
		ClaimOutcomeRecorder: outcomes,
		Clock:                testObservedAt,
	})
	if err != nil {
		t.Fatalf("NewSource() error = %v", err)
	}
	return src
}

// TestSecurityAlertRetirementFulfilledOnHostWithoutSatelliteOrToken proves #9071
// Part 1: #retire work items for both standalone targets and org shards are
// fulfilled directly on the host with zero satellite launches and zero token
// mints, stamping TrustedDeletion=true, shard.RetirementFreshnessHint, an empty
// target set, a zero-repository unread StateWriter, and a structured operator log.
func TestSecurityAlertRetirementFulfilledOnHostWithoutSatelliteOrToken(t *testing.T) {
	logs := testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewJSONHandler(w, nil)
	})

	for _, tc := range []struct {
		name       string
		scopeID    string
		wantParent string
	}{
		{
			name:       "removed repository target",
			scopeID:    "security-alert:github:acme/removed",
			wantParent: "",
		},
		{
			name:       "orphaned org shard",
			scopeID:    "security-alert:github-org:acme#shard-0",
			wantParent: "security-alert:github-org:acme",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &recordingRunner{err: errors.New("satellite must not launch")}
			tokens := &spyTokenProvider{}
			recorder := &spyResultRecorder{}
			outcomes := &spyOutcomeRecorder{}
			cfg := map[string]any{
				"targets": []any{
					map[string]any{"scope_id": tc.scopeID, "auth_mode": "host_minted"},
				},
			}
			src := newSecurityAlertSource(t, runner, tokens.provider(), recorder, outcomes, cfg)
			item := securityAlertWorkItem(tc.scopeID, shard.RetirementAcceptanceUnitID(tc.scopeID))

			collected, ok, err := src.NextClaimed(context.Background(), item)
			if err != nil || !ok {
				t.Fatalf("NextClaimed() = (ok=%t, err=%v), want (true, nil)", ok, err)
			}
			if len(runner.requests) != 0 {
				t.Fatalf("runner invoked %d times, want 0", len(runner.requests))
			}
			if tokens.calls != 0 {
				t.Fatalf("tokenProvider invoked %d times, want 0", tokens.calls)
			}
			if collected.Unchanged {
				t.Fatal("collected.Unchanged = true, want false so IngestionStore commits or skips by freshness_hint")
			}
			if collected.Scope.ScopeID != tc.scopeID || collected.Scope.ParentScopeID != tc.wantParent {
				t.Fatalf("scope = (%q, parent=%q), want (%q, parent=%q)",
					collected.Scope.ScopeID, collected.Scope.ParentScopeID, tc.scopeID, tc.wantParent)
			}
			if got := collected.Scope.Metadata["instance_id"]; got != "security-alert-primary" {
				t.Fatalf("scope metadata instance_id = %q, want security-alert-primary", got)
			}
			if !collected.Generation.TrustedDeletion {
				t.Fatal("TrustedDeletion = false, want true on retirement generation")
			}
			if got := collected.Generation.FreshnessHint; got != shard.RetirementFreshnessHint {
				t.Fatalf("FreshnessHint = %q, want %q", got, shard.RetirementFreshnessHint)
			}
			if collected.Generation.SecurityAlertTargetSet.IsZero() || len(collected.Generation.SecurityAlertTargetSet.Slugs()) != 0 {
				t.Fatalf("SecurityAlertTargetSet = %+v, want recorded empty set", collected.Generation.SecurityAlertTargetSet)
			}
			if envs := collectFacts(t, collected); len(envs) != 0 {
				t.Fatalf("emitted %d facts, want 0", len(envs))
			}
			if collected.StateWriter == nil {
				t.Fatal("StateWriter = nil, want unread.Writer with RepositoriesTotal=0")
			}
			exec := &spyCommitExec{}
			if err := collected.StateWriter(context.Background(), exec); err != nil {
				t.Fatalf("StateWriter() error = %v", err)
			}
			if len(exec.queries) < 1 || !strings.Contains(exec.queries[0], "security_alert_target_read_states") {
				t.Fatalf("StateWriter queries = %v, want insert into security_alert_target_read_states", exec.queries)
			}
			if got := exec.args[0][3]; got != 0 {
				t.Fatalf("StateWriter repositories_total arg = %v, want 0", got)
			}
			if len(recorder.results) != 1 {
				t.Fatalf("recorded results = %d, want 1", len(recorder.results))
			}
			if r := recorder.results[0]; r.Origin != ResultOriginHost || r.State != sdkcollector.ResultComplete || r.FailureClass != "" {
				t.Fatalf("result record = %+v, want host/complete/empty failure", r)
			}
			if len(outcomes.outcomes) != 1 {
				t.Fatalf("recorded outcomes = %d, want 1", len(outcomes.outcomes))
			}
			if o := outcomes.outcomes[0]; o.Origin != ResultOriginHost || o.State != sdkcollector.ResultComplete || !o.Completed() || !o.ObservedAt.Equal(testObservedAt()) {
				t.Fatalf("claim outcome = %+v, want host/complete/observedAt", o)
			}
		})
	}
	if !strings.Contains(logs.String(), "security_alert.scope_retired") {
		t.Fatalf("logs missing security_alert.scope_retired: %s", logs.String())
	}
}

// TestSecurityAlertRetirementNegativeControls proves non-retirement claims,
// non-security-alert kinds carrying #retire, and expired leases preserve their
// existing execution and refusal semantics.
func TestSecurityAlertRetirementNegativeControls(t *testing.T) {
	t.Parallel()

	t.Run("normal security_alert collection still mints token and invokes satellite", func(t *testing.T) {
		t.Parallel()
		const scopeID = "security-alert:github:acme/active"
		item := securityAlertWorkItem(scopeID, scopeID)
		res := completeResult(item)
		res.Claim.ComponentID = "dev.eshu.collectors.security-alerts"
		res.Claim.Scope.Kind = string(scope.KindSecurityAlert)
		res.Claim.ConfigHandle = "cfg-security-alerts"
		runner := &recordingRunner{result: res}
		tokens := &spyTokenProvider{}
		cfg := map[string]any{
			"targets": []any{
				map[string]any{"scope_id": scopeID, "auth_mode": "host_minted"},
			},
		}
		src := newSecurityAlertSource(t, runner, tokens.provider(), nil, nil, cfg)

		collected, ok, err := src.NextClaimed(context.Background(), item)
		if err != nil || !ok {
			t.Fatalf("NextClaimed() = (ok=%t, err=%v), want (true, nil)", ok, err)
		}
		if len(runner.requests) != 1 || tokens.calls != 1 {
			t.Fatalf("runner=%d tokens=%d, want 1 each", len(runner.requests), tokens.calls)
		}
		if collected.Generation.TrustedDeletion {
			t.Fatal("TrustedDeletion = true on unattested normal collection, want false")
		}
	})

	t.Run("non-security-alert kind with #retire suffix still invokes satellite", func(t *testing.T) {
		t.Parallel()
		item := testWorkItem()
		item.AcceptanceUnitID = shard.RetirementAcceptanceUnitID(item.ScopeID)
		runner := &recordingRunner{result: completeResult(item)}
		src := mustNewSource(t, runner, nil)

		if _, ok, err := src.NextClaimed(context.Background(), item); err != nil || !ok {
			t.Fatalf("NextClaimed() = (ok=%t, err=%v), want (true, nil)", ok, err)
		}
		if len(runner.requests) != 1 {
			t.Fatalf("runner calls = %d, want 1 for non-security_alert kind", len(runner.requests))
		}
	})

	t.Run("expired dispatch lease on retirement still refuses before fulfillment", func(t *testing.T) {
		t.Parallel()
		const scopeID = "security-alert:github:acme/removed"
		item := securityAlertWorkItem(scopeID, shard.RetirementAcceptanceUnitID(scopeID))
		item.LeaseExpiresAt = testObservedAt().Add(-time.Second)
		runner := &recordingRunner{}
		tokens := &spyTokenProvider{}
		src := newSecurityAlertSource(t, runner, tokens.provider(), nil, nil, nil)

		_, ok, err := src.NextClaimed(context.Background(), item)
		if ok || !errors.Is(err, ErrDispatchLeaseExpired) {
			t.Fatalf("NextClaimed() = (ok=%t, err=%v), want ErrDispatchLeaseExpired", ok, err)
		}
		if len(runner.requests) != 0 {
			t.Fatalf("runner calls = %d, want 0", len(runner.requests))
		}
	})
}

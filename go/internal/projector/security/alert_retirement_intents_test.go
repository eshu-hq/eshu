// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/scope/org/shard"
)

func TestBuildSecurityAlertReconciliationReducerIntentsEmitsRetirementIntentOnEmptyRetiredGeneration(t *testing.T) {
	t.Parallel()

	const (
		scopeID = "security-alert:github:acme/deleted"
		genID   = "security_alert:gen-retire-1"
	)
	intents := BuildSecurityAlertReconciliationReducerIntents(
		scope.IngestionScope{
			ScopeID:       scopeID,
			SourceSystem:  "security_alert",
			CollectorKind: scope.CollectorSecurityAlert,
		},
		scope.ScopeGeneration{
			ScopeID:       scopeID,
			GenerationID:  genID,
			FreshnessHint: shard.RetirementFreshnessHint,
		},
		projectorintent.NewFactLookup(nil),
	)
	if len(intents) != 1 {
		t.Fatalf("len(intents) = %d, want 1", len(intents))
	}
	got := intents[0]
	if got.ScopeID != scopeID || got.GenerationID != genID {
		t.Fatalf("scope/gen = %q/%q, want %q/%q", got.ScopeID, got.GenerationID, scopeID, genID)
	}
	if got.Domain != reducer.DomainSecurityAlertReconciliation {
		t.Fatalf("Domain = %q, want %q", got.Domain, reducer.DomainSecurityAlertReconciliation)
	}
	if got.EntityKey != "security_alert_reconciliation:"+scopeID {
		t.Fatalf("EntityKey = %q, want security_alert_reconciliation:%s", got.EntityKey, scopeID)
	}
	if got.FactID != "" || got.SourceSystem != "security_alert" {
		t.Fatalf("FactID=%q SourceSystem=%q, want empty/security_alert", got.FactID, got.SourceSystem)
	}
	if !reducercontract.IsScopeRetirement(got.Payload) {
		t.Fatalf("Payload = %#v, want scope_retirement=true", got.Payload)
	}
	if reducercontract.IsZeroRefresh(got.Payload) {
		t.Fatalf("Payload = %#v, must not set zero_refresh", got.Payload)
	}

	// Default SourceSystem falls back to collector kind when blank.
	fallback := BuildSecurityAlertReconciliationReducerIntents(
		scope.IngestionScope{ScopeID: scopeID, CollectorKind: scope.CollectorSecurityAlert},
		scope.ScopeGeneration{ScopeID: scopeID, GenerationID: genID, FreshnessHint: shard.RetirementFreshnessHint},
		projectorintent.NewFactLookup(nil),
	)
	if len(fallback) != 1 || fallback[0].SourceSystem != string(scope.CollectorSecurityAlert) {
		t.Fatalf("fallback SourceSystem = %#v, want %q", fallback, scope.CollectorSecurityAlert)
	}
}

func TestBuildSecurityAlertReconciliationReducerIntentsRetirementNegativeControls(t *testing.T) {
	t.Parallel()

	const (
		scopeID = "security-alert:github:acme/active"
		genID   = "gen-1"
	)

	for _, tc := range []struct {
		name  string
		scope scope.IngestionScope
		gen   scope.ScopeGeneration
	}{
		{
			name:  "non-retirement freshness hint",
			scope: scope.IngestionScope{ScopeID: scopeID, CollectorKind: scope.CollectorSecurityAlert},
			gen:   scope.ScopeGeneration{ScopeID: scopeID, GenerationID: genID, FreshnessHint: "sha256:abc"},
		},
		{
			name:  "empty freshness hint",
			scope: scope.IngestionScope{ScopeID: scopeID, CollectorKind: scope.CollectorSecurityAlert},
			gen:   scope.ScopeGeneration{ScopeID: scopeID, GenerationID: genID},
		},
		{
			name:  "non-security-alert collector kind",
			scope: scope.IngestionScope{ScopeID: scopeID, CollectorKind: scope.CollectorGit},
			gen:   scope.ScopeGeneration{ScopeID: scopeID, GenerationID: genID, FreshnessHint: shard.RetirementFreshnessHint},
		},
		{
			name:  "blank scope_id",
			scope: scope.IngestionScope{ScopeID: "  ", CollectorKind: scope.CollectorSecurityAlert},
			gen:   scope.ScopeGeneration{GenerationID: genID, FreshnessHint: shard.RetirementFreshnessHint},
		},
		{
			name:  "blank generation_id",
			scope: scope.IngestionScope{ScopeID: scopeID, CollectorKind: scope.CollectorSecurityAlert},
			gen:   scope.ScopeGeneration{ScopeID: scopeID, GenerationID: "  ", FreshnessHint: shard.RetirementFreshnessHint},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := BuildSecurityAlertReconciliationReducerIntents(tc.scope, tc.gen, projectorintent.NewFactLookup(nil)); len(got) != 0 {
				t.Fatalf("intents = %#v, want none", got)
			}
		})
	}

	// Mutual exclusion: if a fact triggers, the fact-triggered intent wins and
	// never carries scope_retirement=true.
	withFact := BuildSecurityAlertReconciliationReducerIntents(
		scope.IngestionScope{ScopeID: scopeID, CollectorKind: scope.CollectorSecurityAlert},
		scope.ScopeGeneration{ScopeID: scopeID, GenerationID: genID, FreshnessHint: shard.RetirementFreshnessHint},
		projectorintent.NewFactLookup([]facts.Envelope{{
			FactID:   "alert-1",
			FactKind: facts.SecurityAlertRepositoryAlertFactKind,
		}}),
	)
	if len(withFact) != 1 || withFact[0].FactID != "alert-1" || reducercontract.IsScopeRetirement(withFact[0].Payload) {
		t.Fatalf("withFact = %#v, want fact-triggered intent without scope_retirement", withFact)
	}
}

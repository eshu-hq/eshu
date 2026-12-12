// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

func findingWarning(factID, service string) facts.Envelope {
	return facts.Envelope{
		FactID:        factID,
		FactKind:      cloud.AWSWarningFactKind,
		SchemaVersion: cloud.AWSWarningSchemaVersion,
		SourceRef:     facts.Ref{SourceSystem: "aws"},
		Payload: map[string]any{
			"account_id":   "123456789012",
			"region":       "us-east-1",
			"service_kind": service,
			"warning_kind": "loader_failed",
			"error_class":  "access_denied",
		},
	}
}

func TestBuildCloudSecurityFindingMaterializationReducerIntent(t *testing.T) {
	t.Parallel()

	const (
		scopeID         = "aws:123456789012:us-east-1:guardduty"
		unslicedScopeID = "aws:123456789012:us-east-1"
		generationID    = "gen-findings-1"
	)

	t.Run("fires anchored to earliest cloud_security_finding fact", func(t *testing.T) {
		t.Parallel()

		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			{
				FactID:   "aws-res-1",
				FactKind: cloud.AWSResourceFactKind,
			},
			{
				FactID:        "finding-1",
				FactKind:      cloud.SecurityFindingFactKind,
				CollectorKind: "collector-aws-cloud",
				SourceRef:     facts.Ref{SourceSystem: " guardduty "},
			},
			{
				FactID:   "finding-2",
				FactKind: cloud.SecurityFindingFactKind,
			},
		})

		intent, ok := BuildCloudSecurityFindingMaterializationReducerIntent(scopeID, generationID, lookup)
		if !ok {
			t.Fatal("BuildCloudSecurityFindingMaterializationReducerIntent() ok = false, want true")
		}
		if intent.Domain != reducer.DomainCloudSecurityFindingMaterialization {
			t.Fatalf("Domain = %q, want %q", intent.Domain, reducer.DomainCloudSecurityFindingMaterialization)
		}
		if intent.ScopeID != scopeID || intent.GenerationID != generationID {
			t.Fatalf("Scope/Gen = %q/%q, want %q/%q", intent.ScopeID, intent.GenerationID, scopeID, generationID)
		}
		if intent.EntityKey != "cloud_security_finding_materialization:"+scopeID {
			t.Fatalf("EntityKey = %q, want %q", intent.EntityKey, "cloud_security_finding_materialization:"+scopeID)
		}
		if intent.FactID != "finding-1" {
			t.Fatalf("FactID = %q, want earliest finding fact %q", intent.FactID, "finding-1")
		}
		if intent.SourceSystem != "guardduty" {
			t.Fatalf("SourceSystem = %q, want %q", intent.SourceSystem, "guardduty")
		}
	})

	t.Run("skips when no cloud_security_finding fact present", func(t *testing.T) {
		t.Parallel()

		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			{FactID: "aws-res-1", FactKind: cloud.AWSResourceFactKind},
		})

		if _, ok := BuildCloudSecurityFindingMaterializationReducerIntent(scopeID, generationID, lookup); ok {
			t.Fatal("expected ok = false when no cloud_security_finding facts exist")
		}
	})

	t.Run("fires on security collector control-plane metadata with zero findings", func(t *testing.T) {
		t.Parallel()

		for _, rt := range []string{
			"aws_guardduty_detector",
			"aws_securityhub_hub",
			"aws_inspector2_account",
			"aws_organizations_account",
			"aws_trusted_advisor_account",
		} {
			lookup := projectorintent.NewFactLookup([]facts.Envelope{
				{
					FactID:        "meta-" + rt,
					FactKind:      cloud.AWSResourceFactKind,
					CollectorKind: "collector-aws-cloud",
					Payload:       map[string]any{"resource_type": rt},
				},
			})
			intent, ok := BuildCloudSecurityFindingMaterializationReducerIntent(scopeID, generationID, lookup)
			if !ok {
				t.Fatalf("resource_type=%q: expected intent for zero-finding retraction check, got ok=false", rt)
			}
			if intent.FactID != "meta-"+rt {
				t.Fatalf("resource_type=%q: FactID = %q, want meta-%s", rt, intent.FactID, rt)
			}
		}
	})

	t.Run("fires on a finding-service aws_warning as the only evidence", func(t *testing.T) {
		t.Parallel()

		for _, service := range []string{"guardduty", "securityhub", "inspector2", "inspector", "trustedadvisor"} {
			lookup := projectorintent.NewFactLookup([]facts.Envelope{
				{
					FactID:   "bucket-1",
					FactKind: cloud.AWSResourceFactKind,
					Payload:  map[string]any{"resource_type": "aws_s3_bucket"},
				},
				findingWarning("warn-s3", "s3"),
				findingWarning("warn-"+service, service),
			})

			intent, ok := BuildCloudSecurityFindingMaterializationReducerIntent(unslicedScopeID, generationID, lookup)
			if !ok {
				t.Fatalf("service %q: expected intent for a warning-only generation, got ok=false", service)
			}
			if intent.FactID != "warn-"+service {
				t.Fatalf("service %q: FactID = %q, want warn-%s", service, intent.FactID, service)
			}
			if intent.Domain != reducer.DomainCloudSecurityFindingMaterialization ||
				intent.EntityKey != "cloud_security_finding_materialization:"+unslicedScopeID {
				t.Fatalf("service %q: intent = %+v", service, intent)
			}
			if intent.SourceSystem != "aws" {
				t.Fatalf("service %q: SourceSystem = %q, want aws", service, intent.SourceSystem)
			}
		}
	})

	// On a dedicated-service slice the pass retracts that service whenever it
	// runs, so only its own warning may schedule it. A multi-service label such
	// as core takes any finding service's warning, like an unsliced scope.
	t.Run("matches a warning to the scope's service slice", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			slice, service string
			want           bool
		}{
			{"guardduty", "guardduty", true},
			{"inspector2", "inspector", true},
			{"inspector", "inspector2", true},
			{"guardduty", "securityhub", false},
			{"guardduty", "inspector2", false},
			{"config", "guardduty", false},
			{"s3", "guardduty", true},
			{"core", "inspector2", true},
			{"trustedadvisor", "trustedadvisor", true},
			{"trusted_advisor", "trustedadvisor", true},
			{"guardduty", "trustedadvisor", false},
			{"core", "trustedadvisor", true},
		} {
			sliced := unslicedScopeID + ":" + tc.slice
			lookup := projectorintent.NewFactLookup([]facts.Envelope{findingWarning("warn", tc.service)})
			if _, ok := BuildCloudSecurityFindingMaterializationReducerIntent(sliced, generationID, lookup); ok != tc.want {
				t.Fatalf("slice %q, warning for %q: intent = %v, want %v", tc.slice, tc.service, ok, tc.want)
			}
		}
	})

	// The first warning of the kind may name another service; the lookup must
	// reach the slice's own.
	t.Run("finds the slice's warning behind a foreign one", func(t *testing.T) {
		t.Parallel()

		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			findingWarning("warn-securityhub", "securityhub"),
			findingWarning("warn-guardduty", "guardduty"),
		})
		intent, ok := BuildCloudSecurityFindingMaterializationReducerIntent(scopeID, generationID, lookup)
		if !ok || intent.FactID != "warn-guardduty" {
			t.Fatalf("intent = %+v (ok=%v), want the slice's own warning", intent, ok)
		}
	})

	t.Run("keeps the control-plane anchor ahead of a warning", func(t *testing.T) {
		t.Parallel()

		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			findingWarning("warn-guardduty", "guardduty"),
			{
				FactID:   "hub-1",
				FactKind: cloud.AWSResourceFactKind,
				Payload:  map[string]any{"resource_type": "aws_securityhub_hub"},
			},
		})

		intent, ok := BuildCloudSecurityFindingMaterializationReducerIntent(scopeID, generationID, lookup)
		if !ok || intent.FactID != "hub-1" {
			t.Fatalf("intent = %+v (ok=%v), want the control-plane anchor hub-1", intent, ok)
		}
	})

	t.Run("skips warnings that are not finding evidence", func(t *testing.T) {
		t.Parallel()

		tombstoned := findingWarning("warn-tomb", "guardduty")
		tombstoned.IsTombstone = true
		undecodable := findingWarning("warn-bad", "guardduty")
		delete(undecodable.Payload, "region")
		noService := findingWarning("warn-none", "guardduty")
		delete(noService.Payload, "service_kind")
		skewed := findingWarning("warn-skew", "guardduty")
		skewed.SchemaVersion = "2.0.0"

		for name, envelope := range map[string]facts.Envelope{
			"non-finding service": findingWarning("warn-s3", "s3"),
			"tombstone":           tombstoned,
			// An undecodable warning must not schedule a pass: the reducer
			// would quarantine it, see an empty generation, and retract every
			// finding service.
			"undecodable":     undecodable,
			"no service kind": noService,
			"unknown major":   skewed,
		} {
			lookup := projectorintent.NewFactLookup([]facts.Envelope{envelope})
			if intent, ok := BuildCloudSecurityFindingMaterializationReducerIntent(scopeID, generationID, lookup); ok {
				t.Fatalf("%s: expected no intent, got %+v", name, intent)
			}
		}
	})

	t.Run("fires on vulnerability posture and trusted advisor fact kinds", func(t *testing.T) {
		t.Parallel()

		for _, kind := range []string{
			cloud.ResourceVulnerabilityPostureFactKind,
			cloud.TrustedAdvisorCheckFactKind,
			cloud.TrustedAdvisorResourceFactKind,
		} {
			lookup := projectorintent.NewFactLookup([]facts.Envelope{
				{
					FactID:        "fact-" + kind,
					FactKind:      kind,
					CollectorKind: "collector-aws-cloud",
				},
			})
			intent, ok := BuildCloudSecurityFindingMaterializationReducerIntent(scopeID, generationID, lookup)
			if !ok {
				t.Fatalf("fact_kind=%q: expected intent, got ok=false", kind)
			}
			if intent.FactID != "fact-"+kind || intent.Domain != reducer.DomainCloudSecurityFindingMaterialization {
				t.Fatalf("fact_kind=%q: got intent %+v", kind, intent)
			}
		}
	})
}

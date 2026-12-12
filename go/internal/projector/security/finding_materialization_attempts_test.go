// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"testing"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

func findingAttempt(factID, service, outcome string) facts.Envelope {
	return facts.Envelope{
		FactID:        factID,
		FactKind:      cloud.AWSServiceAttemptFactKind,
		SchemaVersion: cloud.AWSServiceAttemptSchemaVersion,
		SourceRef:     facts.Ref{SourceSystem: "aws"},
		Payload: map[string]any{
			"account_id":   "123456789012",
			"region":       "us-east-1",
			"service_kind": service,
			"outcome":      outcome,
		},
	}
}

func TestBuildCloudSecurityFindingMaterializationReducerIntent_ServiceAttempts(t *testing.T) {
	t.Parallel()

	const (
		scopeID         = "aws:123456789012:us-east-1:guardduty"
		unslicedScopeID = "aws:123456789012:us-east-1"
		generationID    = "gen-attempts-1"
	)

	t.Run("fires on a succeeded finding-service attempt as the only evidence", func(t *testing.T) {
		t.Parallel()

		for _, service := range []string{"guardduty", "securityhub", "inspector2", "inspector", " GuardDuty "} {
			lookup := projectorintent.NewFactLookup([]facts.Envelope{
				findingAttempt("att-ec2", "ec2", awsv1.AttemptOutcomeSucceeded),
				findingAttempt("att-s3", "s3", awsv1.AttemptOutcomeSucceeded),
				findingAttempt("att-"+service, service, awsv1.AttemptOutcomeSucceeded),
			})
			intent, ok := BuildCloudSecurityFindingMaterializationReducerIntent(unslicedScopeID, generationID, lookup)
			if !ok {
				t.Fatalf("service %q: expected intent for succeeded attempt, got ok=false", service)
			}
			if intent.FactID != "att-"+service {
				t.Fatalf("service %q: FactID = %q, want att-%s", service, intent.FactID, service)
			}
			if intent.Domain != reducer.DomainCloudSecurityFindingMaterialization ||
				intent.EntityKey != "cloud_security_finding_materialization:"+unslicedScopeID {
				t.Fatalf("service %q: intent = %+v", service, intent)
			}
		}
	})

	t.Run("matches a succeeded attempt to the scope's service slice", func(t *testing.T) {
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
			{"trustedadvisor", "guardduty", false},
			{"core", "guardduty", true},
			{"security", "guardduty", true},
			{"s3", "guardduty", true},
		} {
			sliced := unslicedScopeID + ":" + tc.slice
			lookup := projectorintent.NewFactLookup([]facts.Envelope{
				findingAttempt("att", tc.service, awsv1.AttemptOutcomeSucceeded),
			})
			if _, ok := BuildCloudSecurityFindingMaterializationReducerIntent(sliced, generationID, lookup); ok != tc.want {
				t.Fatalf("slice %q, attempt for %q: intent = %v, want %v", tc.slice, tc.service, ok, tc.want)
			}
		}
	})

	t.Run("skips non-finding, non-succeeded, foreign-account, tombstoned, and undecodable attempts", func(t *testing.T) {
		t.Parallel()

		tombstoned := findingAttempt("att-tomb", "guardduty", awsv1.AttemptOutcomeSucceeded)
		tombstoned.IsTombstone = true
		undecodable := findingAttempt("att-bad", "guardduty", "partial")
		missingRegion := findingAttempt("att-noreg", "guardduty", awsv1.AttemptOutcomeSucceeded)
		delete(missingRegion.Payload, "region")
		otherAccount := findingAttempt("att-acct", "guardduty", awsv1.AttemptOutcomeSucceeded)
		otherAccount.Payload["account_id"] = "999999999999"
		skewed := findingAttempt("att-skew", "guardduty", awsv1.AttemptOutcomeSucceeded)
		skewed.SchemaVersion = "2.0.0"

		for name, env := range map[string]facts.Envelope{
			"non-finding ec2":       findingAttempt("att-ec2", "ec2", awsv1.AttemptOutcomeSucceeded),
			"non-finding s3":        findingAttempt("att-s3", "s3", awsv1.AttemptOutcomeSucceeded),
			"non-finding ta":        findingAttempt("att-ta", "trustedadvisor", awsv1.AttemptOutcomeSucceeded),
			"failed guardduty":      findingAttempt("att-fail", "guardduty", awsv1.AttemptOutcomeFailed),
			"degraded guardduty":    findingAttempt("att-deg", "guardduty", awsv1.AttemptOutcomeDegraded),
			"tombstone":             tombstoned,
			"invalid outcome":       undecodable,
			"missing region":        missingRegion,
			"other account":         otherAccount,
			"unknown major version": skewed,
		} {
			for _, targetScope := range []string{scopeID, unslicedScopeID} {
				lookup := projectorintent.NewFactLookup([]facts.Envelope{env})
				if intent, ok := BuildCloudSecurityFindingMaterializationReducerIntent(targetScope, generationID, lookup); ok {
					t.Fatalf("%s on %s: expected no intent, got %+v", name, targetScope, intent)
				}
			}
		}
	})

	t.Run("finds the slice's succeeded attempt behind a foreign or failed one", func(t *testing.T) {
		t.Parallel()

		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			findingAttempt("att-sh", "securityhub", awsv1.AttemptOutcomeSucceeded),
			findingAttempt("att-gd-fail", "guardduty", awsv1.AttemptOutcomeFailed),
			findingAttempt("att-gd-ok", "guardduty", awsv1.AttemptOutcomeSucceeded),
		})
		intent, ok := BuildCloudSecurityFindingMaterializationReducerIntent(scopeID, generationID, lookup)
		if !ok || intent.FactID != "att-gd-ok" {
			t.Fatalf("intent = %+v (ok=%v), want att-gd-ok", intent, ok)
		}
	})

	t.Run("keeps warning anchor ahead of a service attempt", func(t *testing.T) {
		t.Parallel()

		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			findingAttempt("att-gd", "guardduty", awsv1.AttemptOutcomeSucceeded),
			findingWarning("warn-gd", "guardduty"),
		})
		intent, ok := BuildCloudSecurityFindingMaterializationReducerIntent(scopeID, generationID, lookup)
		if !ok || intent.FactID != "warn-gd" {
			t.Fatalf("intent = %+v (ok=%v), want warning anchor warn-gd", intent, ok)
		}
	})
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// TestBuildProjectionQueuesFindingMaterializationForWarningOnlyEvidence drives
// the real projection path: a generation whose only finding-service evidence is
// an aws_warning must enqueue cloud security finding materialization, or the
// denied or expired service keeps its stale findings forever.
func TestBuildProjectionQueuesFindingMaterializationForWarningOnlyEvidence(t *testing.T) {
	t.Parallel()

	const (
		scopeID      = "aws:123456789012:us-east-1"
		generationID = "gen-warning-1"
	)
	envelope := func(factID, kind string, payload map[string]any) facts.Envelope {
		return facts.Envelope{
			FactID: factID, ScopeID: scopeID, GenerationID: generationID, FactKind: kind,
			SchemaVersion: "1.0.0", StableFactKey: factID,
			SourceRef: facts.Ref{SourceSystem: "aws"}, Payload: payload,
		}
	}
	bucket := envelope("bucket-1", cloud.AWSResourceFactKind, map[string]any{
		"account_id": "123456789012", "region": "us-east-1",
		"resource_type": "aws_s3_bucket", "resource_id": "bucket-1",
	})

	for _, tt := range []struct {
		name, service, account string
		want                   bool
	}{
		{name: "guardduty", service: "guardduty", account: "123456789012", want: true},
		{name: "s3", service: "s3", account: "123456789012", want: false},
		// A warning for another account is quarantined by the reducer and
		// covers nothing there, so it must not schedule a pass either.
		{name: "guardduty other account", service: "guardduty", account: "999999999999", want: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			projection, err := buildProjection(
				scope.IngestionScope{ScopeID: scopeID, ScopeKind: scope.KindAccount, SourceSystem: "aws"},
				scope.ScopeGeneration{GenerationID: generationID, ScopeID: scopeID},
				[]facts.Envelope{bucket, envelope("warn-1", cloud.AWSWarningFactKind, map[string]any{
					"account_id": tt.account, "region": "us-east-1", "service_kind": tt.service,
					"warning_kind": "loader_failed", "error_class": "access_denied",
				})},
			)
			if err != nil {
				t.Fatalf("buildProjection() error = %v", err)
			}
			got := false
			for _, intent := range projection.reducerIntents {
				if intent.Domain == reducer.DomainCloudSecurityFindingMaterialization {
					got = true
				}
			}
			if got != tt.want {
				t.Fatalf("finding materialization intent present = %v, want %v (intents %+v)",
					got, tt.want, projection.reducerIntents)
			}
		})
	}
}

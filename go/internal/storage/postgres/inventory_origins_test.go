// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/tfconfigstate"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercloudinventory "github.com/eshu-hq/eshu/go/internal/reducer/cloudinventory"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
)

// TestPostgresCloudInventoryEvidenceLoaderPromotesAppliedAndDeclaredOrigins
// proves matched active terraform_state_resource (SourceLayerApplied) and
// matched config TerraformResource (SourceLayerDeclared) fold into
// CloudInventoryAdmissionHandler so management_origin obeys
// declared > applied > observed, while ambiguous multi-state-scope ARN claims
// refuse origin promotion and stay observed.
func TestPostgresCloudInventoryEvidenceLoaderPromotesAppliedAndDeclaredOrigins(t *testing.T) {
	t.Parallel()

	const (
		awsScopeID   = "aws:111111111111:us-east-1:s3"
		awsGen       = "gen-aws-1"
		stateScopeA  = "state_snapshot:s3:backend-a"
		stateGenA    = "gen-state-a"
		stateScopeB  = "state_snapshot:s3:backend-b"
		stateGenB    = "gen-state-b"
		configScope  = "repository:infra"
		configCommit = "commit-1"
		declaredARN  = "arn:aws:s3:::declared-bucket"
		appliedARN   = "arn:aws:s3:::applied-bucket"
		observedARN  = "arn:aws:s3:::observed-bucket"
		ambiguousARN = "arn:aws:s3:::ambiguous-bucket"
	)

	observedRows := [][]any{
		{cloud.AWSResourceFactKind, declaredARN, []byte(`{"arn":"` + declaredARN + `","resource_type":"aws_s3_bucket","account_id":"111111111111","resource_id":"declared-bucket","region":"us-east-1"}`)},
		{cloud.AWSResourceFactKind, appliedARN, []byte(`{"arn":"` + appliedARN + `","resource_type":"aws_s3_bucket","account_id":"111111111111","resource_id":"applied-bucket","region":"us-east-1"}`)},
		{cloud.AWSResourceFactKind, observedARN, []byte(`{"arn":"` + observedARN + `","resource_type":"aws_s3_bucket","account_id":"111111111111","resource_id":"observed-bucket","region":"us-east-1"}`)},
		{cloud.AWSResourceFactKind, ambiguousARN, []byte(`{"arn":"` + ambiguousARN + `","resource_type":"aws_s3_bucket","account_id":"111111111111","resource_id":"ambiguous-bucket","region":"us-east-1"}`)},
	}
	stateMatches := [][]any{
		// declaredARN matches unique active state scope A (address in config).
		{declaredARN, stateScopeA, stateGenA, "aws_s3_bucket.declared", "aws_s3_bucket", "lineage-a"},
		// appliedARN matches unique active state scope B (no config repo resolves it -> stays applied).
		{appliedARN, stateScopeB, stateGenB, "aws_s3_bucket.applied", "aws_s3_bucket", "lineage-b"},
		// ambiguousARN matches BOTH stateScopeA and stateScopeB -> must NOT promote origin.
		{ambiguousARN, stateScopeA, stateGenA, "aws_s3_bucket.ambig_a", "aws_s3_bucket", "lineage-a"},
		{ambiguousARN, stateScopeB, stateGenB, "aws_s3_bucket.ambig_b", "aws_s3_bucket", "lineage-b"},
	}

	db := &fakeExecQueryer{
		execResults: []sql.Result{fakeResultWithRowsAffected{rowsAffected: 4}},
		queryResponses: []queueFakeRows{
			{rows: observedRows},
			{rows: stateMatches},
		},
	}

	loader := PostgresCloudInventoryEvidenceLoader{
		DB:                            db,
		IncludeTerraformStateEvidence: true,
		ConfigResolver: &stubAWSRuntimeDriftConfigResolver{
			anchors: map[string]tfstatebackend.CommitAnchor{
				"s3:backend-a": {ScopeID: configScope, CommitID: configCommit},
			},
		},
		OverlaidConfig: func(_ context.Context, scopeID, generationID string) (tfstate.OverlaidConfig, error) {
			if scopeID != configScope || generationID != configCommit {
				return tfstate.OverlaidConfig{}, nil
			}
			return tfstate.NewOverlaidConfig(map[string]*tfconfigstate.ResourceRow{
				"aws_s3_bucket.declared": {
					Address:      "aws_s3_bucket.declared",
					ResourceType: "aws_s3_bucket",
				},
			}, nil, nil), nil
		},
	}

	handler := reducercloudinventory.CloudInventoryAdmissionHandler{
		EvidenceLoader: loader,
		Writer:         reducercloudinventory.PostgresCloudInventoryAdmissionWriter{DB: db},
	}
	intent := cloudInventoryAdmissionIntent()
	intent.ScopeID = awsScopeID
	intent.GenerationID = awsGen
	if _, err := handler.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}

	if got, want := len(db.queries), 2; got != want {
		t.Fatalf("query count = %d, want %d (observed + migration-180 state ARN lookup)", got, want)
	}
	stateSQL := strings.Join(strings.Fields(db.queries[1].query), " ")
	for _, want := range []string{
		"state_arn_matches AS MATERIALIZED (",
		"CROSS JOIN LATERAL (",
		"fact.fact_kind = 'terraform_state_resource'",
		"btrim(COALESCE(fact.payload->'attributes'->>'arn', '')) <> ''",
		"fact.payload->'attributes'->>'arn' = aws_arn.arn OFFSET 0",
		"JOIN ingestion_scopes AS scope",
	} {
		if !strings.Contains(stateSQL, want) {
			t.Fatalf("cloud inventory state ARN query missing migration-180/fenced fragment %q:\n%s", want, db.queries[1].query)
		}
	}

	rows := decodeCloudInventoryBatchedRows(t, db.execs)
	byARN := make(map[string]map[string]any, len(rows))
	for _, row := range rows {
		payload := cloudInventoryDecodePayload(t, row.payload)
		raw, _ := payload["raw_identity"].(string)
		byARN[raw] = payload
	}

	assertOrigin := func(arn, wantOrigin string, wantDeclared, wantApplied, wantObserved bool) {
		t.Helper()
		payload, ok := byARN[arn]
		if !ok {
			t.Fatalf("missing admitted row for %q", arn)
		}
		if got := payload["management_origin"]; got != wantOrigin {
			t.Fatalf("%s management_origin = %v, want %q", arn, got, wantOrigin)
		}
		if got := payload["has_declared_evidence"]; got != wantDeclared {
			t.Fatalf("%s has_declared_evidence = %v, want %v", arn, got, wantDeclared)
		}
		if got := payload["has_applied_evidence"]; got != wantApplied {
			t.Fatalf("%s has_applied_evidence = %v, want %v", arn, got, wantApplied)
		}
		if got := payload["has_observed_evidence"]; got != wantObserved {
			t.Fatalf("%s has_observed_evidence = %v, want %v", arn, got, wantObserved)
		}
	}

	assertOrigin(declaredARN, "declared", true, true, true)
	assertOrigin(appliedARN, "applied", false, true, true)
	assertOrigin(observedARN, "observed", false, false, true)
	assertOrigin(ambiguousARN, "observed", false, false, true)
}

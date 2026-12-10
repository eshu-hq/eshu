// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12471 disposable PostgreSQL proof that AWS transient carry-forward carries aws_relationship rows: a throttled lambda service keeps its execution-role edge and a throttled s3 service keeps the byte-identical collector relationship golden through the real SQL reader (gen-2 fact ids, gen-1 stable keys and payloads), the AWS relationship reducer's edge rows and per-service inputs built from gen-2 equal gen-1's, an access_denied lambda warning still retracts the edge, the reader honours the warning region plus aws-global and skips other regions, a failed or superseded newer generation is never the carry source, and EXPLAIN shows the reader bounded by scope and generation indexes with aws_relationship in the selector list
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

const (
	awsCarryS3Golden  = "aws_relationship_s3_bucket_logs_to_bucket.json"
	awsCarryIAMGolden = "aws_relationship_iam_role_trusts_principal.json"
	awsCarryLambdaRel = "aws_relationship/" + awsCarryLambdaARN + "#execution-role#" + awsCarryRoleARN
)

// awsCarryRelationshipBaseline commits and projects gen-1: a lambda function
// with its execution-role edge, the iam role it targets, and the collector's
// s3 and iam relationship goldens.
func awsCarryRelationshipBaseline(p *awsCarryProof) {
	p.t.Helper()
	observed := time.Date(2026, time.November, 30, 8, 0, 0, 0, time.UTC)
	p.planAndCommit("gen-1", []facts.Envelope{
		awsCarryTypedResource(p.t, "gen-1", "lambda", awsCarryRegion, "aws_lambda_function", awsCarryLambdaARN, observed),
		awsCarryTypedResource(p.t, "gen-1", "iam", "aws-global", "aws_iam_role", awsCarryRoleARN, observed),
		awsCarryLambdaRoleRelationship(p.t, "gen-1", observed),
		awsCarryGoldenRelationship(p.t, "gen-1", awsCarryS3Golden, observed),
		awsCarryGoldenRelationship(p.t, "gen-1", awsCarryIAMGolden, observed),
	})
}

// TestAWSCarryForwardCarriesThrottledRelationshipLive is the K1 regression:
// lambda and s3 throttle in gen-2 while iam answers. gen-2 must hold the
// lambda execution-role edge and the collector's s3 relationship golden with
// gen-2 fact ids and gen-1 stable keys and payloads, read through the real
// SQL reader. The AWS relationship reducer must build the same edge rows and
// the same lambda inputs from gen-2 as from gen-1, so it retracts nothing.
func TestAWSCarryForwardCarriesThrottledRelationshipLive(t *testing.T) {
	p := openAWSCarryProof(t)
	awsCarryRelationshipBaseline(p)
	baseline := p.rows("gen-1")
	baseEdges, baseLambda := p.relationshipInputs("gen-1", "lambda")
	if !hasEdge(baseEdges, "lambda_function_uses_execution_role") {
		t.Fatalf("gen-1 edges = %v, want the lambda execution-role edge (proof would be vacuous)", baseEdges)
	}

	now := p.clock.Add(time.Minute)
	result := p.planAndCommit("gen-2", []facts.Envelope{
		awsCarryWarningIn(t, "gen-2", "lambda", awsCarryRegion, "throttled", now),
		awsCarryWarningIn(t, "gen-2", "s3", awsCarryRegion, "throttled", now),
		awsCarryTypedResource(t, "gen-2", "iam", "aws-global", "aws_iam_role", awsCarryRoleARN, now),
		awsCarryGoldenRelationship(t, "gen-2", awsCarryIAMGolden, now),
	})
	if len(result.Facts) != 3 {
		t.Fatalf("gen-2 carried %d rows, want 3 (lambda function, lambda edge, s3 golden)", len(result.Facts))
	}
	got := p.rows("gen-2")
	for _, key := range []string{
		awsCarryLambdaRel,
		"aws_relationship/" + awsCarryS3Golden,
		"aws_resource/" + awsCarryLambdaARN,
	} {
		carried, ok := got[key]
		if !ok {
			t.Fatalf("gen-2 did not carry %s", key)
		}
		original := baseline[key]
		if carried.FactID == original.FactID {
			t.Fatalf("gen-2 %s kept the gen-1 fact_id %s", key, original.FactID)
		}
		if carried.StableKey != original.StableKey || carried.Payload != original.Payload ||
			carried.SchemaVersion != original.SchemaVersion || !carried.ObservedAt.Equal(original.ObservedAt) {
			t.Fatalf("gen-2 %s = %+v, want gen-1 stable key and payload %+v", key, carried, original)
		}
	}
	// iam answered, so its own rows are gen-2's, not carried copies.
	if own := got["aws_relationship/"+awsCarryIAMGolden]; !own.ObservedAt.Equal(now) {
		t.Fatalf("gen-2 iam golden observed_at = %v, want its own %v", own.ObservedAt, now)
	}

	edges, lambda := p.relationshipInputs("gen-2", "lambda")
	if !reflect.DeepEqual(edges, baseEdges) {
		t.Fatalf("gen-2 edge rows = %v, want gen-1's %v", edges, baseEdges)
	}
	if !reflect.DeepEqual(lambda, baseLambda) {
		t.Fatalf("gen-2 lambda inputs = %v, want gen-1's %v", lambda, baseLambda)
	}
}

// TestAWSCarryForwardRetractsRelationshipOnAccessDeniedLive is the paired
// negative: an access_denied lambda warning is a real answer, so gen-2 holds
// no lambda edge and the reducer's edge rows drop it.
func TestAWSCarryForwardRetractsRelationshipOnAccessDeniedLive(t *testing.T) {
	p := openAWSCarryProof(t)
	awsCarryRelationshipBaseline(p)
	now := p.clock.Add(time.Minute)
	result := p.planAndCommit("gen-2", []facts.Envelope{
		awsCarryWarningIn(t, "gen-2", "lambda", awsCarryRegion, "access_denied", now),
		awsCarryTypedResource(t, "gen-2", "iam", "aws-global", "aws_iam_role", awsCarryRoleARN, now),
		awsCarryGoldenRelationship(t, "gen-2", awsCarryS3Golden, now),
		awsCarryGoldenRelationship(t, "gen-2", awsCarryIAMGolden, now),
	})
	if len(result.Facts) != 0 {
		t.Fatalf("gen-2 carried %d rows, want none for access_denied", len(result.Facts))
	}
	if _, ok := p.rows("gen-2")[awsCarryLambdaRel]; ok {
		t.Fatal("gen-2 holds the lambda edge after access_denied")
	}
	edges, lambda := p.relationshipInputs("gen-2", "lambda")
	if hasEdge(edges, "lambda_function_uses_execution_role") || len(lambda) != 0 {
		t.Fatalf("gen-2 edges %v / lambda inputs %v, want the lambda edge retracted", edges, lambda)
	}
}

// awsCarryRegionBaseline commits gen-1 with one guardduty detector in
// us-east-1, one in us-west-2, and one aws-global row.
func awsCarryRegionBaseline(p *awsCarryProof) {
	p.t.Helper()
	observed := time.Date(2026, time.November, 30, 8, 0, 0, 0, time.UTC)
	p.planAndCommit("gen-1", []facts.Envelope{
		awsCarryTypedResource(p.t, "gen-1", "guardduty", "us-east-1", "aws_guardduty_detector", "detector-east", observed),
		awsCarryTypedResource(p.t, "gen-1", "guardduty", "us-west-2", "aws_guardduty_detector", "detector-west", observed),
		awsCarryTypedResource(p.t, "gen-1", "guardduty", "aws-global", "aws_guardduty_detector", "detector-global", observed),
	})
}

// TestAWSCarryForwardReaderRegionFilterLive proves the reader carries a
// slice's own region and aws-global and never another region's rows, and
// that an own aws-global row in the new generation counts as the service
// having answered, so nothing carries.
func TestAWSCarryForwardReaderRegionFilterLive(t *testing.T) {
	cases := []struct {
		name, region string
		ownGlobal    bool
		want         []string
	}{
		{name: "us-east-1 slice", region: "us-east-1", want: []string{"detector-east", "detector-global"}},
		{name: "us-west-2 slice", region: "us-west-2", want: []string{"detector-global", "detector-west"}},
		{name: "own aws-global row blocks the slice", region: "us-east-1", ownGlobal: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := openAWSCarryProof(t)
			awsCarryRegionBaseline(p)
			now := p.clock.Add(time.Minute)
			own := []facts.Envelope{awsCarryWarningIn(t, "gen-2", "guardduty", tc.region, "throttled", now)}
			if tc.ownGlobal {
				own = append(own, awsCarryTypedResource(t, "gen-2", "guardduty", "aws-global",
					"aws_guardduty_detector", "detector-global", now))
			}
			result := p.planAndCommit("gen-2", own)
			var carried []string
			for _, envelope := range result.Facts {
				carried = append(carried, envelope.StableFactKey)
			}
			slices.Sort(carried)
			if !slices.Equal(carried, tc.want) {
				t.Fatalf("carried %v, want %v", carried, tc.want)
			}
		})
	}
}

// TestAWSCarryForwardSourceIgnoresFailedAndSupersededLive proves the source
// is the newest pending or active generation: a newer failed generation and
// a newer superseded generation, each holding a guardduty row, are skipped
// and the carry reads the active gen-1.
func TestAWSCarryForwardSourceIgnoresFailedAndSupersededLive(t *testing.T) {
	p := openAWSCarryProof(t)
	awsCarryRegionBaseline(p)
	for i, status := range []string{"failed", "superseded"} {
		generation := "gen-" + status
		if _, err := p.database.ExecContext(context.Background(), `
INSERT INTO scope_generations
SELECT (jsonb_populate_record(NULL::scope_generations, to_jsonb(sg)
  || jsonb_build_object('generation_id', $1::text, 'status', $2::text,
       'ingested_at', sg.ingested_at + make_interval(hours => $3::int)))).*
FROM scope_generations sg WHERE sg.generation_id = 'gen-1'`, generation, status, i+1); err != nil {
			t.Fatalf("seed %s generation: %v", status, err)
		}
		if _, err := p.database.ExecContext(context.Background(), `
INSERT INTO fact_records
SELECT (jsonb_populate_record(NULL::fact_records, to_jsonb(f)
  || jsonb_build_object('generation_id', $1::text, 'fact_id', f.fact_id || '-' || $1::text,
       'stable_fact_key', $1::text || '-only'))).*
FROM fact_records f WHERE f.generation_id = 'gen-1' AND f.stable_fact_key = 'detector-east'`, generation); err != nil {
			t.Fatalf("seed %s fact: %v", status, err)
		}
	}
	now := p.clock.Add(time.Minute)
	result := p.planAndCommit("gen-3", []facts.Envelope{
		awsCarryWarningIn(t, "gen-3", "guardduty", "us-east-1", "throttled", now),
	})
	if source := p.markerSource("gen-3"); source != "gen-1" {
		t.Fatalf("carry source = %q, want the active gen-1 past newer failed and superseded generations", source)
	}
	for _, envelope := range result.Facts {
		if strings.HasSuffix(envelope.StableFactKey, "-only") {
			t.Fatalf("carried %s from a failed or superseded generation", envelope.StableFactKey)
		}
	}
	if len(result.Facts) != 2 {
		t.Fatalf("carried %d rows, want gen-1's detector-east and detector-global", len(result.Facts))
	}
}

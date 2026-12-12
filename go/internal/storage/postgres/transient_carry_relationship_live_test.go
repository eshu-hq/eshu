// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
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

	t.Run("sole-loader securityhub and trustedadvisor carry across regions", func(t *testing.T) {
		p := openAWSCarryProof(t)
		observed := time.Date(2026, time.November, 30, 8, 0, 0, 0, time.UTC)
		findingIn := func(region, id string) facts.Envelope {
			env := awsCarryFinding("gen-1", "securityhub", id, "ACTIVE", observed)
			env.Payload["region"] = region
			return env
		}
		p.planAndCommit("gen-1", []facts.Envelope{
			findingIn("us-east-1", "sh-east"),
			findingIn("us-west-2", "sh-west"),
			findingIn("eu-west-1", "sh-eu"),
			awsCarryTrustedAdvisorFact("gen-1", cloud.TrustedAdvisorCheckFactKind, "ta-check-null", nil, observed),
			awsCarryTrustedAdvisorFact("gen-1", cloud.TrustedAdvisorResourceFactKind, "ta-res-eu", "eu-west-1", observed),
			awsCarryResource("gen-1", "s3", "bucket-1", observed),
		})
		now := p.clock.Add(time.Minute)
		result := p.planAndCommit("gen-2", []facts.Envelope{
			awsCarryWarningWithClaimRegions(t, "gen-2", "securityhub", "us-east-1", "throttled", []string{"us-east-1"}, now),
			awsCarryWarningWithClaimRegions(t, "gen-2", "trustedadvisor", "us-east-1", "network_timeout", []string{"us-east-1"}, now),
			awsCarryResource("gen-2", "s3", "bucket-1", now),
		})
		var carried []string
		for _, env := range result.Facts {
			carried = append(carried, env.StableFactKey)
		}
		slices.Sort(carried)
		want := []string{"securityhub:sh-east", "securityhub:sh-eu", "securityhub:sh-west", "ta-check-null", "ta-res-eu"}
		if !slices.Equal(carried, want) {
			t.Fatalf("sole-loader carried %v, want %v", carried, want)
		}
		var markers []map[string]any
		if err := json.Unmarshal([]byte(p.marker("gen-2")), &markers); err != nil || len(markers) != 2 {
			t.Fatalf("gen-2 markers = %q (err %v), want 2 markers", p.marker("gen-2"), err)
		}
		for i, m := range markers {
			if m["sole_loader"] != true {
				t.Fatalf("marker[%d] = %v, want sole_loader=true", i, m)
			}
		}
	})

	t.Run("multi-region securityhub keeps payload-region filter and excludes trustedadvisor", func(t *testing.T) {
		p := openAWSCarryProof(t)
		observed := time.Date(2026, time.November, 30, 8, 0, 0, 0, time.UTC)
		findingIn := func(region, id string) facts.Envelope {
			env := awsCarryFinding("gen-1", "securityhub", id, "ACTIVE", observed)
			env.Payload["region"] = region
			return env
		}
		p.planAndCommit("gen-1", []facts.Envelope{
			findingIn("us-east-1", "sh-east"),
			findingIn("us-west-2", "sh-west"),
			awsCarryTrustedAdvisorFact("gen-1", cloud.TrustedAdvisorCheckFactKind, "ta-check-null", nil, observed),
			awsCarryTrustedAdvisorFact("gen-1", cloud.TrustedAdvisorResourceFactKind, "ta-res-eu", "eu-west-1", observed),
			awsCarryResource("gen-1", "s3", "bucket-1", observed),
		})
		now := p.clock.Add(time.Minute)
		result := p.planAndCommit("gen-2", []facts.Envelope{
			awsCarryWarningWithClaimRegions(t, "gen-2", "securityhub", "us-east-1", "throttled", []string{"us-east-1", "us-west-2"}, now),
			awsCarryWarningWithClaimRegions(t, "gen-2", "trustedadvisor", "us-east-1", "throttled", []string{"us-east-1", "us-west-2"}, now),
			awsCarryResource("gen-2", "s3", "bucket-1", now),
		})
		var carried []string
		for _, env := range result.Facts {
			carried = append(carried, env.StableFactKey)
		}
		if !slices.Equal(carried, []string{"securityhub:sh-east"}) {
			t.Fatalf("multi-region carried %v, want [securityhub:sh-east]", carried)
		}
	})

	t.Run("mixed sole-loader trustedadvisor and regional guardduty ignore superseded gen-0 and foreign regions", func(t *testing.T) {
		p := openAWSCarryProof(t)
		observedGen0 := time.Date(2026, time.November, 30, 7, 0, 0, 0, time.UTC)
		observedGen1 := time.Date(2026, time.November, 30, 8, 0, 0, 0, time.UTC)
		guarddutyFindingIn := func(gen, region, id string, observed time.Time) facts.Envelope {
			env := awsCarryFinding(gen, "guardduty", id, "ACTIVE", observed)
			env.Payload["region"] = region
			return env
		}
		// Seed older generation gen-0 (will be superseded by gen-1) with both
		// standard regional/global rows and Trusted Advisor fixed-service rows.
		p.planAndCommit("gen-0", []facts.Envelope{
			awsCarryTypedResource(t, "gen-0", "guardduty", "us-east-1", "aws_guardduty_detector", "detector-east-gen0", observedGen0),
			awsCarryTypedResource(t, "gen-0", "guardduty", "aws-global", "aws_guardduty_detector", "detector-global-gen0", observedGen0),
			awsCarryTypedResource(t, "gen-0", "guardduty", "eu-west-1", "aws_guardduty_detector", "detector-eu-gen0", observedGen0),
			guarddutyFindingIn("gen-0", "us-east-1", "gd-east-gen0", observedGen0),
			awsCarryTrustedAdvisorFact("gen-0", cloud.TrustedAdvisorCheckFactKind, "ta-check-gen0", nil, observedGen0),
			awsCarryTrustedAdvisorFact("gen-0", cloud.TrustedAdvisorResourceFactKind, "ta-res-gen0", "eu-west-1", observedGen0),
			awsCarryResource("gen-0", "s3", "bucket-1", observedGen0),
		})
		// Seed active predecessor gen-1, superseding gen-0.
		p.planAndCommit("gen-1", []facts.Envelope{
			awsCarryTypedResource(t, "gen-1", "guardduty", "us-east-1", "aws_guardduty_detector", "detector-east-gen1", observedGen1),
			awsCarryTypedResource(t, "gen-1", "guardduty", "aws-global", "aws_guardduty_detector", "detector-global-gen1", observedGen1),
			awsCarryTypedResource(t, "gen-1", "guardduty", "eu-west-1", "aws_guardduty_detector", "detector-eu-gen1", observedGen1),
			guarddutyFindingIn("gen-1", "us-east-1", "gd-east-gen1", observedGen1),
			guarddutyFindingIn("gen-1", "aws-global", "gd-global-gen1", observedGen1),
			guarddutyFindingIn("gen-1", "eu-west-1", "gd-eu-gen1", observedGen1),
			awsCarryTrustedAdvisorFact("gen-1", cloud.TrustedAdvisorCheckFactKind, "ta-check-gen1-null", nil, observedGen1),
			awsCarryTrustedAdvisorFact("gen-1", cloud.TrustedAdvisorResourceFactKind, "ta-res-gen1-eu", "eu-west-1", observedGen1),
			awsCarryResource("gen-1", "s3", "bucket-1", observedGen1),
		})
		for _, check := range []struct{ gen, wantStatus string }{
			{"gen-0", "superseded"},
			{"gen-1", "active"},
		} {
			var status string
			if err := p.database.QueryRowContext(context.Background(),
				`SELECT status FROM scope_generations WHERE scope_id = $1 AND generation_id = $2`,
				awsCarryScopeID, check.gen).Scan(&status); err != nil {
				t.Fatalf("read status of %s: %v", check.gen, err)
			}
			if status != check.wantStatus {
				t.Fatalf("%s status = %q, want %q", check.gen, status, check.wantStatus)
			}
		}

		// Execute readCarrySourceFixedServiceQuery with both arms active:
		// Arm 1 handles non-sole-loader regional guardduty (us-east-1 + aws-global),
		// Arm 2 handles sole-loader trustedadvisor (all regions / null region).
		now := p.clock.Add(time.Minute)
		result := p.planAndCommit("gen-2", []facts.Envelope{
			awsCarryWarningIn(t, "gen-2", "guardduty", "us-east-1", "throttled", now),
			awsCarryWarningWithClaimRegions(t, "gen-2", "trustedadvisor", "us-east-1", "network_timeout", []string{"us-east-1"}, now),
			awsCarryResource("gen-2", "s3", "bucket-1", now),
		})
		var carried []string
		for _, env := range result.Facts {
			carried = append(carried, env.StableFactKey)
		}
		slices.Sort(carried)
		want := []string{
			"detector-east-gen1",
			"detector-global-gen1",
			"guardduty:gd-east-gen1",
			"guardduty:gd-global-gen1",
			"ta-check-gen1-null",
			"ta-res-gen1-eu",
		}
		if !slices.Equal(carried, want) {
			t.Fatalf("mixed fixed-service + regional carried %v, want %v", carried, want)
		}
		var markers []map[string]any
		if err := json.Unmarshal([]byte(p.marker("gen-2")), &markers); err != nil || len(markers) != 2 {
			t.Fatalf("gen-2 markers = %q (err %v), want 2 markers", p.marker("gen-2"), err)
		}
		if markers[0]["service_kind"] != "guardduty" || markers[0]["source_generation_id"] != "gen-1" ||
			markers[0]["carried_facts"] != float64(4) {
			t.Fatalf("guardduty marker = %v", markers[0])
		}
		if _, ok := markers[0]["sole_loader"]; ok {
			t.Fatalf("guardduty marker unexpectedly set sole_loader: %v", markers[0])
		}
		if markers[1]["service_kind"] != "trustedadvisor" || markers[1]["source_generation_id"] != "gen-1" ||
			markers[1]["carried_facts"] != float64(2) || markers[1]["sole_loader"] != true {
			t.Fatalf("trustedadvisor marker = %v", markers[1])
		}
	})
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

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"

	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost/awscarry"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/carry"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// awsCarrySSMHostFact builds one SSM host fact with the payload keys the
// satellite writes (eshu-collector-aws-cloud a9f985e NewSSMHostApplicationFact
// and NewSSMHostPlatformFact). extra adds keys the satellite does not write.
func awsCarrySSMHostFact(generationID, kind, instanceID string, extra map[string]any, observedAt time.Time) facts.Envelope {
	return awsCarrySSMHostFactIn(generationID, kind, awsCarryRegion, instanceID, extra, observedAt)
}

func awsCarrySSMHostFactIn(generationID, kind, region, instanceID string, extra map[string]any, observedAt time.Time) facts.Envelope {
	payload := map[string]any{
		"partition": "aws", "account_id": "123456789012", "region": region, "instance_id": instanceID,
		"resource_type": "AWS::EC2::Instance", "collector_instance_id": "aws-carry-proof",
	}
	switch kind {
	case "aws_ssm_host_application":
		payload["source_type"] = "AWS:Application"
		payload["schema_version"] = "1.0.0"
		payload["capture_time"] = "2026-11-30T08:00:00Z"
		payload["name"] = "example-agent"
	default:
		payload["source_type"] = "describe_instance_information"
		payload["observation_time"] = "2026-11-30T08:01:00Z"
		payload["platform_type"] = "Linux"
	}
	for key, value := range extra {
		payload[key] = value
	}
	key := kind + ":" + region + ":" + instanceID
	return awsCarryEnvelope(generationID, sdkcollector.Fact{
		Kind: kind, SchemaVersion: "1.0.0", StableKey: key,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: observedAt,
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: key, URI: "aws://ssm", RecordID: key},
		Payload:   payload,
	})
}

func awsCarryTrustedAdvisorFact(generationID, kind, key string, region any, observedAt time.Time) facts.Envelope {
	payload := map[string]any{
		"account_id": "123456789012", "dedup_key": key, "status": "warning",
	}
	if region != nil {
		payload["region"] = region
	}
	return awsCarryEnvelope(generationID, sdkcollector.Fact{
		Kind: kind, SchemaVersion: "1.0.0", StableKey: key,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: observedAt,
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: key, URI: "aws://trustedadvisor", RecordID: key},
		Payload:   payload,
	})
}

func seedSSMHeavyBaseline(t *testing.T, p *awsCarryProof, hosts, buckets int, observed time.Time) {
	t.Helper()
	envelopes := make([]facts.Envelope, 0, hosts*2+buckets)
	for i := range hosts {
		id := fmt.Sprintf("i-%017d", i+1)
		envelopes = append(envelopes,
			awsCarrySSMHostFact("gen-1", cloud.SSMHostApplicationFactKind, id, nil, observed),
			awsCarrySSMHostFact("gen-1", cloud.SSMHostPlatformFactKind, id, nil, observed),
		)
	}
	for i := range buckets {
		envelopes = append(envelopes, awsCarryResource("gen-1", "s3", fmt.Sprintf("bucket-%d", i+1), observed))
	}
	p.planAndCommit("gen-1", envelopes)
}

// TestAWSCarryForwardDropsSSMHostRowsOnDiscoveryThrottleLive pins the
// eshu-hq/eshu#12586 ruling through the real SQL reader and commit path. In
// gen-2 the ssm_host_inventory discovery call and guardduty are throttled and
// ec2 answers. guardduty's detector carries, the control that the reader
// works. None of gen-1's SSM host rows carry, including one with a stray
// top-level service_kind of ssm_host_inventory, which proves the exclusion is
// by kind and not by a missing payload key.
func TestAWSCarryForwardDropsSSMHostRowsOnDiscoveryThrottleLive(t *testing.T) {
	p := openAWSCarryProof(t)
	observed := time.Date(2026, time.November, 30, 8, 0, 0, 0, time.UTC)
	p.planAndCommit("gen-1", []facts.Envelope{
		awsCarrySSMHostFact("gen-1", "aws_ssm_host_application", "i-00000000000000001", nil, observed),
		awsCarrySSMHostFact("gen-1", "aws_ssm_host_platform", "i-00000000000000001", nil, observed),
		awsCarrySSMHostFact("gen-1", "aws_ssm_host_application", "i-00000000000000009",
			map[string]any{"service_kind": "ssm_host_inventory"}, observed),
		awsCarryTypedResource(t, "gen-1", "guardduty", awsCarryRegion, "aws_guardduty_detector", "detector-east", observed),
		awsCarryTypedResource(t, "gen-1", "ec2", awsCarryRegion, "aws_ec2_instance", "instance-east", observed),
	})
	ssmBaseline := 0
	for key := range p.rows("gen-1") {
		if strings.HasPrefix(key, "aws_ssm_host_") {
			ssmBaseline++
		}
	}
	if ssmBaseline != 3 {
		t.Fatalf("gen-1 holds %d SSM host rows, want 3 (proof would be vacuous)", ssmBaseline)
	}

	now := p.clock.Add(time.Minute)
	result := p.planAndCommit("gen-2", []facts.Envelope{
		awsCarryWarningIn(t, "gen-2", "ssm_host_inventory", awsCarryRegion, "throttled", now),
		awsCarryWarningIn(t, "gen-2", "guardduty", awsCarryRegion, "throttled", now),
		awsCarryTypedResource(t, "gen-2", "ec2", awsCarryRegion, "aws_ec2_instance", "instance-east", now),
	})
	var carried []string
	for _, envelope := range result.Facts {
		carried = append(carried, envelope.FactKind+"/"+envelope.StableFactKey)
	}
	if want := []string{"aws_resource/detector-east"}; !slices.Equal(carried, want) {
		t.Fatalf("gen-2 carried %v, want %v", carried, want)
	}
	gen2 := p.rows("gen-2")
	if _, ok := gen2["aws_resource/detector-east"]; !ok {
		t.Fatal("gen-2 did not commit the carried guardduty detector")
	}
	for key := range gen2 {
		if strings.HasPrefix(key, "aws_ssm_host_") {
			t.Fatalf("gen-2 holds SSM host row %s after a throttled discovery call", key)
		}
	}
}

// TestAWSSSMHeavyScopeThrottledDiscoveryGuardLive proves #12590 against live
// Postgres: when non-carried SSM host rows (or account-global Trusted Advisor
// rows) hold more than half the prior generation's collector rows, one
// throttled discovery generation stores the fresh rows from every other
// service instead of tripping RefuseDestructiveSuccessor, while unwarned
// shrinks, surviving-total shrinks below half of the adjusted prior, and
// non-throttled region losses that push the adjusted total below half are
// refused, and EXPLAIN (ANALYZE, BUFFERS) confirms CountNonCarriedPriorFactsQuery
// uses fact_records_scope_generation_idx with no sequential scan.
func TestAWSSSMHeavyScopeThrottledDiscoveryGuardLive(t *testing.T) {
	observed := time.Date(2026, time.November, 30, 8, 0, 0, 0, time.UTC)

	t.Run("throttled ssm discovery stores fresh other services", func(t *testing.T) {
		p := openAWSCarryProof(t)
		seedSSMHeavyBaseline(t, p, 4, 2, observed) // 8 SSM + 2 S3 = 10 rows (80% SSM)
		if got := len(p.rows("gen-1")); got != 10 {
			t.Fatalf("gen-1 rows = %d, want 10", got)
		}
		now := p.clock.Add(time.Minute)
		result := p.planAndCommit("gen-2", []facts.Envelope{
			awsCarryWarningIn(t, "gen-2", "ssm_host_inventory", awsCarryRegion, "throttled", now),
			awsCarryResource("gen-2", "s3", "bucket-1", now),
			awsCarryResource("gen-2", "s3", "bucket-2", now),
		})
		if len(result.Facts) != 0 {
			t.Fatalf("gen-2 carried %d rows, want 0 (SSM host rows stay uncarried)", len(result.Facts))
		}
		if got := p.generationStatus("gen-2"); got != "active" {
			t.Fatalf("gen-2 status = %q, want active", got)
		}
		gen2 := p.rows("gen-2")
		if len(gen2) != 3 {
			t.Fatalf("gen-2 rows = %d, want 3 (warning + 2 fresh s3 buckets)", len(gen2))
		}
		for _, key := range []string{"aws_resource/bucket-1", "aws_resource/bucket-2"} {
			if row, ok := gen2[key]; !ok || !row.ObservedAt.Equal(now) {
				t.Fatalf("gen-2 %s = %+v (present=%v), want fresh row at %v", key, row, ok, now)
			}
		}
		decisions := guardDecisions(t, p.reader)
		wantKey := guardDecisionKey{
			telemetry.SuccessorGuardKindFull,
			telemetry.SuccessorGuardRuleNonCarriedLoaderFailure,
			telemetry.SuccessorGuardOutcomeStored,
		}
		if decisions[wantKey] != 1 {
			t.Fatalf("guard decisions = %v, want %v == 1", decisions, wantKey)
		}
	})

	t.Run("same shape without ssm warning is still refused", func(t *testing.T) {
		p := openAWSCarryProof(t)
		seedSSMHeavyBaseline(t, p, 4, 2, observed) // 10 rows
		now := p.clock.Add(time.Minute)
		own := []facts.Envelope{
			awsCarryResource("gen-2", "s3", "bucket-1", now),
			awsCarryResource("gen-2", "s3", "bucket-2", now),
		}
		if err := p.commit("gen-2", own, nil); err != nil {
			t.Fatalf("commit gen-2 error = %v, want quiet guard refusal", err)
		}
		if p.generationExists("gen-2") {
			t.Fatal("gen-2 committed without an ssm_host_inventory warning; guard must refuse")
		}
		if got := p.generationStatus("gen-1"); got != "active" {
			t.Fatalf("gen-1 status = %q, want active", got)
		}
		decisions := guardDecisions(t, p.reader)
		wantKey := guardDecisionKey{
			telemetry.SuccessorGuardKindFull,
			telemetry.SuccessorGuardRuleCollectorRatio,
			telemetry.SuccessorGuardOutcomeRefused,
		}
		if decisions[wantKey] != 1 {
			t.Fatalf("guard decisions = %v, want %v == 1", decisions, wantKey)
		}
	})

	t.Run("throttled ssm discovery still refuses when surviving services shrink under half", func(t *testing.T) {
		p := openAWSCarryProof(t)
		seedSSMHeavyBaseline(t, p, 4, 4, observed) // 8 SSM + 4 S3 = 12 rows
		now := p.clock.Add(time.Minute)
		own := []facts.Envelope{
			awsCarryWarningIn(t, "gen-2", "ssm_host_inventory", awsCarryRegion, "throttled", now),
			awsCarryResource("gen-2", "s3", "bucket-1", now),
		}
		if err := p.commit("gen-2", own, nil); err != nil {
			t.Fatalf("commit gen-2 error = %v, want quiet guard refusal", err)
		}
		if p.generationExists("gen-2") {
			t.Fatal("gen-2 committed despite surviving services shrinking from 4 to 1")
		}
		if got := p.generationStatus("gen-1"); got != "active" {
			t.Fatalf("gen-1 status = %q, want active", got)
		}
		decisions := guardDecisions(t, p.reader)
		wantKey := guardDecisionKey{
			telemetry.SuccessorGuardKindFull,
			telemetry.SuccessorGuardRuleNonCarriedLoaderFailure,
			telemetry.SuccessorGuardOutcomeRefused,
		}
		if decisions[wantKey] != 1 {
			t.Fatalf("guard decisions = %v, want %v == 1", decisions, wantKey)
		}
	})

	t.Run("multi-region ssm excludes only the throttled region", func(t *testing.T) {
		p := openAWSCarryProof(t)
		var gen1 []facts.Envelope
		for i := range 3 {
			id := fmt.Sprintf("i-%017d", i+1)
			gen1 = append(gen1,
				awsCarrySSMHostFactIn("gen-1", cloud.SSMHostApplicationFactKind, "us-east-1", id, nil, observed),
				awsCarrySSMHostFactIn("gen-1", cloud.SSMHostPlatformFactKind, "us-east-1", id, nil, observed),
				awsCarrySSMHostFactIn("gen-1", cloud.SSMHostApplicationFactKind, "us-west-2", id, nil, observed),
				awsCarrySSMHostFactIn("gen-1", cloud.SSMHostPlatformFactKind, "us-west-2", id, nil, observed),
			)
		}
		gen1 = append(gen1,
			awsCarryResource("gen-1", "s3", "bucket-1", observed),
			awsCarryResource("gen-1", "s3", "bucket-2", observed),
		)
		p.planAndCommit("gen-1", gen1) // 6 east SSM + 6 west SSM + 2 S3 = 14 rows

		// Only us-east-1 throttled; us-west-2 SSM vanished silently (6 + 2 = 8 comparable prior vs 2 surviving).
		now := p.clock.Add(time.Minute)
		own := []facts.Envelope{
			awsCarryWarningIn(t, "gen-2", "ssm_host_inventory", "us-east-1", "throttled", now),
			awsCarryResource("gen-2", "s3", "bucket-1", now),
			awsCarryResource("gen-2", "s3", "bucket-2", now),
		}
		if err := p.commit("gen-2", own, nil); err != nil {
			t.Fatalf("commit gen-2 error = %v, want quiet guard refusal", err)
		}
		if p.generationExists("gen-2") {
			t.Fatal("gen-2 committed despite unthrottled us-west-2 SSM rows vanishing")
		}
	})

	t.Run("throttled account-global trustedadvisor stores fresh other services regardless of row region", func(t *testing.T) {
		p := openAWSCarryProof(t)
		var gen1 []facts.Envelope
		for i := range 4 {
			gen1 = append(gen1,
				awsCarryTrustedAdvisorFact("gen-1", cloud.TrustedAdvisorCheckFactKind, fmt.Sprintf("check-%d", i+1), nil, observed),
				awsCarryTrustedAdvisorFact("gen-1", cloud.TrustedAdvisorResourceFactKind, fmt.Sprintf("res-%d", i+1), "eu-west-1", observed),
			)
		}
		gen1 = append(gen1,
			awsCarryResource("gen-1", "s3", "bucket-1", observed),
			awsCarryResource("gen-1", "s3", "bucket-2", observed),
		)
		p.planAndCommit("gen-1", gen1) // 8 TA (null + eu-west-1 regions) + 2 S3 = 10 rows

		now := p.clock.Add(time.Minute)
		p.planAndCommit("gen-2", []facts.Envelope{
			awsCarryWarningIn(t, "gen-2", "trustedadvisor", awsCarryRegion, "throttled", now),
			awsCarryResource("gen-2", "s3", "bucket-1", now),
			awsCarryResource("gen-2", "s3", "bucket-2", now),
		})
		if got := p.generationStatus("gen-2"); got != "active" {
			t.Fatalf("gen-2 status = %q, want active", got)
		}
	})

	t.Run("non-carried prior count query uses scope_generation index", func(t *testing.T) {
		p := openAWSCarryProof(t)
		seedSSMHeavyBaseline(t, p, 2, 1, observed) // 4 SSM + 1 S3 (bucket-1) = 5 rows in gen-1
		seedCarryPlanVolume(t, p)
		// Seed 200 more us-east-1 SSM rows in gen-1 after seedCarryPlanVolume
		// (which multiplies gen-1's initial rows across 50 noise scopes and
		// adds 12,200 non-SSM rows to gen-1) so fact_records_scope_generation_idx
		// is chosen cleanly over both Seq Scan and the keyset index.
		ctx := context.Background()
		for _, statement := range []string{
			`INSERT INTO fact_records
			 SELECT (jsonb_populate_record(NULL::fact_records, to_jsonb(f)
			   || jsonb_build_object('fact_id', f.fact_id || '-ssm-' || n,
			        'stable_fact_key', 'aws_ssm_host_application:us-east-1:i-plan-' || n))).*
			 FROM fact_records f, generate_series(1, 200) n
			 WHERE f.scope_id = '` + awsCarryScopeID + `'
			   AND f.generation_id = 'gen-1'
			   AND f.stable_fact_key = 'aws_ssm_host_application:us-east-1:i-00000000000000001'`,
			`ANALYZE fact_records`,
		} {
			if _, err := p.database.ExecContext(ctx, statement); err != nil {
				t.Fatalf("seed non-carried plan volume: %v\n%s", err, statement)
			}
		}

		failed := []awscarry.NonCarriedSlice{{
			ServiceKind: awscarry.ServiceSSMHostInventory,
			Region:      awsCarryRegion,
			Regional:    true,
			FactKinds:   []string{cloud.SSMHostApplicationFactKind, cloud.SSMHostPlatformFactKind},
		}}

		counts, err := carry.CountNonCarriedPriorFacts(ctx, SQLDB{DB: p.database}, awsCarryScopeID, "gen-1", failed)
		if err != nil {
			t.Fatalf("CountNonCarriedPriorFacts() error = %v", err)
		}
		if counts.Excluded != 204 || counts.Warnings != 0 {
			t.Fatalf("CountNonCarriedPriorFacts() = %+v, want {Excluded:204 Warnings:0}", counts)
		}

		capture := &carryQueryCapture{}
		if _, err := carry.CountNonCarriedPriorFacts(ctx, capture, awsCarryScopeID, "gen-1", failed); !errors.Is(err, errCarryQueryCaptured) {
			t.Fatalf("CountNonCarriedPriorFacts(capture) error = %v, want capture sentinel", err)
		}

		tx, err := p.database.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin explain transaction: %v", err)
		}
		defer func() { _ = tx.Rollback() }()

		rows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+capture.query, capture.args...)
		if err != nil {
			t.Fatalf("explain CountNonCarriedPriorFactsQuery: %v", err)
		}
		defer func() { _ = rows.Close() }()
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("scan explain plan: %v", err)
			}
			lines = append(lines, line)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("iterate explain plan: %v", err)
		}
		plan := strings.Join(lines, "\n")
		t.Logf("CountNonCarriedPriorFactsQuery plan:\n%s", plan)

		if !strings.Contains(plan, "fact_records_scope_generation_idx") &&
			!strings.Contains(plan, "_scope_id_generation_id_fact_") {
			t.Fatalf("CountNonCarriedPriorFactsQuery plan does not use fact_records_scope_generation_idx:\n%s", plan)
		}
		for _, line := range strings.Split(plan, "\n") {
			if strings.Contains(line, "Seq Scan on fact_records ") || strings.Contains(line, "Seq Scan on fact_records_cloud_infra") ||
				(strings.Contains(line, "Seq Scan on fact_records_") && !strings.Contains(line, "rows=0 ") && !strings.Contains(line, "rows=0.00 ")) {
				t.Fatalf("CountNonCarriedPriorFactsQuery plan seq-scans fact_records:\n%s", plan)
			}
		}
		if strings.Contains(plan, "temp read") || strings.Contains(plan, "Storage: Disk") {
			t.Fatalf("CountNonCarriedPriorFactsQuery plan spills to disk:\n%s", plan)
		}
	})
}

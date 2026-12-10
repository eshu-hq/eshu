// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12471 disposable PostgreSQL proof of the AWS carry-forward age bound on the real claimed commit path with a 72h bound: chained failed claims at +30h and +60h carry the original rows, +90h expires the slice (no rows for that service, the aws_warning stays, other services unchanged, no marker), a further failed claim then reports no_source_rows and a successful read restores the rows; and an expired slice holding more than half of the prior generation's collector rows makes the #7926 successor guard refuse the successor so the prior stays active (the documented limit), while the same shape inside the bound stores
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestAWSCarryForwardExpiresSliceAfterBoundLive is proof P4. The baseline
// observes guardduty at T0; failed claims at T0+30h and T0+60h chain-carry
// the original rows (carried rows keep T0 as observed_at), and the claim at
// T0+90h finds the oldest row 90h old, past the 72h bound, so the slice
// expires instead of carrying.
func TestAWSCarryForwardExpiresSliceAfterBoundLive(t *testing.T) {
	p := openAWSCarryProof(t)
	t0 := awsCarryBaseline(p)
	steps := []struct {
		generation, class string
		offset            time.Duration
	}{
		{"gen-2", "throttled", 30 * time.Hour},
		{"gen-3", "network_timeout", 60 * time.Hour},
	}
	for _, step := range steps {
		p.setNow(t0.Add(step.offset))
		result := p.planAndCommit(step.generation, []facts.Envelope{
			awsCarryWarning(t, step.generation, "guardduty", step.class, p.now),
			awsCarryFinding(step.generation, "securityhub", "sh-1", "ACTIVE", p.now),
			awsCarryResource(step.generation, "s3", "bucket-1", p.now),
		})
		if len(result.Facts) != 2 {
			t.Fatalf("%s carried %d rows at +%s, want 2 inside the 72h bound", step.generation, len(result.Facts), step.offset)
		}
		if got := p.awsCarryServiceRows(step.generation, "guardduty"); got != 2 {
			t.Fatalf("%s holds %d guardduty rows, want the 2 carried", step.generation, got)
		}
	}
	if got := p.markerSource("gen-3"); got != "gen-2" {
		t.Fatalf("gen-3 marker source = %q, want the chained carry from gen-2", got)
	}

	// +90h: the oldest guardduty row is still the T0 observation.
	p.setNow(t0.Add(90 * time.Hour))
	expired := p.planAndCommit("gen-4", []facts.Envelope{
		awsCarryWarning(t, "gen-4", "guardduty", "throttled", p.now),
		awsCarryFinding("gen-4", "securityhub", "sh-1", "ACTIVE", p.now),
		awsCarryResource("gen-4", "s3", "bucket-1", p.now),
	})
	if len(expired.Facts) != 0 || expired.StateWriter != nil {
		t.Fatalf("gen-4 carried %d rows (writer armed %v), want an expired slice", len(expired.Facts), expired.StateWriter != nil)
	}
	if got := p.awsCarryServiceRows("gen-4", "guardduty"); got != 0 {
		t.Fatalf("gen-4 holds %d guardduty rows, want none after expiry", got)
	}
	gen4 := p.rows("gen-4")
	if _, ok := gen4["aws_warning/warn:guardduty:us-east-1"]; !ok {
		t.Fatal("gen-4 lost its aws_warning row; the warning must stay when a slice expires")
	}
	for _, key := range []string{"cloud_security_finding/securityhub:sh-1", "aws_resource/bucket-1"} {
		row, ok := gen4[key]
		if !ok || !row.ObservedAt.Equal(p.now) {
			t.Fatalf("gen-4 %s = %+v (present %v), want the unchanged own row", key, row, ok)
		}
	}
	if marker := p.marker("gen-4"); marker != "" {
		t.Fatalf("gen-4 marker = %s, want none for an expired slice", marker)
	}
	if got := p.carryCounter("eshu_dp_aws_carry_forward_slices_total", "expired"); got != 1 {
		t.Fatalf("slices_total{outcome=expired} = %d, want 1", got)
	}
	if got := p.carryCounter("eshu_dp_aws_carry_forward_facts_total", "expired"); got != 2 {
		t.Fatalf("facts_total{outcome=expired} = %d, want the 2 dropped rows", got)
	}
	retracts := p.reduceFindings("gen-4", []string{"guardduty", "securityhub"})
	if guardduty, called := retracts["guardduty"]; !called || len(guardduty) != 0 {
		t.Fatalf("guardduty retract active UIDs = %v (called %v), want the expired finding retracted", guardduty, called)
	}
	if len(retracts["securityhub"]) != 1 {
		t.Fatalf("securityhub active UIDs = %v, want unchanged", retracts["securityhub"])
	}

	// A further failed claim has no guardduty rows left to read.
	p.setNow(t0.Add(91 * time.Hour))
	again := p.planAndCommit("gen-5", []facts.Envelope{
		awsCarryWarning(t, "gen-5", "guardduty", "throttled", p.now),
		awsCarryFinding("gen-5", "securityhub", "sh-1", "ACTIVE", p.now),
		awsCarryResource("gen-5", "s3", "bucket-1", p.now),
	})
	if len(again.Facts) != 0 || p.marker("gen-5") != "" {
		t.Fatalf("gen-5 carried %d rows marker %q, want nothing", len(again.Facts), p.marker("gen-5"))
	}
	if got := p.carryCounter("eshu_dp_aws_carry_forward_slices_total", "no_source_rows"); got != 1 {
		t.Fatalf("slices_total{outcome=no_source_rows} = %d, want 1 after expiry", got)
	}
	if got := p.carryCounter("eshu_dp_aws_carry_forward_slices_total", "expired"); got != 1 {
		t.Fatalf("slices_total{outcome=expired} = %d, want it unchanged at 1", got)
	}

	// A successful read restores the service.
	p.setNow(t0.Add(92 * time.Hour))
	p.planAndCommit("gen-6", []facts.Envelope{
		awsCarryFinding("gen-6", "guardduty", "gd-1", "ACTIVE", p.now),
		awsCarryResource("gen-6", "guardduty", "detector-1", p.now),
		awsCarryFinding("gen-6", "securityhub", "sh-1", "ACTIVE", p.now),
		awsCarryResource("gen-6", "s3", "bucket-1", p.now),
	})
	if got := p.awsCarryServiceRows("gen-6", "guardduty"); got != 2 {
		t.Fatalf("gen-6 holds %d guardduty rows, want the 2 a successful read restores", got)
	}
	retracts = p.reduceFindings("gen-6", []string{"guardduty", "securityhub"})
	if len(retracts["guardduty"]) != 1 {
		t.Fatalf("gen-6 guardduty active UIDs = %v, want the restored finding", retracts["guardduty"])
	}
}

// TestAWSCarryForwardExpiredSliceCanTripSuccessorGuardLive is proof P5, the
// documented L7 limit. gen-1 holds 8 collector rows, 7 of them guardduty. A
// failed guardduty claim at +90h expires those 7 rows, so the successor holds
// 2 own rows (the warning and the s3 bucket); under half the prior's rows,
// the #7926 successor guard refuses it and gen-1 stays active. The same claim
// inside the bound carries the 7 rows and stores. Raising
// ESHU_AWS_CARRY_FORWARD_MAX_AGE is the supported way past the limit.
func TestAWSCarryForwardExpiredSliceCanTripSuccessorGuardLive(t *testing.T) {
	t.Run("expired slice over half the prior is refused", func(t *testing.T) {
		p := openAWSCarryProof(t)
		t0 := time.Date(2026, time.November, 30, 8, 0, 0, 0, time.UTC)
		if rows := awsCarryGuardDutyBaseline(p, 6, t0); rows != 8 {
			t.Fatalf("baseline rows = %d, want 8", rows)
		}
		p.setNow(t0.Add(90 * time.Hour))
		result := p.plan("gen-2", []facts.Envelope{
			awsCarryWarning(t, "gen-2", "guardduty", "throttled", p.now),
			awsCarryResource("gen-2", "s3", "bucket-1", p.now),
		})
		if len(result.Facts) != 0 || result.StateWriter != nil {
			t.Fatalf("plan carried %d rows, want the slice expired", len(result.Facts))
		}
		own := []facts.Envelope{
			awsCarryWarning(t, "gen-2", "guardduty", "throttled", p.now),
			awsCarryResource("gen-2", "s3", "bucket-1", p.now),
		}
		if err := p.commit("gen-2", own, result.StateWriter); err != nil {
			t.Fatalf("commit gen-2 error = %v, want a quiet guard refusal", err)
		}
		if p.generationExists("gen-2") {
			t.Fatal("gen-2 committed; the successor guard should have refused 2 rows over an 8-row prior")
		}
		if got := p.generationStatus("gen-1"); got != "active" {
			t.Fatalf("gen-1 status = %q, want it to stay active", got)
		}
		if rows := p.rows("gen-1"); len(rows) != 8 {
			t.Fatalf("gen-1 holds %d rows, want its 8 untouched", len(rows))
		}
		if rows := p.rows("gen-2"); len(rows) != 0 {
			t.Fatalf("gen-2 left %d fact rows after the refusal", len(rows))
		}
		if got := p.carryCounter("eshu_dp_aws_carry_forward_slices_total", "expired"); got != 1 {
			t.Fatalf("slices_total{outcome=expired} = %d, want 1", got)
		}
	})
	t.Run("same shape inside the bound carries and stores", func(t *testing.T) {
		p := openAWSCarryProof(t)
		t0 := time.Date(2026, time.November, 30, 8, 0, 0, 0, time.UTC)
		awsCarryGuardDutyBaseline(p, 6, t0)
		p.setNow(t0.Add(30 * time.Hour))
		result := p.planAndCommit("gen-2", []facts.Envelope{
			awsCarryWarning(t, "gen-2", "guardduty", "throttled", p.now),
			awsCarryResource("gen-2", "s3", "bucket-1", p.now),
		})
		if len(result.Facts) != 7 {
			t.Fatalf("plan carried %d rows, want the 7 guardduty rows", len(result.Facts))
		}
		if got := p.generationStatus("gen-2"); got != "active" {
			t.Fatalf("gen-2 status = %q, want it stored and active", got)
		}
		keys := make([]string, 0)
		for key := range p.rows("gen-2") {
			keys = append(keys, key)
		}
		if len(keys) != 9 || !slices.Contains(keys, "aws_resource/detector-1") {
			t.Fatalf("gen-2 rows = %v, want 9 including the carried detector", keys)
		}
	})
}

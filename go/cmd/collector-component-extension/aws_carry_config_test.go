// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost/awscarry"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/envelope"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// noEnv is a getenv with nothing set.
func noEnv(string) string { return "" }

func carryEnv(value string) func(string) string {
	return func(key string) string {
		if key == envAWSCarryForwardMaxAge {
			return value
		}
		return ""
	}
}

// TestAWSCarryMaxAgeDefaultsAndAcceptsTheValidRange is proof P7: unset is the
// 72h default and the inclusive 1h..720h range is accepted.
func TestAWSCarryMaxAgeDefaultsAndAcceptsTheValidRange(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw  string
		want time.Duration
	}{
		{raw: "", want: 72 * time.Hour},
		{raw: "   ", want: 72 * time.Hour},
		{raw: "1h", want: time.Hour},
		{raw: "60m", want: time.Hour},
		{raw: "36h30m", want: 36*time.Hour + 30*time.Minute},
		{raw: "168h", want: 168 * time.Hour},
		{raw: " 720h ", want: 720 * time.Hour},
	}
	for _, tc := range cases {
		got, err := awsCarryMaxAge(carryEnv(tc.raw))
		if err != nil || got != tc.want {
			t.Fatalf("awsCarryMaxAge(%q) = %v, %v; want %v", tc.raw, got, err, tc.want)
		}
	}
	if awscarry.DefaultMaxAge != 72*time.Hour {
		t.Fatalf("DefaultMaxAge = %v, want 72h", awscarry.DefaultMaxAge)
	}
}

// TestAWSCarryMaxAgeRejectsEveryOtherValueNamingTheVariable is proof P7: zero,
// negative, below 1h, above 720h, and garbage all fail startup, and the error
// names the variable. No value disables the bound.
func TestAWSCarryMaxAgeRejectsEveryOtherValueNamingTheVariable(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"0", "0s", "0h", "-1h", "-72h", "59m", "59m59s", "720h1s", "721h", "8760h", "garbage", "72", "72 hours", "off", "none", "false", "infinite"} {
		got, err := awsCarryMaxAge(carryEnv(raw))
		if err == nil {
			t.Fatalf("awsCarryMaxAge(%q) = %v, want a startup error", raw, got)
		}
		if !strings.Contains(err.Error(), envAWSCarryForwardMaxAge) {
			t.Fatalf("awsCarryMaxAge(%q) error %q does not name %s", raw, err, envAWSCarryForwardMaxAge)
		}
	}
}

// TestAWSCarryForwardReadsTheBoundForAWSOnly proves the variable is read by
// the aws kind alone: an invalid value fails an aws host at startup and is
// never looked at by any other kind, and an aws host builds a carrier from a
// valid or unset value.
func TestAWSCarryForwardReadsTheBoundForAWSOnly(t *testing.T) {
	t.Parallel()
	for _, kind := range []scope.CollectorKind{scope.CollectorVulnerabilityIntelligence, scope.CollectorKind("scorecard")} {
		got, err := awsCarryForward(kind, carryEnv("garbage"), &countingExecQueryer{}, "dev.eshu.collector-aws-cloud", nil, nil, nil)
		if err != nil || got != nil {
			t.Fatalf("awsCarryForward(%s, invalid bound) = (%v, %v), want (nil, nil): non-aws kinds ignore it", kind, got, err)
		}
	}
	for _, raw := range []string{"0", "-1h", "59m", "721h", "garbage"} {
		carrier, err := awsCarryForward(scope.CollectorAWS, carryEnv(raw), &countingExecQueryer{}, "dev.eshu.collector-aws-cloud", nil, nil, nil)
		if err == nil || carrier != nil || !strings.Contains(err.Error(), envAWSCarryForwardMaxAge) {
			t.Fatalf("awsCarryForward(aws, %q) = (%v, %v), want a startup error naming %s", raw, carrier, err, envAWSCarryForwardMaxAge)
		}
	}
	for raw, want := range map[string]time.Duration{"": 72 * time.Hour, "1h": time.Hour, "720h": 720 * time.Hour} {
		carrier, err := awsCarryForward(scope.CollectorAWS, carryEnv(raw), &countingExecQueryer{}, "dev.eshu.collector-aws-cloud", nil, nil, nil)
		if err != nil || carrier == nil {
			t.Fatalf("awsCarryForward(aws, %q) = (%v, %v), want a carrier", raw, carrier, err)
		}
		if carrier.MaxAge() != want {
			t.Fatalf("awsCarryForward(aws, %q) bound = %v, want %v", raw, carrier.MaxAge(), want)
		}
	}
}

// carrySourceQueryer answers the carry source read with one stored
// aws_resource row observed at observedAt for the guardduty/us-east-1 slice.
type carrySourceQueryer struct {
	countingExecQueryer
	observedAt time.Time
}

func (q *carrySourceQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return &carrySourceRows{observedAt: q.observedAt, remaining: 1}, nil
}

type carrySourceRows struct {
	observedAt time.Time
	remaining  int
}

func (r *carrySourceRows) Next() bool {
	if r.remaining == 0 {
		return false
	}
	r.remaining--
	return true
}

func (r *carrySourceRows) Scan(dest ...any) error {
	if len(dest) != 13 {
		return errors.New("carry source row scan expects 13 columns")
	}
	*dest[0].(*string) = "gen-prior"
	*dest[1].(*sql.NullInt64) = sql.NullInt64{Int64: 1, Valid: true}
	text := func(i int, value string) { *dest[i].(*sql.NullString) = sql.NullString{String: value, Valid: true} }
	text(2, "aws_resource")
	text(3, "guardduty-resource")
	text(4, "1.0.0")
	text(5, "reported")
	text(6, "aws")
	text(7, "guardduty-resource")
	text(8, "aws://resource")
	text(9, "guardduty-resource")
	*dest[10].(*sql.NullTime) = sql.NullTime{Time: r.observedAt, Valid: true}
	*dest[11].(*sql.NullBool) = sql.NullBool{Bool: false, Valid: true}
	text(12, `{"service_kind":"guardduty","region":"us-east-1"}`)
	return nil
}

func (*carrySourceRows) Err() error   { return nil }
func (*carrySourceRows) Close() error { return nil }

// guardDutyThrottledWarning is the claim's own transient loader failure for
// the slice the stored row belongs to.
func guardDutyThrottledWarning(t *testing.T) facts.Envelope {
	t.Helper()
	service, class := "guardduty", awsv1.ErrorClassThrottled
	payload, err := factschema.EncodeAWSWarning(awsv1.Warning{
		AccountID: "123456789012", Region: "us-east-1", ServiceKind: &service,
		WarningKind: awsv1.WarningKindLoaderFailed, ErrorClass: &class,
		Attributes: map[string]any{"operation": "Load", "resource": "region:us-east-1", "effect": "loader-failed"},
	})
	if err != nil {
		t.Fatalf("encode warning: %v", err)
	}
	return factenvelope.InternalFromSDKFact(sdkcollector.Fact{
		Kind: "aws_warning", SchemaVersion: "1.0.0", StableKey: "warn-guardduty",
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: time.Now().UTC(),
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: "warn-guardduty", URI: "aws://warn", RecordID: "guardduty"},
		Payload:   payload,
	}, factenvelope.InternalEnvelopeOptions{
		ComponentID: "dev.eshu.collector-aws-cloud", ScopeID: "aws:123456789012:core",
		GenerationID: "gen-new", CollectorKind: "aws", FencingToken: 7,
	})
}

// TestAWSCarryForwardUsesTheHostClockForTheAgeBound proves the production
// wiring hands the carrier the real host clock: the carrier awsCarryForward
// builds, over a store whose stored row is far older than the 72h bound,
// expires the slice and carries nothing, while a row observed an hour ago
// still carries. A zero or frozen clock would carry the old row.
func TestAWSCarryForwardUsesTheHostClockForTheAgeBound(t *testing.T) {
	t.Parallel()
	item := workflow.WorkItem{
		WorkItemID: "wi-1", ScopeID: "aws:123456789012:core", GenerationID: "gen-new",
		CollectorKind: scope.CollectorAWS, CurrentFencingToken: 7,
	}
	own := []facts.Envelope{guardDutyThrottledWarning(t)}
	for _, tc := range []struct {
		name       string
		observedAt time.Time
		wantFacts  int
	}{
		{name: "older than the bound expires", observedAt: time.Now().Add(-30 * 24 * time.Hour), wantFacts: 0},
		{name: "inside the bound carries", observedAt: time.Now().Add(-time.Hour), wantFacts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			carrier, err := awsCarryForward(scope.CollectorAWS, noEnv, &carrySourceQueryer{observedAt: tc.observedAt},
				"dev.eshu.collector-aws-cloud", nil, nil, nil)
			if err != nil || carrier == nil {
				t.Fatalf("awsCarryForward(aws) = (%v, %v), want a carrier", carrier, err)
			}
			result, err := carrier.Carry(context.Background(), item, own, nil)
			if err != nil {
				t.Fatalf("Carry() error = %v", err)
			}
			if len(result.Facts) != tc.wantFacts {
				t.Fatalf("Carry() carried %d facts, want %d", len(result.Facts), tc.wantFacts)
			}
		})
	}
}

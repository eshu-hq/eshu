// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
	"testing"
	"time"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestDecidePostureCutsReadsCollectorGolden pins the cut predicate to the AWS
// collector's golden aws_warning for a posture read cut at the claim deadline,
// and proves the same warning never carries a whole service.
func TestDecidePostureCutsReadsCollectorGolden(t *testing.T) {
	t.Parallel()
	envelope := goldenWarning(t, "aws_warning_loader_failed_posture_truncated.json")
	want := []Slice{{
		ServiceKind: "inspector2", Region: "us-east-1",
		ErrorClass: awsv1.ErrorClassNetworkTimeout, ErrorCode: "FINDINGS_CLAIM_BUDGET_TRUNCATED",
	}}
	if got := DecidePostureCuts(testScopeID, []facts.Envelope{envelope}, nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("DecidePostureCuts(golden) = %+v, want %+v", got, want)
	}
	if got, rejected := DecideSlices([]facts.Envelope{envelope}); len(got) != 0 || rejected != 0 {
		t.Fatalf("DecideSlices(golden) = %+v rejected=%d, want none", got, rejected)
	}
}

// sliceLog returns the "aws carry-forward slice decided" record for outcome.
func sliceLog(t *testing.T, buf *bytes.Buffer) map[string]any {
	t.Helper()
	var record map[string]any
	for _, line := range bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n")) {
		var candidate map[string]any
		if err := json.Unmarshal(line, &candidate); err != nil {
			t.Fatalf("decode log line %q: %v", line, err)
		}
		if candidate["msg"] == "aws carry-forward slice decided" {
			if record != nil {
				t.Fatalf("more than one slice decision logged: %s", buf.String())
			}
			record = candidate
		}
	}
	if record == nil {
		t.Fatalf("no slice decision logged in %q", buf.String())
	}
	return record
}

func postureInstruments(t *testing.T) (*sdkmetric.ManualReader, *telemetry.Instruments) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("posture-carry"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return reader, inst
}

// TestCarryPostureCutSignalsCountCarriedAndExpiredRows proves a mixed cut
// counts once as a carried slice, counts carried and expired rows apart, and
// logs both with the cut's effect.
func TestCarryPostureCutSignalsCountCarriedAndExpiredRows(t *testing.T) {
	t.Parallel()
	reader, inst := postureInstruments(t)
	var buf bytes.Buffer
	store := &fakeStore{source: Source{GenerationID: "gen-old", Facts: []StoredFact{
		priorPosture("i-a", expiryNow.Add(-time.Hour)),
		priorPosture("i-b", expiryNow.Add(-2*time.Hour)),
		priorPosture("i-stale", expiryNow.Add(-100*time.Hour)),
		priorPosture("i-own", expiryNow.Add(-time.Hour)),
	}}}
	own := []facts.Envelope{
		ownPosture("posture-i-own", "i-own", nil),
		postureWarning(t, "inspector2", postureRegion, awsv1.ErrorClassNetworkTimeout),
	}
	carrier := expiryCarrier(t, store, testMaxAge, inst, slog.New(slog.NewJSONHandler(&buf, nil)))
	if _, err := carrier.Carry(context.Background(), testItem(), own, nil); err != nil {
		t.Fatalf("Carry() error = %v", err)
	}
	if got := carryCounter(t, reader, "eshu_dp_aws_carry_forward_slices_total", OutcomeCarried); got != 1 {
		t.Fatalf("slices_total{carried} = %d, want 1", got)
	}
	if got := carryCounter(t, reader, "eshu_dp_aws_carry_forward_slices_total", OutcomeExpired); got != 0 {
		t.Fatalf("slices_total{expired} = %d, want 0 for a cut that carried rows", got)
	}
	if got := carryCounter(t, reader, "eshu_dp_aws_carry_forward_facts_total", OutcomeCarried); got != 2 {
		t.Fatalf("facts_total{carried} = %d, want 2", got)
	}
	if got := carryCounter(t, reader, "eshu_dp_aws_carry_forward_facts_total", OutcomeExpired); got != 1 {
		t.Fatalf("facts_total{expired} = %d, want 1", got)
	}
	count, sum, ok := carryHistogram(t, reader, OutcomeCarried, awsv1.ErrorClassNetworkTimeout)
	if !ok || count != 1 || sum != (2*time.Hour).Seconds() {
		t.Fatalf("age{carried} = count %d sum %v found %v, want one 7200 s observation", count, sum, ok)
	}
	count, sum, ok = carryHistogram(t, reader, OutcomeExpired, awsv1.ErrorClassNetworkTimeout)
	if !ok || count != 1 || sum != (100*time.Hour).Seconds() {
		t.Fatalf("age{expired} = count %d sum %v found %v, want one 360000 s observation", count, sum, ok)
	}
	record := sliceLog(t, &buf)
	for key, want := range map[string]any{
		"effect": cloud.AWSWarningEffectPostureTruncated, "outcome": OutcomeCarried,
		"service_kind": "inspector2", "region": postureRegion, "source_generation_id": "gen-old",
		"carried_fact_count": float64(2), "expired_fact_count": float64(1), "reemitted_fact_count": float64(1),
		"carried_age_seconds": (2 * time.Hour).Seconds(), "max_age_seconds": testMaxAge.Seconds(),
	} {
		if record[key] != want {
			t.Fatalf("slice log %s = %v, want %v (record %v)", key, record[key], want, record)
		}
	}
}

// TestCarryPostureCutSignalsOutcomes pins the outcome of every cut that
// carries nothing.
func TestCarryPostureCutSignalsOutcomes(t *testing.T) {
	t.Parallel()
	deny := func(string, string) (bool, error) { return false, nil }
	stale := priorPosture("i-stale", expiryNow.Add(-100*time.Hour))
	cases := map[string]struct {
		source Source
		own    []facts.Envelope
		admit  Admit
		want   string
	}{
		"no predecessor": {want: OutcomeNoPredecessor},
		"no rows":        {source: Source{GenerationID: "gen-old"}, want: OutcomeNoSourceRows},
		"expired":        {source: Source{GenerationID: "gen-old", Facts: []StoredFact{stale}}, want: OutcomeExpired},
		"every row re-emitted": {
			source: Source{GenerationID: "gen-old", Facts: []StoredFact{priorPosture("i-a", expiryNow)}},
			own:    []facts.Envelope{ownPosture("posture-fresh", "i-a", nil)},
			want:   OutcomeNoSourceRows,
		},
		"denied": {
			source: Source{GenerationID: "gen-old", Facts: []StoredFact{priorPosture("i-b", expiryNow)}},
			admit:  deny, want: OutcomeGrantDenied,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reader, inst := postureInstruments(t)
			var buf bytes.Buffer
			carrier := expiryCarrier(t, &fakeStore{source: tc.source}, testMaxAge, inst, slog.New(slog.NewJSONHandler(&buf, nil)))
			warning := postureWarning(t, "inspector2", postureRegion, awsv1.ErrorClassNetworkTimeout)
			own := append([]facts.Envelope{warning}, tc.own...)
			if _, err := carrier.Carry(context.Background(), testItem(), own, tc.admit); err != nil {
				t.Fatalf("Carry() error = %v", err)
			}
			if got := carryCounter(t, reader, "eshu_dp_aws_carry_forward_slices_total", tc.want); got != 1 {
				t.Fatalf("slices_total{%s} = %d, want 1", tc.want, got)
			}
			record := sliceLog(t, &buf)
			if record["outcome"] != tc.want || record["effect"] != cloud.AWSWarningEffectPostureTruncated {
				t.Fatalf("slice log = %v, want outcome %s with the cut effect", record, tc.want)
			}
		})
	}
}

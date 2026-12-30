// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type recordingFloat64Histogram struct {
	noop.Float64Histogram
	values []float64
}

func (r *recordingFloat64Histogram) Record(_ context.Context, value float64, _ ...metric.RecordOption) {
	r.values = append(r.values, value)
}

type recordingInt64Counter struct {
	noop.Int64Counter
	values []int64
}

func (r *recordingInt64Counter) Add(_ context.Context, value int64, _ ...metric.AddOption) {
	r.values = append(r.values, value)
}

// TestRecordLoadEmitsBranchAndGuardSignals pins the per-branch instruments
// and the guard WARN line: every branch records duration and rows, branches
// with payload bytes record them, guard rows add to the guard counter, and
// the WARN names the drifted kinds.
func TestRecordLoadEmitsBranchAndGuardSignals(t *testing.T) {
	t.Parallel()

	duration := &recordingFloat64Histogram{}
	rows := &recordingInt64Counter{}
	payload := &recordingHistogram{}
	guard := &recordingInt64Counter{}
	var logBuf bytes.Buffer
	env := Env{
		Instruments: &telemetry.Instruments{
			SupplyChainImpactActiveEvidenceBranchDuration: duration,
			SupplyChainImpactActiveEvidenceBranchRows:     rows,
			SupplyChainImpactActiveEvidencePayloadBytes:   payload,
			SupplyChainImpactActiveEvidenceGuardRows:      guard,
		},
		Logger: slog.New(slog.NewTextHandler(&logBuf, nil)),
	}
	stats := contractsupply.SupplyChainImpactActiveEvidenceLoadStats{
		Branches: []contractsupply.SupplyChainImpactActiveEvidenceBranchStat{
			{Branch: "payload_page", Rows: 3, Duration: 1500 * time.Millisecond, PayloadBytes: 42},
			{Branch: "identity", Rows: 1, Duration: 500 * time.Millisecond},
		},
		GuardRows:       2,
		GuardKinds:      []string{"file"},
		ResolvedFactIDs: 4,
	}
	recordLoad(context.Background(), env, contractsupply.SupplyChainImpactFactFilter{FileRepositoryIDs: []string{"repo-1"}}, stats)

	if len(duration.values) != 2 || duration.values[0] != 1.5 || duration.values[1] != 0.5 {
		t.Fatalf("branch durations = %v, want [1.5 0.5]", duration.values)
	}
	if len(rows.values) != 2 || rows.values[0] != 3 || rows.values[1] != 1 {
		t.Fatalf("branch rows = %v, want [3 1]", rows.values)
	}
	if len(payload.values) != 1 || payload.values[0] != 42 {
		t.Fatalf("payload bytes = %v, want [42] (zero-byte branch records nothing)", payload.values)
	}
	if len(guard.values) != 1 || guard.values[0] != 2 {
		t.Fatalf("guard rows = %v, want [2]", guard.values)
	}
	if !strings.Contains(logBuf.String(), "foreign-key guard returned rows") || !strings.Contains(logBuf.String(), "guard_rows=2") {
		t.Fatalf("guard WARN missing: %q", logBuf.String())
	}
}

// TestRecordLoadSkipsNilInstrumentsAndQuietGuard pins the nil-instrument
// branches: a load with no instruments and no guard rows records nothing
// and logs nothing, and a load whose individual instruments are nil skips
// only those signals.
func TestRecordLoadSkipsNilInstrumentsAndQuietGuard(t *testing.T) {
	t.Parallel()

	stats := contractsupply.SupplyChainImpactActiveEvidenceLoadStats{
		Branches: []contractsupply.SupplyChainImpactActiveEvidenceBranchStat{
			{Branch: "payload_page", Rows: 1, Duration: time.Second, PayloadBytes: 7},
		},
	}
	// No instruments at all, no guard rows: must not panic or log.
	recordLoad(context.Background(), Env{}, contractsupply.SupplyChainImpactFactFilter{}, stats)

	// Instruments present but every field nil, guard rows present: the WARN
	// still fires while each nil instrument is skipped.
	var logBuf bytes.Buffer
	env := Env{
		Instruments: &telemetry.Instruments{},
		Logger:      slog.New(slog.NewTextHandler(&logBuf, nil)),
	}
	guarded := stats
	guarded.GuardRows = 1
	recordLoad(context.Background(), env, contractsupply.SupplyChainImpactFactFilter{}, guarded)
	if !strings.Contains(logBuf.String(), "guard_rows=1") {
		t.Fatalf("guard WARN missing with nil instruments: %q", logBuf.String())
	}

	// Guard rows zero with a logger: no WARN.
	logBuf.Reset()
	recordLoad(context.Background(), env, contractsupply.SupplyChainImpactFactFilter{}, stats)
	if logBuf.Len() != 0 {
		t.Fatalf("quiet guard logged: %q", logBuf.String())
	}
}

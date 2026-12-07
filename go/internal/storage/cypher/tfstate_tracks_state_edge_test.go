// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	terraformstate "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/terraform"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

type stubBackendOwnershipResolver struct {
	answers map[string]struct {
		repoID     string
		backendUID string
		outcome    canonical.TerraformStateOwnershipOutcome
	}
}

func (s *stubBackendOwnershipResolver) ResolveOwningRepoID(
	_ context.Context, backendKind, locatorHash string,
) (string, canonical.TerraformStateOwnershipOutcome) {
	ans := s.answers[backendKind+":"+locatorHash]
	return ans.repoID, ans.outcome
}

func (s *stubBackendOwnershipResolver) ResolveOwningBackend(
	_ context.Context, backendKind, locatorHash string,
) (string, string, canonical.TerraformStateOwnershipOutcome) {
	ans := s.answers[backendKind+":"+locatorHash]
	return ans.repoID, ans.backendUID, ans.outcome
}

func TestTerraformStateTracksStateEdgeStatements(t *testing.T) {
	t.Parallel()

	resolver := &stubBackendOwnershipResolver{
		answers: map[string]struct {
			repoID     string
			backendUID string
			outcome    canonical.TerraformStateOwnershipOutcome
		}{
			"s3:hash-resolved": {
				repoID:     "repo-mono",
				backendUID: "backend-uid-prod",
				outcome:    canonical.TerraformStateOwnershipResolved,
			},
			"s3:hash-dup-backend": {
				repoID:     "repo-mono",
				backendUID: "", // fail closed on ambiguous duplicate backend blocks
				outcome:    canonical.TerraformStateOwnershipResolved,
			},
			"s3:hash-unowned": {
				outcome: canonical.TerraformStateOwnershipNoOwner,
			},
		},
	}

	writer := NewCanonicalNodeWriter(&recordingExecutor{}, 500, nil).
		WithTerraformStateOwnershipResolver(resolver)

	rows := writer.resolveTerraformStateOwnership(context.Background(), []canonical.TerraformStateResourceRow{
		{UID: "uid-root", BackendKind: "s3", ScopeLocatorHash: "hash-resolved"},
		{UID: "uid-ext-reg", BackendKind: "s3", ScopeLocatorHash: "hash-resolved", ConfigMatchNoCandidate: true},
		{UID: "uid-dup-backend", BackendKind: "s3", ScopeLocatorHash: "hash-dup-backend"},
		{UID: "uid-unowned", BackendKind: "s3", ScopeLocatorHash: "hash-unowned"},
		{UID: "uid-transient", BackendKind: "s3", ScopeLocatorHash: ""},
	})

	stmts := writer.terraformStateTracksStateEdgeStatements(canonical.CanonicalMaterialization{
		ScopeID:                 "state_snapshot:s3:hash-resolved",
		GenerationID:            "gen-1",
		TerraformStateResources: rows,
	})
	if len(stmts) != 1 {
		t.Fatalf("TRACKS_STATE statement count = %d, want 1", len(stmts))
	}
	stmt := stmts[0]
	if !strings.Contains(stmt.Cypher, "MATCH (b:TerraformBackend {uid: row.backend_uid})") ||
		!strings.Contains(stmt.Cypher, "MERGE (b)-[e:TRACKS_STATE]->(s)") {
		t.Fatalf("unexpected TRACKS_STATE write Cypher: %s", stmt.Cypher)
	}
	emitted := stmt.Parameters["rows"].([]map[string]any)
	if len(emitted) != 2 {
		t.Fatalf("TRACKS_STATE rows = %d, want 2 (root + external registry resource)", len(emitted))
	}
	for _, r := range emitted {
		if r["backend_uid"] != "backend-uid-prod" {
			t.Fatalf("backend_uid = %#v, want backend-uid-prod", r["backend_uid"])
		}
		if r["scope_id"] != "state_snapshot:s3:hash-resolved" || r["generation_id"] != "gen-1" {
			t.Fatalf("unexpected row metadata: %#v", r)
		}
	}
}

func TestTerraformStateTracksStateEdgeRetractStatements(t *testing.T) {
	t.Parallel()

	writer := NewCanonicalNodeWriter(&recordingExecutor{}, 500, nil)

	firstGen := canonical.CanonicalMaterialization{
		ScopeID:         "scope-1",
		GenerationID:    "gen-1",
		FirstGeneration: true,
		TerraformStateResources: []canonical.TerraformStateResourceRow{
			{UID: "uid-1", OwnershipOutcome: canonical.TerraformStateOwnershipResolved},
		},
	}
	if stmts := writer.terraformStateTracksStateEdgeRetractStatements(firstGen); len(stmts) != 0 {
		t.Fatalf("FirstGeneration TRACKS_STATE retract statements = %d, want 0", len(stmts))
	}

	deltaMat := canonical.CanonicalMaterialization{
		ScopeID:         "scope-1",
		GenerationID:    "gen-2",
		FirstGeneration: false,
		DeltaProjection: true,
		TerraformStateResources: []canonical.TerraformStateResourceRow{
			{UID: "uid-resolved", OwnershipOutcome: canonical.TerraformStateOwnershipResolved},
			{UID: "uid-no-owner", OwnershipOutcome: canonical.TerraformStateOwnershipNoOwner},
			{UID: "uid-ambig-owner", OwnershipOutcome: canonical.TerraformStateOwnershipAmbiguousOwner},
			{UID: "uid-transient", OwnershipOutcome: canonical.TerraformStateOwnershipTransientFailure},
		},
	}
	stmts := writer.terraformStateTracksStateEdgeRetractStatements(deltaMat)
	if len(stmts) != 1 {
		t.Fatalf("DeltaProjection TRACKS_STATE retract statements = %d, want 1", len(stmts))
	}
	stmt := stmts[0]
	if !stmt.Drain || stmt.DrainVar != "" {
		t.Fatalf("retract flags = (Drain=%v, DrainVar=%q), want (true, \"\")", stmt.Drain, stmt.DrainVar)
	}
	parts := terraformstate.TerraformStateTracksStateEdgeRetractParts(deltaMat, 500)
	if len(parts) != 1 || !parts[0].IsRetract {
		t.Fatalf("retract parts = %#v, want 1 IsRetract part", parts)
	}
	if strings.Contains(stmt.Cypher, "COUNT {") || strings.Contains(stmt.Cypher, "DETACH DELETE") {
		t.Fatalf("forbidden Cypher construct in TRACKS_STATE retract: %s", stmt.Cypher)
	}
	if !strings.Contains(stmt.Cypher, "MATCH (s:TerraformStateResource)\nWHERE s.uid IN $uids\nCALL {") {
		t.Fatalf("TRACKS_STATE retract must anchor uid index seek before CALL subquery:\n%s", stmt.Cypher)
	}
	uids := stmt.Parameters["uids"].([]string)
	if len(uids) != 3 {
		t.Fatalf("retract uids = %v, want 3 (excluding transient failure)", uids)
	}
}

type stubNarrowOwnershipResolver struct {
	answers map[string]struct {
		repoID  string
		outcome canonical.TerraformStateOwnershipOutcome
	}
}

func (s *stubNarrowOwnershipResolver) ResolveOwningRepoID(
	_ context.Context, backendKind, locatorHash string,
) (string, canonical.TerraformStateOwnershipOutcome) {
	ans := s.answers[backendKind+":"+locatorHash]
	return ans.repoID, ans.outcome
}

func collectTracksStateSkipLogs(t *testing.T, buf *logging.Buffer) []map[string]any {
	t.Helper()
	var matched []map[string]any
	trimmed := bytes.TrimSpace(buf.Bytes())
	if len(trimmed) == 0 {
		return nil
	}
	for _, line := range bytes.Split(trimmed, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Fatalf("unmarshal slog line %q: %v", string(line), err)
		}
		if entry["msg"] == "terraform state TRACKS_STATE edges skipped" {
			matched = append(matched, entry)
		}
	}
	return matched
}

func tracksStateSkipCounterByReason(rm metricdata.ResourceMetrics, metricName string) map[string]int64 {
	counts := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != metricName {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				if val, ok := dp.Attributes.Value(attribute.Key(telemetry.MetricDimensionReason)); ok {
					counts[val.AsString()] += dp.Value
				}
			}
		}
	}
	return counts
}

func TestCanonicalNodeWriterTracksStateSkipTelemetry(t *testing.T) {
	const metricName = "eshu_dp_canonical_terraform_tracks_state_skipped_total"

	newTestWriter := func(t *testing.T) (*CanonicalNodeWriter, *metric.ManualReader, *logging.Buffer) {
		t.Helper()
		logs := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
			return slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo})
		})
		reader := metric.NewManualReader()
		provider := metric.NewMeterProvider(metric.WithReader(reader))
		t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
		instruments, err := telemetry.NewInstruments(provider.Meter("test"))
		if err != nil {
			t.Fatalf("NewInstruments() error = %v", err)
		}
		return NewCanonicalNodeWriter(&recordingGroupExecutor{}, 500, instruments), reader, logs
	}

	collectRM := func(t *testing.T, reader *metric.ManualReader) metricdata.ResourceMetrics {
		t.Helper()
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("Collect() error = %v", err)
		}
		return rm
	}

	t.Run("all_rows_emit_zero_signal", func(t *testing.T) {
		writer, reader, logs := newTestWriter(t)
		writer.WithTerraformStateOwnershipResolver(&stubBackendOwnershipResolver{
			answers: map[string]struct {
				repoID     string
				backendUID string
				outcome    canonical.TerraformStateOwnershipOutcome
			}{
				"s3:hash-ok": {
					repoID:     "repo-mono",
					backendUID: "backend-uid-prod",
					outcome:    canonical.TerraformStateOwnershipResolved,
				},
			},
		})

		err := writer.Write(context.Background(), canonical.CanonicalMaterialization{
			ScopeID:         "state_snapshot:s3:hash-ok",
			GenerationID:    "gen-1",
			FirstGeneration: true,
			TerraformStateResources: []canonical.TerraformStateResourceRow{
				{UID: "uid-1", Address: "aws_s3_bucket.a", BackendKind: "s3", ScopeLocatorHash: "hash-ok"},
				{UID: "uid-2", Address: "aws_s3_bucket.b", BackendKind: "s3", ScopeLocatorHash: "hash-ok"},
			},
		})
		if err != nil {
			t.Fatalf("Write() error = %v", err)
		}

		rm := collectRM(t, reader)
		if got := tracksStateSkipCounterByReason(rm, metricName); len(got) != 0 {
			t.Fatalf("%s recorded points = %+v, want empty (zero signal)", metricName, got)
		}
		if skipLogs := collectTracksStateSkipLogs(t, logs); len(skipLogs) != 0 {
			t.Fatalf("skip logs = %+v, want 0", skipLogs)
		}
	})

	t.Run("no_resolver_wired", func(t *testing.T) {
		writer, reader, logs := newTestWriter(t)

		err := writer.Write(context.Background(), canonical.CanonicalMaterialization{
			ScopeID:         "state_snapshot:s3:hash-unwired",
			GenerationID:    "gen-1",
			FirstGeneration: true,
			TerraformStateResources: []canonical.TerraformStateResourceRow{
				{UID: "uid-1", Address: "aws_s3_bucket.a", BackendKind: "s3", ScopeLocatorHash: "hash-unwired"},
				{UID: "uid-2", Address: "aws_s3_bucket.b", BackendKind: "s3", ScopeLocatorHash: "hash-unwired"},
			},
		})
		if err != nil {
			t.Fatalf("Write() error = %v", err)
		}

		rm := collectRM(t, reader)
		if got := metricCounterValue(t, rm, metricName, telemetry.MetricDimensionReason, terraformstate.TracksStateSkipReasonResolverNotWired); got != 2 {
			t.Fatalf("%s{reason=resolver_not_wired} = %d, want 2", metricName, got)
		}
		skipLogs := collectTracksStateSkipLogs(t, logs)
		if len(skipLogs) != 1 {
			t.Fatalf("skip log count = %d, want 1 (%+v)", len(skipLogs), skipLogs)
		}
		if skipLogs[0]["level"] != "WARN" {
			t.Fatalf("log level = %v, want WARN", skipLogs[0]["level"])
		}
		if skipLogs[0]["skipped_total"] != float64(2) || skipLogs[0]["resolver_not_wired"] != float64(2) {
			t.Fatalf("unexpected log fields: %+v", skipLogs[0])
		}
	})

	t.Run("narrow_ownership_resolver_without_backend_extension", func(t *testing.T) {
		writer, reader, logs := newTestWriter(t)
		writer.WithTerraformStateOwnershipResolver(&stubNarrowOwnershipResolver{
			answers: map[string]struct {
				repoID  string
				outcome canonical.TerraformStateOwnershipOutcome
			}{
				"s3:hash-narrow": {
					repoID:  "repo-mono",
					outcome: canonical.TerraformStateOwnershipResolved,
				},
			},
		})

		err := writer.Write(context.Background(), canonical.CanonicalMaterialization{
			ScopeID:         "state_snapshot:s3:hash-narrow",
			GenerationID:    "gen-1",
			FirstGeneration: true,
			TerraformStateResources: []canonical.TerraformStateResourceRow{
				{UID: "uid-1", Address: "aws_s3_bucket.a", BackendKind: "s3", ScopeLocatorHash: "hash-narrow"},
			},
		})
		if err != nil {
			t.Fatalf("Write() error = %v", err)
		}

		rm := collectRM(t, reader)
		if got := metricCounterValue(t, rm, metricName, telemetry.MetricDimensionReason, terraformstate.TracksStateSkipReasonResolverNotWired); got != 1 {
			t.Fatalf("%s{reason=resolver_not_wired} = %d, want 1", metricName, got)
		}
		skipLogs := collectTracksStateSkipLogs(t, logs)
		if len(skipLogs) != 1 || skipLogs[0]["level"] != "WARN" {
			t.Fatalf("skip logs = %+v, want 1 WARN log", skipLogs)
		}
	})

	t.Run("wired_backend_resolver_all_drop_reasons_in_one_batch", func(t *testing.T) {
		writer, reader, logs := newTestWriter(t)
		writer.WithTerraformStateOwnershipResolver(&stubBackendOwnershipResolver{
			answers: map[string]struct {
				repoID     string
				backendUID string
				outcome    canonical.TerraformStateOwnershipOutcome
			}{
				"s3:hash-ok": {
					repoID:     "repo-mono",
					backendUID: "backend-uid-1",
					outcome:    canonical.TerraformStateOwnershipResolved,
				},
				"s3:hash-dup-backend": {
					repoID:     "repo-mono",
					backendUID: "",
					outcome:    canonical.TerraformStateOwnershipResolved,
				},
				"s3:hash-no-owner": {
					outcome: canonical.TerraformStateOwnershipNoOwner,
				},
				"s3:hash-ambiguous": {
					outcome: canonical.TerraformStateOwnershipAmbiguousOwner,
				},
				"s3:hash-transient": {
					outcome: canonical.TerraformStateOwnershipTransientFailure,
				},
				"s3:hash-empty-repo": {
					repoID:     "",
					backendUID: "backend-uid-2",
					outcome:    canonical.TerraformStateOwnershipResolved,
				},
			},
		})

		err := writer.Write(context.Background(), canonical.CanonicalMaterialization{
			ScopeID:         "state_snapshot:s3:hash-mixed",
			GenerationID:    "gen-2",
			FirstGeneration: true,
			TerraformStateResources: []canonical.TerraformStateResourceRow{
				{UID: "uid-ok", Address: "aws_s3_bucket.ok", BackendKind: "s3", ScopeLocatorHash: "hash-ok"},
				{UID: "uid-blank-uid", Address: "aws_s3_bucket.dup", BackendKind: "s3", ScopeLocatorHash: "hash-dup-backend"},
				{UID: "uid-no-owner", Address: "aws_s3_bucket.none", BackendKind: "s3", ScopeLocatorHash: "hash-no-owner"},
				{UID: "uid-ambig", Address: "aws_s3_bucket.ambig", BackendKind: "s3", ScopeLocatorHash: "hash-ambiguous"},
				{UID: "uid-blank-id-1", Address: "aws_s3_bucket.b1", BackendKind: "", ScopeLocatorHash: "hash-x"},
				{UID: "uid-blank-id-2", Address: "aws_s3_bucket.b2", BackendKind: "s3", ScopeLocatorHash: "", LocatorHash: ""},
				{UID: "uid-transient", Address: "aws_s3_bucket.tr", BackendKind: "s3", ScopeLocatorHash: "hash-transient"},
				{UID: "uid-unresolved", Address: "aws_s3_bucket.ur", BackendKind: "s3", ScopeLocatorHash: "hash-empty-repo"},
			},
		})
		if err != nil {
			t.Fatalf("Write() error = %v", err)
		}

		rm := collectRM(t, reader)
		wantCounts := map[string]int64{
			terraformstate.TracksStateSkipReasonBlankBackendUID:      1,
			terraformstate.TracksStateSkipReasonNoOwner:              1,
			terraformstate.TracksStateSkipReasonAmbiguousOwner:       1,
			terraformstate.TracksStateSkipReasonBlankBackendIdentity: 2,
			terraformstate.TracksStateSkipReasonTransientFailure:     1,
			terraformstate.TracksStateSkipReasonUnresolvedOwnership:  1,
		}
		if got := tracksStateSkipCounterByReason(rm, metricName); !reflect.DeepEqual(got, wantCounts) {
			t.Fatalf("%s counts = %+v, want %+v", metricName, got, wantCounts)
		}

		skipLogs := collectTracksStateSkipLogs(t, logs)
		if len(skipLogs) != 1 {
			t.Fatalf("skip log count = %d, want 1 bounded summary log per batch (%+v)", len(skipLogs), skipLogs)
		}
		entry := skipLogs[0]
		if entry["level"] != "WARN" {
			t.Fatalf("log level = %v, want WARN", entry["level"])
		}
		if entry["skipped_total"] != float64(7) || entry["resource_count"] != float64(8) {
			t.Fatalf("unexpected totals in log entry: %+v", entry)
		}
		if entry["blank_backend_uid"] != float64(1) ||
			entry["no_owner"] != float64(1) ||
			entry["ambiguous_owner"] != float64(1) ||
			entry["blank_backend_identity"] != float64(2) ||
			entry["transient_failure"] != float64(1) ||
			entry["unresolved_ownership"] != float64(1) {
			t.Fatalf("unexpected per-reason log fields: %+v", entry)
		}
	})

	t.Run("non_actionable_skips_log_at_info", func(t *testing.T) {
		writer, reader, logs := newTestWriter(t)
		writer.WithTerraformStateOwnershipResolver(&stubBackendOwnershipResolver{
			answers: map[string]struct {
				repoID     string
				backendUID string
				outcome    canonical.TerraformStateOwnershipOutcome
			}{
				"s3:hash-no-owner": {outcome: canonical.TerraformStateOwnershipNoOwner},
				"s3:hash-ambig":    {outcome: canonical.TerraformStateOwnershipAmbiguousOwner},
			},
		})

		err := writer.Write(context.Background(), canonical.CanonicalMaterialization{
			ScopeID:         "state_snapshot:s3:hash-expected",
			GenerationID:    "gen-1",
			FirstGeneration: true,
			TerraformStateResources: []canonical.TerraformStateResourceRow{
				{UID: "uid-1", Address: "aws_s3_bucket.a", BackendKind: "s3", ScopeLocatorHash: "hash-no-owner"},
				{UID: "uid-2", Address: "aws_s3_bucket.b", BackendKind: "s3", ScopeLocatorHash: "hash-ambig"},
				{UID: "uid-3", Address: "aws_s3_bucket.c", BackendKind: "", ScopeLocatorHash: ""},
			},
		})
		if err != nil {
			t.Fatalf("Write() error = %v", err)
		}

		rm := collectRM(t, reader)
		if got := metricCounterValue(t, rm, metricName, telemetry.MetricDimensionReason, terraformstate.TracksStateSkipReasonNoOwner); got != 1 {
			t.Fatalf("no_owner = %d, want 1", got)
		}
		if got := metricCounterValue(t, rm, metricName, telemetry.MetricDimensionReason, terraformstate.TracksStateSkipReasonAmbiguousOwner); got != 1 {
			t.Fatalf("ambiguous_owner = %d, want 1", got)
		}
		if got := metricCounterValue(t, rm, metricName, telemetry.MetricDimensionReason, terraformstate.TracksStateSkipReasonBlankBackendIdentity); got != 1 {
			t.Fatalf("blank_backend_identity = %d, want 1", got)
		}
		skipLogs := collectTracksStateSkipLogs(t, logs)
		if len(skipLogs) != 1 || skipLogs[0]["level"] != "INFO" {
			t.Fatalf("skip logs = %+v, want 1 INFO log", skipLogs)
		}
	})
}

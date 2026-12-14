// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	pgworkitem "github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// seqStore and seqWriter append every port call to one shared event log, so
// a test can assert the projector's read and write order.
type seqStore struct {
	events       *[]string
	rows         []pgworkitem.CurrentItem
	urls         []IncidentURL
	incidentsErr error
}

func (s seqStore) ListCurrent(context.Context, string, []pgworkitem.Key) ([]pgworkitem.CurrentItem, error) {
	*s.events = append(*s.events, "list_current")
	return s.rows, nil
}

func (s seqStore) ListByLinkFingerprints(context.Context, []string) ([]pgworkitem.CurrentItem, error) {
	*s.events = append(*s.events, "by_link")
	return s.rows, nil
}

func (s seqStore) ListActiveIncidentURLs(context.Context) ([]IncidentURL, error) {
	*s.events = append(*s.events, "incidents")
	if s.incidentsErr != nil {
		return nil, s.incidentsErr
	}
	return s.urls, nil
}

type seqWriter struct {
	events                *[]string
	claims                []string
	writes                []string
	releases              []string
	releaseCtxErrs        []error
	releaseCtxHasDeadline []bool
	claimed               ClaimResult
	released              int
	claimErr              error
	writeErr              error
	releaseErr            error
}

func (w *seqWriter) WriteWorkItemGraph(context.Context, Write) (WriteStats, error) {
	*w.events = append(*w.events, "graph")
	return WriteStats{}, nil
}

func (w *seqWriter) ClaimIncidentTracking(_ context.Context, _ []TrackingRow, claim string) (ClaimResult, error) {
	*w.events = append(*w.events, "claim")
	w.claims = append(w.claims, claim)
	if w.claimErr != nil {
		return ClaimResult{}, w.claimErr
	}
	return w.claimed, nil
}

func (w *seqWriter) WriteIncidentTracking(_ context.Context, _ []TrackingRow, claim string) (WriteStats, error) {
	*w.events = append(*w.events, "write")
	w.writes = append(w.writes, claim)
	if w.writeErr != nil {
		return WriteStats{}, w.writeErr
	}
	return WriteStats{TrackingReleased: w.released}, nil
}

func (w *seqWriter) ReleaseIncidentTracking(ctx context.Context, _ []TrackingRow, claim string) error {
	*w.events = append(*w.events, "release")
	w.releases = append(w.releases, claim)
	w.releaseCtxErrs = append(w.releaseCtxErrs, ctx.Err())
	_, hasDeadline := ctx.Deadline()
	w.releaseCtxHasDeadline = append(w.releaseCtxHasDeadline, hasDeadline)
	return w.releaseErr
}

func linkedRow() pgworkitem.CurrentItem {
	return row("s", "1", "PROJ-1", func(w *pgworkitem.WorkItem) {
		w.ExternalLinks = []pgworkitem.ExternalLink{{URLFingerprint: IncidentFingerprint(incidentURL)}}
	})
}

// TestTrackingClaimsBeforeTheIncidentRead pins the F1 order: both W and R
// claim before they read the active incidents, and write under that same
// claim; every attempt draws a fresh claim.
func TestTrackingClaimsBeforeTheIncidentRead(t *testing.T) {
	t.Parallel()
	var events []string
	store := seqStore{events: &events, rows: []pgworkitem.CurrentItem{linkedRow()}, urls: []IncidentURL{{ProviderIncidentID: "P1", URL: incidentURL}}}
	writer := &seqWriter{events: &events}
	p := &Projector{Rows: store, Incidents: store, Writer: writer}
	ctx := context.Background()

	if _, err := p.ProjectWorkItems(ctx, pgworkitem.Write{ScopeID: "s", GenerationID: "g1", Items: []pgworkitem.WorkItem{linkedRow().WorkItem}}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"list_current", "graph", "claim", "incidents", "write"}; !slices.Equal(events, want) {
		t.Fatalf("W order = %v, want %v", events, want)
	}
	events = events[:0]
	if err := p.ReconcileIncidentTracking(ctx, "pd", "pg1", []facts.Envelope{incidentRecord("P1", incidentURL)}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"by_link", "claim", "incidents", "write"}; !slices.Equal(events, want) {
		t.Fatalf("R order = %v, want %v", events, want)
	}
	if !slices.Equal(writer.claims, writer.writes) {
		t.Fatalf("claims %v and writes %v must pair one claim per attempt", writer.claims, writer.writes)
	}
	if writer.claims[0] == "" || writer.claims[0] == writer.claims[1] {
		t.Fatalf("claims = %v, want non-empty and distinct per attempt", writer.claims)
	}
}

// bridgeCounts collects eshu_dp_graph_bridge_writes_total by family|outcome.
func bridgeCounts(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	out := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_graph_bridge_writes_total" {
				continue
			}
			for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
				family, _ := point.Attributes.Value(telemetry.MetricDimensionOwnershipFamily)
				outcome, _ := point.Attributes.Value(telemetry.MetricDimensionOutcome)
				out[family.AsString()+"|"+outcome.AsString()] += point.Value
			}
		}
	}
	return out
}

// TestTrackingTelemetryUsesTheTrackingFamilyAndSplitsReasons proves W
// records TRACKED_BY under incident_work_item_tracking, not work_item_graph,
// and that rows the write did not apply are counted with their reason.
func TestTrackingTelemetryUsesTheTrackingFamilyAndSplitsReasons(t *testing.T) {
	for _, tc := range []struct {
		name       string
		claimed    ClaimResult
		released   int
		wantReason string
		wantField  string
	}{
		{"fence not winner or node absent", ClaimResult{Claimed: 0, Counted: true}, 0, "fence_rejection_reason=stale_fence", "tracking_not_claimed=1"},
		{"claim superseded", ClaimResult{Claimed: 1, Counted: true}, 0, "fence_rejection_reason=claim_superseded", "tracking_claim_superseded=1"},
		{"applied", ClaimResult{Claimed: 1, Counted: true}, 1, "fence_rejection_reason=none", "tracking_claim_superseded=0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
				return slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug})
			})
			reader := sdkmetric.NewManualReader()
			inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
			if err != nil {
				t.Fatal(err)
			}
			var events []string
			store := seqStore{events: &events, rows: []pgworkitem.CurrentItem{linkedRow()}, urls: []IncidentURL{{ProviderIncidentID: "P1", URL: incidentURL}}}
			p := &Projector{Rows: store, Incidents: store, Writer: &seqWriter{events: &events, claimed: tc.claimed, released: tc.released}, Instruments: inst}
			if _, err := p.ProjectWorkItems(context.Background(), pgworkitem.Write{ScopeID: "s", GenerationID: "g1", Items: []pgworkitem.WorkItem{linkedRow().WorkItem}}); err != nil {
				t.Fatal(err)
			}
			got := bridgeCounts(t, reader)
			if got[FamilyWorkItem+"|"+telemetry.SupplyChainGraphOutcomeEdgesDesired] != 0 {
				t.Fatalf("work_item_graph edges_desired = %d, want 0: TRACKED_BY belongs to the tracking family", got[FamilyWorkItem+"|edges_desired"])
			}
			if got[FamilyIncidentTracking+"|"+telemetry.SupplyChainGraphOutcomeEdgesDesired] != 1 {
				t.Fatalf("counts = %v, want one desired TRACKED_BY edge under %s", got, FamilyIncidentTracking)
			}
			wantRejected := int64(1)
			if tc.released == 1 {
				wantRejected = 0
			}
			if got[FamilyIncidentTracking+"|"+telemetry.SupplyChainGraphOutcomeFenceRejected] != wantRejected {
				t.Fatalf("counts = %v, want %d unapplied tracking rows", got, wantRejected)
			}
			var line string
			for _, l := range strings.Split(logs.String(), "\n") {
				if strings.Contains(l, "family="+FamilyIncidentTracking) {
					line = l
				}
			}
			if !strings.Contains(line, tc.wantReason) || !strings.Contains(line, tc.wantField) {
				t.Fatalf("tracking completion log = %q, want %q and %q", line, tc.wantReason, tc.wantField)
			}
		})
	}
}

func TestTrackingReleasesClaimWhenIncidentIndexOrWriteFails(t *testing.T) {
	t.Parallel()

	t.Run("incidentIndex error releases exact claim", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("postgres down")
		var events []string
		store := seqStore{events: &events, rows: []pgworkitem.CurrentItem{linkedRow()}, incidentsErr: sentinel}
		writer := &seqWriter{events: &events}
		p := &Projector{Rows: store, Incidents: store, Writer: writer}

		_, err := p.ProjectWorkItems(context.Background(), pgworkitem.Write{
			ScopeID: "s", GenerationID: "g1", Items: []pgworkitem.WorkItem{linkedRow().WorkItem},
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want wrapped %v", err, sentinel)
		}
		if want := []string{"list_current", "graph", "claim", "incidents", "release"}; !slices.Equal(events, want) {
			t.Fatalf("events = %v, want %v", events, want)
		}
		if len(writer.claims) != 1 || !slices.Equal(writer.releases, writer.claims) {
			t.Fatalf("releases = %v, want exact claim %v", writer.releases, writer.claims)
		}
	})

	t.Run("WriteIncidentTracking error releases exact claim", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("bolt timeout")
		var events []string
		store := seqStore{events: &events, rows: []pgworkitem.CurrentItem{linkedRow()}, urls: []IncidentURL{{ProviderIncidentID: "P1", URL: incidentURL}}}
		writer := &seqWriter{events: &events, writeErr: sentinel}
		p := &Projector{Rows: store, Incidents: store, Writer: writer}

		_, err := p.ProjectWorkItems(context.Background(), pgworkitem.Write{
			ScopeID: "s", GenerationID: "g1", Items: []pgworkitem.WorkItem{linkedRow().WorkItem},
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want wrapped %v", err, sentinel)
		}
		if want := []string{"list_current", "graph", "claim", "incidents", "write", "release"}; !slices.Equal(events, want) {
			t.Fatalf("events = %v, want %v", events, want)
		}
		if len(writer.claims) != 1 || !slices.Equal(writer.releases, writer.claims) {
			t.Fatalf("releases = %v, want exact claim %v", writer.releases, writer.claims)
		}
	})

	t.Run("ClaimIncidentTracking mid-batch error releases exact claim", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("bolt timeout on batch 2")
		var events []string
		store := seqStore{events: &events, rows: []pgworkitem.CurrentItem{linkedRow()}, urls: []IncidentURL{{ProviderIncidentID: "P1", URL: incidentURL}}}
		writer := &seqWriter{events: &events, claimErr: sentinel}
		p := &Projector{Rows: store, Incidents: store, Writer: writer}

		_, err := p.ProjectWorkItems(context.Background(), pgworkitem.Write{
			ScopeID: "s", GenerationID: "g1", Items: []pgworkitem.WorkItem{linkedRow().WorkItem},
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want wrapped %v", err, sentinel)
		}
		if want := []string{"list_current", "graph", "claim", "release"}; !slices.Equal(events, want) {
			t.Fatalf("events = %v, want %v", events, want)
		}
		if len(writer.claims) != 1 || !slices.Equal(writer.releases, writer.claims) {
			t.Fatalf("releases = %v, want exact claim %v", writer.releases, writer.claims)
		}
	})

	t.Run("ClaimIncidentTracking error under cancelled context still releases exact claim", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var events []string
		store := seqStore{events: &events, rows: []pgworkitem.CurrentItem{linkedRow()}}
		writer := &seqWriter{events: &events, claimErr: context.Canceled}
		p := &Projector{Rows: store, Incidents: store, Writer: writer}

		_, err := p.ProjectWorkItems(ctx, pgworkitem.Write{
			ScopeID: "s", GenerationID: "g1", Items: []pgworkitem.WorkItem{linkedRow().WorkItem},
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want wrapped context.Canceled", err)
		}
		if len(writer.claims) != 1 || !slices.Equal(writer.releases, writer.claims) {
			t.Fatalf("releases = %v, want exact claim %v", writer.releases, writer.claims)
		}
		if len(writer.releaseCtxErrs) != 1 || writer.releaseCtxErrs[0] != nil {
			t.Fatalf("releaseCtxErrs = %v, want single nil error while executing under cancelled parent ctx", writer.releaseCtxErrs)
		}
		if len(writer.releaseCtxHasDeadline) != 1 || !writer.releaseCtxHasDeadline[0] {
			t.Fatal("release context must carry a bounded timeout")
		}
	})
}

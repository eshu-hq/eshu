// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
	pgsupply "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// stubResolver resolves by repository_id from a fixed table; any id it does
// not list is unresolved.
func stubResolver(table map[string]graphmodel.RepositoryResolution) graphmodel.RepositoryResolver {
	return func(repositoryID, _ string) graphmodel.RepositoryResolution {
		if res, ok := table[repositoryID]; ok {
			return res
		}
		return graphmodel.RepositoryResolution{Outcome: graphmodel.RepositoryUnresolved}
	}
}

// TestProjectScanningAlertsCanonicalizesRepository proves the projector
// stores a resolved alert and tombstone under the canonical id with the raw
// id kept on provider_repository_id and handed on as the superseded alias,
// keeps an unresolved or ambiguous alert raw without quarantine, counts each
// distinct identity once per outcome, and leaves every row unchanged when no
// resolver is wired.
func TestProjectScanningAlertsCanonicalizesRepository(t *testing.T) {
	const raw, amb, miss = "security-alert:github:o/api", "security-alert:github:o/lib", "security-alert:github:o/gone"
	resolve := stubResolver(map[string]graphmodel.RepositoryResolution{
		raw:              {RepositoryID: "repository:r_api", Outcome: graphmodel.RepositoryResolved},
		"repository:r_x": {RepositoryID: "repository:r_x", Outcome: graphmodel.RepositoryResolved},
		amb:              {Outcome: graphmodel.RepositoryAmbiguous},
	})
	code := func(id, repo string, tombstone bool) facts.Envelope {
		env := envelope(id, facts.SecurityAlertCodeScanningAlertFactKind, map[string]any{
			"repository_id": repo, "provider_alert_id": id, "provider": "github", "rule_id": "js/xss",
		})
		env.IsTombstone = tombstone
		return env
	}
	envelopes := []facts.Envelope{
		code("1", raw, false), code("2", raw, false), code("3", amb, false),
		code("4", miss, false), code("5", "repository:r_x", false), code("6", raw, true),
	}

	writer := &recordingWriter{}
	result, err := NewProjector(writer, nil).ProjectScanningAlerts(context.Background(), ScanningAlertsRequest{
		ScopeID: "scope-1", GenerationID: "gen-1", Envelopes: envelopes, ResolveRepository: resolve,
	})
	if err != nil {
		t.Fatalf("project: %v", err)
	}
	if len(result.Quarantined) != 0 {
		t.Fatalf("quarantined = %v, want none", result.Quarantined)
	}
	if got := *result.Repositories; got != (RepositoryResolutionCounts{Resolved: 2, Unresolved: 1, Ambiguous: 1}) {
		t.Fatalf("repository counts = %+v, want resolved=2 unresolved=1 ambiguous=1", got)
	}
	got := map[string]string{}
	for _, a := range writer.alerts[0].Alerts {
		got[a.AlertKey] = a.RepositoryID + "|" + a.ProviderRepositoryID + "|" + a.SupersededRepositoryID
	}
	for key, want := range map[string]string{
		"1": "repository:r_api|" + raw + "|" + raw,
		"2": "repository:r_api|" + raw + "|" + raw,
		"3": amb + "|" + amb + "|",
		"4": miss + "|" + miss + "|",
		"5": "repository:r_x||",
	} {
		if got[key] != want {
			t.Errorf("alert %s = %q, want %q", key, got[key], want)
		}
	}
	del := writer.alerts[0].Deletions[0]
	if del.RepositoryID != "repository:r_api" || del.SupersededRepositoryID != raw {
		t.Fatalf("tombstone = %+v, want canonical key with the raw alias", del)
	}

	writer = &recordingWriter{}
	result, err = NewProjector(writer, nil).ProjectScanningAlerts(context.Background(), ScanningAlertsRequest{
		ScopeID: "scope-1", GenerationID: "gen-1", Envelopes: envelopes[:1],
	})
	if err != nil {
		t.Fatalf("project without resolver: %v", err)
	}
	if a := writer.alerts[0].Alerts[0]; result.Repositories != nil || a.RepositoryID != raw || a.ProviderRepositoryID != "" || a.SupersededRepositoryID != "" {
		t.Fatalf("no-resolver row = %+v counts=%v, want the decoded row unchanged and no counts", a, result.Repositories)
	}
}

// TestRecordSignalsRepositoryResolution proves the completion log and span
// carry the scanning alert repository resolution counts and the superseded
// alias prunes, at WARN whenever an alert repository is unresolved or
// ambiguous, and that other read models carry no resolution keys.
func TestRecordSignalsRepositoryResolution(t *testing.T) {
	table := pgsupply.TableSecurityScanningAlerts
	write := pgsupply.WriteResult{Tables: map[string]pgsupply.TableResult{table: {Upserted: 3, Pruned: 2}}}
	for _, tc := range []struct {
		name      string
		repos     *RepositoryResolutionCounts
		wantLevel string
	}{
		{"all resolved", &RepositoryResolutionCounts{Resolved: 3}, "level=INFO"},
		{"unresolved", &RepositoryResolutionCounts{Resolved: 1, Unresolved: 1}, "level=WARN"},
		{"ambiguous", &RepositoryResolutionCounts{Resolved: 1, Ambiguous: 1}, "level=WARN"},
		{"no resolver", nil, "level=INFO"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buf := testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
				return slog.NewTextHandler(w, nil)
			})
			recorder := tracetest.NewSpanRecorder()
			ctx, span := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)).Tracer("test").Start(context.Background(), "projection")
			(&Projector{}).record(ctx, "scanning_alerts", "scope-1", "gen-1", []string{table},
				Result{WriteResult: write, Repositories: tc.repos}, 0)
			span.End()
			out := buf.String()
			attrs := map[string]any{}
			for _, kv := range recorder.Ended()[0].Attributes() {
				attrs[string(kv.Key)] = kv.Value.AsInterface()
			}
			if !strings.Contains(out, tc.wantLevel) || !strings.Contains(out, "pruned_count=2") {
				t.Fatalf("completion log = %q, want %s and pruned_count=2", out, tc.wantLevel)
			}
			if tc.repos == nil {
				if strings.Contains(out, "repositories_") || attrs["supply_chain.repositories_resolved"] != nil {
					t.Fatalf("log %q span %v, want no repository resolution keys", out, attrs)
				}
				return
			}
			for key, want := range map[string]int{
				"repositories_resolved": tc.repos.Resolved, "repositories_unresolved": tc.repos.Unresolved,
				"repositories_ambiguous": tc.repos.Ambiguous,
			} {
				if !strings.Contains(out, key+"="+itoa(want)) || attrs["supply_chain."+key] != int64(want) {
					t.Fatalf("%s: log %q span %v, want %d", key, out, attrs, want)
				}
			}
			if attrs["supply_chain.pruned"] != int64(2) {
				t.Fatalf("span supply_chain.pruned = %v, want 2", attrs["supply_chain.pruned"])
			}
		})
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

// TestRepositoryCanonicalizerFailsClosedOnMalformedResolution proves only a
// resolved outcome that names a canonical id rewrites a row: a resolved
// outcome with a blank id, or an ambiguous outcome that still names an id,
// keeps the raw repository_id.
func TestRepositoryCanonicalizerFailsClosedOnMalformedResolution(t *testing.T) {
	const raw = "security-alert:github:o/api"
	for _, res := range []graphmodel.RepositoryResolution{
		{Outcome: graphmodel.RepositoryResolved},
		{RepositoryID: "repository:r_api", Outcome: graphmodel.RepositoryAmbiguous},
	} {
		c := newRepositoryCanonicalizer(func(string, string) graphmodel.RepositoryResolution { return res })
		provider := ""
		repo, superseded := c.canonicalize(raw, "", &provider)
		if repo != raw || superseded != "" || provider != raw {
			t.Errorf("resolution %+v: got repo=%q superseded=%q provider=%q, want the raw id kept", res, repo, superseded, provider)
		}
	}
}

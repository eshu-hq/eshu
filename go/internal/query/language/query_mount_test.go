// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package language

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	// The capability registry the route's profile gate reads is filled by
	// this package's init functions; without it every request answers 501.
	_ "github.com/eshu-hq/eshu/go/internal/query/contract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// languageQueryMountBody is the canonical language-query request used by
// every mount test below: no repo_id, so the selector short-circuits and an
// unscoped caller reads unrestricted.
const languageQueryMountBody = `{"language":"go","entity_type":"function","query":"Foo"}`

// languageQueryMountGraphRows is the single graph row the 200 legs serve.
var languageQueryMountGraphRows = []map[string]any{
	{"entity_id": "mount-seam-e1", "name": "MountSeamFoo"},
}

// mountLanguageQueryOnly mounts the language-query seam under test and fails
// the test on mount error, so each test starts from a successfully mounted
// mux.
func mountLanguageQueryOnly(t *testing.T, deps LanguageQueryDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountLanguageQuery(mux, deps); err != nil {
		t.Fatalf("MountLanguageQuery() error = %v", err)
	}
	return mux
}

// serveLanguageQueryRequest serves one POST through mux, setting Accept only
// when accept is non-empty (empty accept exercises the plain wire shape).
func serveLanguageQueryRequest(t *testing.T, mux *http.ServeMux, path, body, accept string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// languageQueryMountInstruments builds the real metadata-rows instruments the
// parity legs carry so Instruments forwarding passes through construction.
func languageQueryMountInstruments(t *testing.T) *telemetry.Instruments {
	t.Helper()
	provider := sdkmetric.NewMeterProvider()
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	instruments, err := telemetry.NewInstruments(provider.Meter("language-query-mount-test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return instruments
}

// decodeLanguageQueryEnvelope decodes the envelope wire shape the route
// writes when the caller accepts it.
func decodeLanguageQueryEnvelope(t *testing.T, rec *httptest.ResponseRecorder) querycontract.ResponseEnvelope {
	t.Helper()
	var env querycontract.ResponseEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode envelope: %v; body = %s", err, rec.Body.String())
	}
	return env
}

// TestMountLanguageQueryRegistersOnlyLanguageQuery proves the seam mounts
// exactly one route: language-query serves 200 through it while a sibling
// code route stays unregistered (404) on the same mux.
func TestMountLanguageQueryRegistersOnlyLanguageQuery(t *testing.T) {
	t.Parallel()

	mux := mountLanguageQueryOnly(t, LanguageQueryDeps{
		Neo4j:   &testutil.MockLanguageQueryGraphReader{Rows: languageQueryMountGraphRows},
		Profile: querycontract.ProfileLocalAuthoritative,
	})

	rec := serveLanguageQueryRequest(t, mux, "/api/v0/code/language-query", languageQueryMountBody, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("language-query status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	for _, other := range []string{
		"/api/v0/code/search",
		"/api/v0/code/flow/pdg-summary",
	} {
		otherRec := serveLanguageQueryRequest(t, mux, other, languageQueryMountBody, "")
		if otherRec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404 (seam must not register it); body = %s", other, otherRec.Code, otherRec.Body.String())
		}
	}
}

// TestMountLanguageQueryNilMuxRegistersNothing proves a nil mux is a mount
// error, so callers cannot silently run with no route registered.
func TestMountLanguageQueryNilMuxRegistersNothing(t *testing.T) {
	t.Parallel()

	err := MountLanguageQuery(nil, LanguageQueryDeps{
		Neo4j:   &testutil.MockLanguageQueryGraphReader{Rows: languageQueryMountGraphRows},
		Profile: querycontract.ProfileLocalAuthoritative,
	})
	if err == nil {
		t.Fatal("MountLanguageQuery(nil, _) = nil, want a non-nil error")
	}
}

// TestMountLanguageQueryEmptyProfileServes200Not501 proves the seam passes an
// empty Profile through untouched: the handler's own profile normalization
// (Handler.profile in handler.go:119-124 via
// querycontract.NormalizeQueryProfile, gated to production's ceiling by
// maxTruthLevel's default arm) keeps the request serving 200 instead of
// answering 501, while the truth envelope echoes the normalized (empty)
// profile exactly as a direct Handler.Mount does. The mount MUST NOT default
// the profile itself; this test pins the core behavior the seam relies on,
// and the empty echo catches any future mount-side defaulting.
func TestMountLanguageQueryEmptyProfileServes200Not501(t *testing.T) {
	t.Parallel()

	mux := mountLanguageQueryOnly(t, LanguageQueryDeps{
		Neo4j: &testutil.MockLanguageQueryGraphReader{Rows: languageQueryMountGraphRows},
	})

	rec := serveLanguageQueryRequest(t, mux, "/api/v0/code/language-query", languageQueryMountBody, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty-profile status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	env := decodeLanguageQueryEnvelope(t, rec)
	if env.Truth == nil {
		t.Fatalf("truth = nil, want the language-query truth envelope; body = %s", rec.Body.String())
	}
	if env.Truth.Capability != languageQueryCapability {
		t.Fatalf("truth capability = %q, want %q", env.Truth.Capability, languageQueryCapability)
	}
	if env.Truth.Profile != "" {
		t.Fatalf("truth profile = %q, want empty (seam must not default the profile; core echoes the normalized profile)", env.Truth.Profile)
	}
}

// languageQueryParityCase is one byte-parity comparison between the seam
// mount and a direct Handler.Mount serving the same language-query request.
type languageQueryParityCase struct {
	name    string
	profile querycontract.QueryProfile
	body    string
	accept  string
	graph   func() querycontract.GraphQuery
	content func() querycontract.ContentStore
}

// TestMountLanguageQueryMatchesDirectMountByteParity proves the seam is a
// pure routing seam: for the 200 graph-backed path and the generic-failure
// 500 path the seam body is byte-identical to a direct Handler.Mount serving
// the same request. Both sides carry equivalent non-nil Instruments;
// Instruments only feeds a metric counter and never the response body, so
// byte parity does not itself prove Instruments forwarding — it proves the
// seam constructs with Instruments wired exactly as the direct handler.
func TestMountLanguageQueryMatchesDirectMountByteParity(t *testing.T) {
	t.Parallel()

	storeErr := errors.New("language-query parity probe: backend exploded")
	cases := []languageQueryParityCase{
		{
			name:   "success/envelope",
			body:   languageQueryMountBody,
			accept: querycontract.EnvelopeMIMEType,
			graph: func() querycontract.GraphQuery {
				return &testutil.MockLanguageQueryGraphReader{Rows: languageQueryMountGraphRows}
			},
		},
		{
			name:    "success/envelope/authoritative-profile",
			profile: querycontract.ProfileLocalAuthoritative,
			body:    languageQueryMountBody,
			accept:  querycontract.EnvelopeMIMEType,
			graph: func() querycontract.GraphQuery {
				return &testutil.MockLanguageQueryGraphReader{Rows: languageQueryMountGraphRows}
			},
		},
		{
			name: "success/plain",
			body: languageQueryMountBody,
			graph: func() querycontract.GraphQuery {
				return &testutil.MockLanguageQueryGraphReader{Rows: languageQueryMountGraphRows}
			},
		},
		{
			name:   "graph-error/envelope",
			body:   languageQueryMountBody,
			accept: querycontract.EnvelopeMIMEType,
			graph: func() querycontract.GraphQuery {
				return graph.FakeGraphReader{RunFn: func(context.Context, string, map[string]any) ([]map[string]any, error) {
					return nil, storeErr
				}}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var wantContent, gotContent querycontract.ContentStore
			if tc.content != nil {
				wantContent = tc.content()
				gotContent = tc.content()
			}

			wantMux := http.NewServeMux()
			(&Handler{
				Neo4j:       tc.graph(),
				Content:     wantContent,
				Profile:     tc.profile,
				Instruments: languageQueryMountInstruments(t),
			}).Mount(wantMux)
			want := serveLanguageQueryRequest(t, wantMux, "/api/v0/code/language-query", tc.body, tc.accept)

			gotMux := mountLanguageQueryOnly(t, LanguageQueryDeps{
				Neo4j:       tc.graph(),
				Content:     gotContent,
				Profile:     tc.profile,
				Instruments: languageQueryMountInstruments(t),
			})
			got := serveLanguageQueryRequest(t, gotMux, "/api/v0/code/language-query", tc.body, tc.accept)

			if want.Code != got.Code {
				t.Fatalf("status differs: direct = %d, seam = %d; seam body = %s", want.Code, got.Code, got.Body.String())
			}
			if want.Body.String() != got.Body.String() {
				t.Errorf("body differs:\n direct %s\n seam   %s", want.Body.String(), got.Body.String())
			}

			switch tc.name {
			case "success/envelope/authoritative-profile":
				if got.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", got.Code, got.Body.String())
				}
				env := decodeLanguageQueryEnvelope(t, got)
				if env.Truth == nil || env.Truth.Profile != tc.profile {
					t.Fatalf("truth profile = %#v, want the forwarded %q echoed (a seam hardcoding the zero profile would serve 200 with an empty echo)", env.Truth, tc.profile)
				}
			case "success/envelope", "success/plain":
				if got.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", got.Code, got.Body.String())
				}
				if !strings.Contains(got.Body.String(), "MountSeamFoo") {
					t.Errorf("body = %s, want the forwarded graph row's name", got.Body.String())
				}
			case "graph-error/envelope":
				if got.Code != http.StatusInternalServerError {
					t.Fatalf("status = %d, want 500; body = %s", got.Code, got.Body.String())
				}
				if !strings.Contains(got.Body.String(), languageQueryFailedMessage) {
					t.Errorf("body = %s, want the fixed %q message", got.Body.String(), languageQueryFailedMessage)
				}
				if strings.Contains(got.Body.String(), "parity probe") {
					t.Errorf("body = %s leaks the backend error text", got.Body.String())
				}
			}
		})
	}
}

// languageQueryContentProbe is a content store that records the
// content-only language-entity reads and answers one marker row, so the
// forwarding leg can tell a forwarded Content from a dropped one: a
// dropped Content never records a call and the handler answers the
// content-reader-required 500 instead of the marker row.
type languageQueryContentProbe struct {
	content.FakePortContentStore
	calls int
}

func (f *languageQueryContentProbe) markerRow() []querycontract.EntityContent {
	f.calls++
	return []querycontract.EntityContent{{
		EntityID:   "content-entity:mount-probe",
		EntityName: "MountProbeLocal",
		EntityType: "TerragruntLocal",
		Language:   "go",
	}}
}

func (f *languageQueryContentProbe) SearchEntitiesByLanguageAndType(
	context.Context, string, string, string, string, int,
) ([]querycontract.EntityContent, error) {
	return f.markerRow(), nil
}

func (f *languageQueryContentProbe) SearchEntitiesByLanguageAndTypeForAccess(
	context.Context, EntitySearch,
) ([]querycontract.EntityContent, error) {
	return f.markerRow(), nil
}

// TestMountLanguageQueryForwardsNeo4jAndContent pins the reader forwarding
// the byte-parity legs above cannot see on the success path alone: the 200
// body carries the forwarded graph row, and the content-only branch answers
// 200 with the forwarded content probe's marker row (a dropped Content
// records no probe call and answers the content-reader-required 500).
// Dropping either field from the seam's Handler construction changes both
// answers.
func TestMountLanguageQueryForwardsNeo4jAndContent(t *testing.T) {
	t.Parallel()

	t.Run("graph", func(t *testing.T) {
		t.Parallel()

		mux := mountLanguageQueryOnly(t, LanguageQueryDeps{
			Neo4j:   &testutil.MockLanguageQueryGraphReader{Rows: languageQueryMountGraphRows},
			Profile: querycontract.ProfileLocalAuthoritative,
		})

		rec := serveLanguageQueryRequest(t, mux, "/api/v0/code/language-query", languageQueryMountBody, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("graph-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "MountSeamFoo") {
			t.Fatalf("body = %s, want the forwarded graph row's name (Neo4j must reach the handler)", rec.Body.String())
		}
	})

	t.Run("content", func(t *testing.T) {
		t.Parallel()

		probe := &languageQueryContentProbe{}
		mux := mountLanguageQueryOnly(t, LanguageQueryDeps{
			Content: probe,
			Profile: querycontract.ProfileLocalAuthoritative,
		})

		rec := serveLanguageQueryRequest(t, mux, "/api/v0/code/language-query",
			`{"language":"go","entity_type":"terragrunt_local","query":"Foo"}`, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("content-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if probe.calls == 0 {
			t.Fatal("content probe recorded no read; Content did not reach the handler")
		}
		if !strings.Contains(rec.Body.String(), "MountProbeLocal") {
			t.Fatalf("body = %s, want the forwarded content store's marker row", rec.Body.String())
		}
	})
}

// TestMountLanguageQueryForwardsLogger proves Logger reaches the handler on
// the generic-failure log path: a graph error WriteGraphReadError does not
// recognize as a bounded graph-read sentinel takes the logQueryFailure
// branch, and the buffer-backed logger records the unmodified failure cause
// while the response body stays the fixed static message.
func TestMountLanguageQueryForwardsLogger(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))

	mux := mountLanguageQueryOnly(t, LanguageQueryDeps{
		Neo4j: graph.FakeGraphReader{RunFn: func(context.Context, string, map[string]any) ([]map[string]any, error) {
			return nil, errors.New("language-query mount probe: backend exploded")
		}},
		Logger:  logger,
		Profile: querycontract.ProfileLocalAuthoritative,
	})

	rec := serveLanguageQueryRequest(t, mux, "/api/v0/code/language-query", languageQueryMountBody, "")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), languageQueryFailedMessage) {
		t.Fatalf("body = %s, want the fixed %q message", rec.Body.String(), languageQueryFailedMessage)
	}
	logged := buf.String()
	if !strings.Contains(logged, "language query failed") {
		t.Fatalf("operator log = %q, want the generic-failure record (Logger must reach the handler)", logged)
	}
	if !strings.Contains(logged, "mount probe") {
		t.Fatalf("operator log = %q, want the unmodified failure cause", logged)
	}
}

// TestMountLanguageQueryForwardsInstruments pins Instruments forwarding
// behaviorally: byte parity cannot see it (Instruments feeds only the
// metadata-rows counter, never the response body), so this leg serves a
// metadata-enriching graph request through the seam behind a manual
// metric reader and requires the counter to move. A seam that dropped
// Instruments would serve the same 200 body with a flat counter.
func TestMountLanguageQueryForwardsInstruments(t *testing.T) {
	t.Parallel()

	metricReader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(metricReader))
	t.Cleanup(func() { _ = meterProvider.Shutdown(context.Background()) })
	instruments, err := telemetry.NewInstruments(meterProvider.Meter("language-query-mount-test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	graphRows := anchoredGraphRows("Function", 2)
	mux := mountLanguageQueryOnly(t, LanguageQueryDeps{
		Neo4j:       &testutil.MockLanguageQueryGraphReader{Rows: graphRows},
		Content:     newAnchoredStore(graphRows, "Function"),
		Instruments: instruments,
	})

	rec := serveLanguageQueryRequest(t, mux, "/api/v0/code/language-query",
		`{"language":"php","entity_type":"function"}`, querycontract.EnvelopeMIMEType)
	if rec.Code != http.StatusOK {
		t.Fatalf("instruments-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	var collected metricdata.ResourceMetrics
	if err := metricReader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	var total int64
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != languageQueryMetadataRowsMetric {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s data = %T, want metricdata.Sum[int64]", m.Name, m.Data)
			}
			for _, dp := range sum.DataPoints {
				total += dp.Value
			}
		}
	}
	if total == 0 {
		t.Fatal("metadata-rows counter stayed at 0; Instruments did not reach the handler through the seam")
	}
}

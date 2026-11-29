// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/failure"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// statusFailureRoute is one converted status-route failure site plus the
// capability-matrix key its reader-fence envelope must name (#8227).
type statusFailureRoute struct {
	route      failure.Route
	capability string
}

// statusFailureRoutes lists every status read whose failure #7674 slice 9
// moved onto a fixed message. None of these routes opens its own handler span,
// so the harness reads the failure off the request span.
func statusFailureRoutes() []statusFailureRoute {
	statusRead := func(path, message string, build func(error) *StatusHandler) failure.Route {
		return failure.Route{
			Name: path, Path: path, Message: message,
			Handler: func(err error) failure.Mounter { return build(err) },
		}
	}
	readerFails := func(err error) *StatusHandler {
		return &StatusHandler{StatusReader: fakeStatusReader{err: err}, LiveActivity: &fakeLiveActivityReader{}}
	}
	return []statusFailureRoute{
		{
			route:      statusRead("/api/v0/status/pipeline", pipelineStatusReadFailedMessage, readerFails),
			capability: "operations.pipeline_status",
		},
		{
			route:      statusRead("/api/v0/status/collectors", collectorStatusReadFailedMessage, readerFails),
			capability: "operations.collector_status",
		},
		{
			route:      statusRead("/api/v0/collectors", collectorStatusReadFailedMessage, readerFails),
			capability: "operations.collector_status",
		},
		{
			route:      statusRead("/api/v0/status/ingesters/repository", ingesterStatusReadFailedMessage, readerFails),
			capability: "operations.ingester_status",
		},
		{
			route:      statusRead("/api/v0/ingesters/repository", ingesterStatusReadFailedMessage, readerFails),
			capability: "operations.ingester_status",
		},
		{
			route:      statusRead("/api/v0/status/index", indexStatusReadFailedMessage, readerFails),
			capability: "operations.index_status",
		},
		{
			route:      statusRead("/api/v0/index-status", indexStatusReadFailedMessage, readerFails),
			capability: "operations.index_status",
		},
		{
			route:      statusRead("/api/v0/status/hosted-readiness", hostedReadinessStatusReadFailedMessage, readerFails),
			capability: "operations.hosted_readiness_status",
		},
		{
			route:      statusRead("/api/v0/status/freshness-causality", freshnessCausalityStatusReadFailedMessage, readerFails),
			capability: "operations.freshness_causality_status",
		},
		{
			route:      statusRead("/api/v0/status/collector-readiness", collectorReadinessStatusReadFailedMessage, readerFails),
			capability: "operations.collector_readiness_status",
		},
		{
			route:      statusRead("/api/v0/collector-readiness", collectorReadinessStatusReadFailedMessage, readerFails),
			capability: "operations.collector_readiness_status",
		},
		{
			route:      statusRead("/api/v0/status/semantic-extraction", semanticExtractionStatusReadFailedMessage, readerFails),
			capability: semanticExtractionStatusCapability,
		},
		{
			route:      statusRead("/api/v0/status/operations", operationsStatusReadFailedMessage, readerFails),
			capability: operationsStatusCapability,
		},
		{
			route: statusRead("/api/v0/status/operations?limit=5", operationsLiveActivityReadFailedMessage,
				func(err error) *StatusHandler {
					return &StatusHandler{StatusReader: fakeStatusReader{}, LiveActivity: &fakeLiveActivityReader{err: err}}
				}),
			capability: operationsStatusCapability,
		},
		{
			route:      statusRead("/api/v0/status/governance", governanceStatusReadFailedMessage, readerFails),
			capability: hostedGovernanceStatusCapability,
		},
		{
			route: statusRead("/api/v0/status/governance?audit=1", governanceAuditSummaryReadFailedMessage,
				func(err error) *StatusHandler {
					return &StatusHandler{StatusReader: fakeStatusReader{}, GovernanceAudit: fakeGovernanceAuditSummaryReader{err: err}}
				}),
			capability: hostedGovernanceStatusCapability,
		},
		{
			route:      statusRead("/api/v0/status/answer-narration", answerNarrationStatusReadFailedMessage, readerFails),
			capability: answerNarrationStatusCapability,
		},
	}
}

// TestStatusRoutesAnswerFixedServerFailures is the #7674 slice 9 regression
// for the status read routes. Each answered 500 with the reader's error text
// (fmt.Sprintf("load status: %v", err)), answered a stale reader with that
// 500 instead of the retryable 503, and answered a client cancel as a server
// fault. The status snapshot reads through the guarded PostgreSQL reader, so a
// stale reader must answer 503 with Retry-After.
func TestStatusRoutesAnswerFixedServerFailures(t *testing.T) {
	routes := statusFailureRoutes()
	suite := failure.Suite{}
	for _, r := range routes {
		suite.Routes = append(suite.Routes, r.route)
	}
	failure.Run(t, suite)
	for _, r := range routes {
		assertFenceCapability(t, suite, r.route, r.capability)
	}
}

// TestScopedIndexStatusAnswersFixedServerFailures covers the scoped caller of
// GET /api/v0/status/index and GET /api/v0/index-status, whose only read is
// the granted-repository count in the graph. It answered 500 with the graph
// error text, and a graph outage or deadline also answered that 500.
func TestScopedIndexStatusAnswersFixedServerFailures(t *testing.T) {
	scope := func(ctx context.Context) context.Context {
		return ContextWithAuthContext(ctx, AuthContext{
			Mode: AuthModeScoped, TenantID: "t", WorkspaceID: "w",
			AllowedRepositoryIDs: []string{indexStatusRepoA},
		})
	}
	var routes []failure.Route
	for _, path := range indexStatusScopedPaths {
		routes = append(routes, failure.Route{
			Name: "scoped " + path, Path: path, Message: scopedRepositoryCountFailedMessage, Scope: scope,
			Handler: func(err error) failure.Mounter {
				return &StatusHandler{Neo4j: failingRunSingleGraph{err: err}}
			},
		})
	}
	suite := failure.Suite{Routes: routes}
	failure.Run(t, suite)

	for _, route := range routes {
		for _, tc := range []struct {
			name       string
			err        error
			wantStatus int
		}{
			{name: "graph unavailable", err: fmt.Errorf("%s: %w", failure.Canary, ErrGraphUnavailable), wantStatus: http.StatusServiceUnavailable},
			{name: "graph deadline", err: fmt.Errorf("%s: %w", failure.Canary, ErrGraphReadDeadline), wantStatus: http.StatusGatewayTimeout},
		} {
			rec, _ := failure.Serve(suite, route, route.Handler(tc.err), false)
			if rec.Code != tc.wantStatus {
				t.Errorf("%s / %s: status = %d, want %d; body = %s", route.Name, tc.name, rec.Code, tc.wantStatus, rec.Body.String())
			}
		}
		// A count that answers no row is a server fault with no error in
		// scope: it answers the same fixed message, never a 0.
		rec, _ := failure.Serve(suite, route, &StatusHandler{Neo4j: failingRunSingleGraph{}}, false)
		if rec.Code != http.StatusInternalServerError || failure.Message(rec.Body.Bytes()) != scopedRepositoryCountFailedMessage {
			t.Errorf("%s / no row: status = %d, body = %s; want 500 %q", route.Name, rec.Code, rec.Body.String(), scopedRepositoryCountFailedMessage)
		}
		assertFenceCapability(t, suite, route, "operations.index_status")
	}
}

// assertFenceCapability serves route with a stale-reader error and checks the
// envelope's capability field: it must equal capability, the route's
// capability-matrix key (#8227).
func assertFenceCapability(t *testing.T, suite failure.Suite, route failure.Route, capability string) {
	t.Helper()
	rec, _ := failure.Serve(suite, route, route.Handler(fmt.Errorf("%s: %w", failure.Canary, db.ErrReaderStale)), false)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("%s / fence capability: status = %d, want 503; body = %s", route.Name, rec.Code, rec.Body.String())
		return
	}
	var body struct {
		Error map[string]any `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Errorf("%s / fence capability: decode body: %v; body = %s", route.Name, err, rec.Body.String())
		return
	}
	if got := body.Error["capability"]; got != capability {
		t.Errorf("%s / fence capability: envelope capability = %v, want %q", route.Name, got, capability)
	}
}

// failingRunSingleGraph fails every RunSingle with err, or answers no row
// when err is nil.
type failingRunSingleGraph struct{ err error }

func (g failingRunSingleGraph) Run(context.Context, string, map[string]any) ([]map[string]any, error) {
	return nil, g.err
}

func (g failingRunSingleGraph) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, g.err
}

// TestUnscopedIndexStatusGraphCountFailureIsNotZero is the #8395 regression:
// the unscoped index-status graph count swallowed its error and answered 200
// with repository_count 0, indistinguishable from a healthy empty index. A
// failed count must surface the same way the scoped path of this route
// answers it: the shared retryable verdict for an outage or deadline, the
// fixed 500 otherwise, never a silent 0.
func TestUnscopedIndexStatusGraphCountFailureIsNotZero(t *testing.T) {
	t.Parallel()

	for _, path := range indexStatusScopedPaths {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			route := failure.Route{
				Name: "unscoped " + path, Path: path, Message: indexStatusRepositoryCountFailedMessage,
				Handler: func(err error) failure.Mounter {
					return &StatusHandler{StatusReader: fakeStatusReader{}, Neo4j: failingRunSingleGraph{err: err}}
				},
			}
			suite := failure.Suite{Routes: []failure.Route{route}}
			failure.Run(t, suite)

			for _, tc := range []struct {
				name       string
				err        error
				wantStatus int
			}{
				{name: "graph unavailable", err: fmt.Errorf("%s: %w", failure.Canary, ErrGraphUnavailable), wantStatus: http.StatusServiceUnavailable},
				{name: "graph deadline", err: fmt.Errorf("%s: %w", failure.Canary, ErrGraphReadDeadline), wantStatus: http.StatusGatewayTimeout},
			} {
				rec, _ := failure.Serve(suite, route, route.Handler(tc.err), false)
				if rec.Code != tc.wantStatus {
					t.Errorf("%s / %s: status = %d, want %d; body = %s", route.Name, tc.name, rec.Code, tc.wantStatus, rec.Body.String())
				}
			}
			// A count that answers no row is a server fault with the same
			// fixed message, never a silent 0.
			rec, _ := failure.Serve(suite, route, &StatusHandler{StatusReader: fakeStatusReader{}, Neo4j: failingRunSingleGraph{}}, false)
			if rec.Code != http.StatusInternalServerError || failure.Message(rec.Body.Bytes()) != indexStatusRepositoryCountFailedMessage {
				t.Errorf("%s / no row: status = %d, body = %s; want 500 %q", route.Name, rec.Code, rec.Body.String(), indexStatusRepositoryCountFailedMessage)
			}
			// A driverless production reader (local_lightweight wires a
			// Neo4jReader with no driver, #5761) fails its count the same
			// way, never a silent 0.
			rec, _ = failure.Serve(suite, route, &StatusHandler{StatusReader: fakeStatusReader{}, Neo4j: NewNeo4jReader(nil, "neo4j")}, false)
			if rec.Code != http.StatusInternalServerError || failure.Message(rec.Body.Bytes()) != indexStatusRepositoryCountFailedMessage {
				t.Errorf("%s / driverless: status = %d, body = %s; want 500 %q", route.Name, rec.Code, rec.Body.String(), indexStatusRepositoryCountFailedMessage)
			}
			assertFenceCapability(t, suite, route, "operations.index_status")
		})
	}
}

// TestPipelineStatusSnapshotTimeoutAnswersRetryable503 proves that when the
// status snapshot reader returns its wrapped timeout verdict
// (db.ErrReaderUnavailable + context.DeadlineExceeded), GET
// /api/v0/status/pipeline answers retryable HTTP 503 with Retry-After and
// capability operations.pipeline_status without leaking backend error text,
// while a non-deadline failure still answers HTTP 500 (#11824).
func TestPipelineStatusSnapshotTimeoutAnswersRetryable503(t *testing.T) {
	t.Parallel()

	route := failure.Route{
		Name: "/api/v0/status/pipeline", Path: "/api/v0/status/pipeline",
		Message: pipelineStatusReadFailedMessage,
		Handler: func(err error) failure.Mounter {
			return &StatusHandler{StatusReader: fakeStatusReader{err: err}}
		},
	}
	timeoutErr := errors.Join(db.ErrReaderUnavailable, context.DeadlineExceeded, errors.New("backend: "+failure.Canary))
	rec, _ := failure.Serve(failure.Suite{}, route, route.Handler(timeoutErr), false)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503; body = %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Retry-After"); got != strconv.Itoa(querycontract.BackendUnavailableRetryAfterSeconds) {
		t.Fatalf("Retry-After = %q, want %q", got, strconv.Itoa(querycontract.BackendUnavailableRetryAfterSeconds))
	}
	if strings.Contains(rec.Body.String(), failure.Canary) {
		t.Fatalf("503 body leaked backend error text: %s", rec.Body.String())
	}
	var body struct {
		Error map[string]any `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v; body = %s", err, rec.Body.String())
	}
	if body.Error["code"] != string(querycontract.ErrorCodeBackendUnavailable) || body.Error["capability"] != pipelineStatusCapability {
		t.Fatalf("error envelope = %#v, want code=%q capability=%q", body.Error, querycontract.ErrorCodeBackendUnavailable, pipelineStatusCapability)
	}

	plainErr := errors.New("backend: " + failure.Canary)
	rec500, _ := failure.Serve(failure.Suite{}, route, route.Handler(plainErr), false)
	if rec500.Code != http.StatusInternalServerError {
		t.Fatalf("non-deadline status = %d, want 500; body = %s", rec500.Code, rec500.Body.String())
	}
	if rec500.Header().Get("Retry-After") != "" {
		t.Fatalf("non-deadline 500 unexpectedly carried Retry-After=%q", rec500.Header().Get("Retry-After"))
	}
}

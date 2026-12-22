// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/cli/admin"
	"github.com/eshu-hq/eshu/go/internal/query"
	queryadmin "github.com/eshu-hq/eshu/go/internal/query/admin"
)

// bodyCall drives one CLI function with every input populated, so the
// request body it marshals carries every key the function can ever send.
type bodyCall struct {
	name string
	path string
	call func(c admin.Client) error
	// store checks what the production handler handed the store port after
	// the body round-tripped through it. Nil means the route is only checked
	// against the OpenAPI request schema (its handler needs wiring this test
	// does not build).
	store func(t *testing.T, s *recordingStore)
}

func bodyCalls() []bodyCall {
	return []bodyCall{
		{
			name: "ListWorkItems", path: "/api/v0/admin/work-items/query",
			call: func(c admin.Client) error {
				_, err := admin.ListWorkItems(c, admin.ListWorkItemsInput{
					Status: "failed", ScopeID: "scope-1", Stage: "projector", FailureClass: "timeout", Limit: 7,
				})
				return err
			},
			store: func(t *testing.T, s *recordingStore) {
				want := queryadmin.WorkItemFilter{
					Statuses: []string{"failed"}, ScopeID: "scope-1", Stage: "projector", FailureClass: "timeout", Limit: 8,
				}
				if !reflect.DeepEqual(s.workItems, want) {
					t.Fatalf("store received %+v, want %+v", s.workItems, want)
				}
			},
		},
		{
			name: "ListDecisions", path: "/api/v0/admin/decisions/query",
			call: func(c admin.Client) error {
				_, err := admin.ListDecisions(c, admin.ListDecisionsInput{RepositoryID: "repo-1", SourceRunID: "run-1", Limit: 9})
				return err
			},
			store: func(t *testing.T, s *recordingStore) {
				want := queryadmin.DecisionQueryFilter{RepositoryID: "repo-1", SourceRunID: "run-1", Limit: 10}
				if !reflect.DeepEqual(s.decisions, want) {
					t.Fatalf("store received %+v, want %+v", s.decisions, want)
				}
			},
		},
		{
			name: "Replay", path: "/api/v0/admin/replay",
			call: func(c admin.Client) error {
				_, err := admin.Replay(c, admin.ReplayInput{
					WorkItemID: "w-1", ScopeID: "scope-1", Stage: "reducer", FailureClass: "timeout",
					Reason: "dependency restored", IdempotencyKey: "key-1", Force: true, Limit: 5,
				})
				return err
			},
			store: func(t *testing.T, s *recordingStore) {
				f := s.replay
				if !reflect.DeepEqual(f.WorkItemIDs, []string{"w-1"}) || f.ScopeID != "scope-1" ||
					f.Stage != "reducer" || f.FailureClass != "timeout" || f.Limit != 5 ||
					!strings.Contains(f.OperatorNote, "dependency restored") || len(f.ExcludeFailureClasses) != 0 {
					t.Fatalf("store received %+v, want the replay selectors, reason, limit, and force", f)
				}
				if s.claimKey != "key-1" {
					t.Fatalf("idempotency key = %q, want key-1", s.claimKey)
				}
			},
		},
		{
			name: "DeadLetter", path: "/api/v0/admin/dead-letter",
			call: func(c admin.Client) error {
				_, err := admin.DeadLetter(c, admin.DeadLetterInput{
					WorkItemID: "w-1", ScopeID: "scope-1", Stage: "projector", FailureClass: "timeout",
					Note: "poison input", Limit: 3,
				})
				return err
			},
			store: func(t *testing.T, s *recordingStore) {
				want := queryadmin.DeadLetterFilter{
					WorkItemIDs: []string{"w-1"}, ScopeID: "scope-1", Stage: "projector", FailureClass: "timeout",
					OperatorNote: "poison input", Limit: 3,
				}
				if !reflect.DeepEqual(s.deadLetter, want) {
					t.Fatalf("store received %+v, want %+v", s.deadLetter, want)
				}
			},
		},
		{
			name: "Skip", path: "/api/v0/admin/skip",
			call: func(c admin.Client) error {
				_, err := admin.Skip(c, admin.SkipInput{RepositoryID: "repo-1", Note: "not needed"})
				return err
			},
			store: func(t *testing.T, s *recordingStore) {
				if s.skipRepo != "repo-1" || s.skipNote != "not needed" {
					t.Fatalf("store received repo=%q note=%q, want repo-1 and the note", s.skipRepo, s.skipNote)
				}
			},
		},
		{
			name: "Backfill", path: "/api/v0/admin/backfill",
			call: func(c admin.Client) error {
				_, err := admin.Backfill(c, admin.BackfillInput{ScopeID: "scope-1", GenerationID: "gen-1", Note: "recover"})
				return err
			},
			store: func(t *testing.T, s *recordingStore) {
				want := queryadmin.BackfillInput{ScopeID: "scope-1", GenerationID: "gen-1", OperatorNote: "recover"}
				if s.backfill != want {
					t.Fatalf("store received %+v, want %+v", s.backfill, want)
				}
			},
		},
		{
			name: "ListReplayEvents", path: "/api/v0/admin/replay-events/query",
			call: func(c admin.Client) error {
				_, err := admin.ListReplayEvents(c, 11)
				return err
			},
			store: func(t *testing.T, s *recordingStore) {
				if s.replayEvents.Limit != 12 {
					t.Fatalf("store received %+v, want limit 12", s.replayEvents)
				}
			},
		},
		{
			name: "Reindex", path: "/api/v0/admin/reindex",
			call: func(c admin.Client) error {
				_, err := admin.Reindex(c, admin.ReindexInput{Ingester: "repository", Scope: "workspace", Force: true})
				return err
			},
			store: func(t *testing.T, s *recordingStore) {
				if s.reindexIngester != "repository" {
					t.Fatalf("reindexer received %q, want repository", s.reindexIngester)
				}
			},
		},
		{
			name: "Reindex repository scope", path: "/api/v0/admin/reindex",
			call: func(c admin.Client) error {
				_, err := admin.Reindex(c, admin.ReindexInput{
					Ingester: "repository", Scope: "repository", Force: true, Repositories: []string{"payments"},
				})
				return err
			},
		},
		{
			name: "Retire", path: "/api/v0/admin/repository-retirements",
			call: func(c admin.Client) error {
				_, err := admin.Retire(c, admin.RetireInput{Repositories: []string{"payments"}, Reason: "decommissioned", IdempotencyKey: "k"})
				return err
			},
		},
		{
			name: "AcknowledgeCollectorFailure", path: "/api/v0/admin/collector-failures/acknowledge",
			call: func(c admin.Client) error {
				_, err := admin.AcknowledgeCollectorFailure(c, admin.AcknowledgeCollectorFailureInput{
					CollectorKind: "security_alert", InstanceID: "alerts", ScopeID: "org:x", Reason: "expected", IdempotencyKey: "k",
				})
				return err
			},
		},
		{
			name: "ListCollectorFailures", path: "/api/v0/admin/collector-failures/query",
			call: func(c admin.Client) error {
				_, err := admin.ListCollectorFailures(c, admin.ListCollectorFailuresInput{
					CollectorKind: "security_alert", InstanceID: "alerts", Limit: 25, Cursor: "scope-c",
				})
				return err
			},
		},
		{
			name: "PauseNVDBaseline", path: "/api/v0/admin/nvd-baseline/pause",
			call: func(c admin.Client) error {
				_, err := admin.PauseNVDBaseline(c, admin.NVDBaselineControlInput{
					BaselineRunID: "run-1", Reason: "soak pause", Actor: "oncall-alice",
				})
				return err
			},
		},
		{
			name: "ResumeNVDBaseline", path: "/api/v0/admin/nvd-baseline/resume",
			call: func(c admin.Client) error {
				_, err := admin.ResumeNVDBaseline(c, admin.NVDBaselineControlInput{
					BaselineRunID: "run-1", Reason: "recovered", Actor: "oncall-bob",
				})
				return err
			},
		},
	}
}

// TestCLIAdminBodiesMatchHandlerContract pins every CLI admin request body to
// the handler it targets. The handlers decode bodies leniently (unknown keys
// are dropped), so a misnamed CLI key does not fail loudly; it either 400s on
// a "required" check or, for list filters, silently widens the query (#11763).
//
// spec_keys checks each marshaled key against the route's OpenAPI request
// schema with every input populated. round_trip posts the body to the mounted
// production handler and asserts what the store port received.
func TestCLIAdminBodiesMatchHandlerContract(t *testing.T) {
	t.Parallel()

	var spec map[string]any
	if err := json.Unmarshal([]byte(query.OpenAPISpec()), &spec); err != nil {
		t.Fatalf("decode OpenAPISpec: %v", err)
	}

	for _, tc := range bodyCalls() {
		t.Run("spec_keys/"+tc.name, func(t *testing.T) {
			t.Parallel()
			rec := &capturingClient{}
			if err := tc.call(rec); err != nil {
				t.Fatalf("call error = %v", err)
			}
			if rec.path != tc.path {
				t.Fatalf("path = %q, want %q", rec.path, tc.path)
			}
			props := requestSchemaProperties(t, spec, tc.path)
			var unknown []string
			for key := range rec.body {
				if _, ok := props[key]; !ok {
					unknown = append(unknown, key)
				}
			}
			if len(unknown) > 0 {
				t.Fatalf("body keys %v are not request properties of %s in the OpenAPI spec", unknown, tc.path)
			}
		})
		if tc.store == nil {
			continue
		}
		t.Run("round_trip/"+tc.name, func(t *testing.T) {
			t.Parallel()
			store := &recordingStore{}
			mux := http.NewServeMux()
			(&queryadmin.Handler{Store: store, Reindexer: store}).Mount(mux)
			if err := tc.call(&muxClient{t: t, mux: mux}); err != nil {
				t.Fatalf("call through the mounted handler error = %v", err)
			}
			tc.store(t, store)
		})
	}
}

// requestSchemaProperties returns the property names of the route's POST
// request body schema.
func requestSchemaProperties(t *testing.T, spec map[string]any, path string) map[string]any {
	t.Helper()
	node := spec
	for _, key := range []string{"paths", path, "post", "requestBody", "content", "application/json", "schema"} {
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("OpenAPI spec has no %q while resolving the request schema of %s", key, path)
		}
		node = next
	}
	props, ok := node["properties"].(map[string]any)
	if !ok {
		t.Fatalf("request schema of %s has no properties", path)
	}
	return props
}

// capturingClient records the last POST body as a decoded JSON object.
type capturingClient struct {
	path string
	body map[string]any
}

func (c *capturingClient) Get(string, any) error { return nil }

func (c *capturingClient) Post(path string, body, _ any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	c.path = path
	c.body = map[string]any{}
	return json.Unmarshal(raw, &c.body)
}

// muxClient posts the marshaled body to the mounted admin handler and fails
// on any non-2xx answer, the way the real HTTP client does.
type muxClient struct {
	t   *testing.T
	mux *http.ServeMux
}

func (c *muxClient) Get(string, any) error { return nil }

func (c *muxClient) Post(path string, body, result any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c.mux.ServeHTTP(rec, req)
	if rec.Code < 200 || rec.Code > 299 {
		return fmt.Errorf("API error %d: %s", rec.Code, strings.TrimSpace(rec.Body.String()))
	}
	return json.Unmarshal(rec.Body.Bytes(), result)
}

// recordingStore records what the handler hands each store port. It embeds
// the Store interface so an unexpected port call fails loudly with a nil
// dereference instead of passing silently.
type recordingStore struct {
	queryadmin.Store

	workItems       queryadmin.WorkItemFilter
	decisions       queryadmin.DecisionQueryFilter
	replay          queryadmin.ReplayWorkItemFilter
	claimKey        string
	deadLetter      queryadmin.DeadLetterFilter
	skipRepo        string
	skipNote        string
	backfill        queryadmin.BackfillInput
	replayEvents    queryadmin.ReplayEventFilter
	reindexIngester string
}

func (s *recordingStore) ListWorkItems(_ context.Context, f queryadmin.WorkItemFilter) ([]queryadmin.WorkItem, error) {
	s.workItems = f
	return nil, nil
}

func (s *recordingStore) ListDecisions(_ context.Context, f queryadmin.DecisionQueryFilter) ([]queryadmin.DecisionRow, error) {
	s.decisions = f
	return nil, nil
}

func (s *recordingStore) ListReplayEvents(_ context.Context, f queryadmin.ReplayEventFilter) ([]queryadmin.ReplayEvent, error) {
	s.replayEvents = f
	return nil, nil
}

func (s *recordingStore) DeadLetterWorkItems(_ context.Context, f queryadmin.DeadLetterFilter) ([]queryadmin.WorkItem, error) {
	s.deadLetter = f
	return nil, nil
}

func (s *recordingStore) SkipRepositoryWorkItems(_ context.Context, repoID, note string) ([]queryadmin.WorkItem, error) {
	s.skipRepo, s.skipNote = repoID, note
	return nil, nil
}

func (s *recordingStore) RequestBackfill(_ context.Context, in queryadmin.BackfillInput) (*queryadmin.BackfillRequest, error) {
	s.backfill = in
	return &queryadmin.BackfillRequest{BackfillRequestID: "bf-1"}, nil
}

func (s *recordingStore) ReplayFailedWorkItems(_ context.Context, f queryadmin.ReplayWorkItemFilter) ([]queryadmin.WorkItem, error) {
	s.replay = f
	return nil, nil
}

func (s *recordingStore) SupersededReplayTargets(context.Context, queryadmin.UnsafeReplayTargetFilter) ([]queryadmin.SupersededReplayTarget, error) {
	return nil, nil
}

func (s *recordingStore) UnsafeReplayTargets(context.Context, queryadmin.UnsafeReplayTargetFilter) ([]queryadmin.UnsafeReplayTarget, error) {
	return nil, nil
}

func (s *recordingStore) ClaimReplayIdempotency(_ context.Context, key, _ string, _ time.Time, _ time.Duration) (queryadmin.ReplayIdempotencyClaim, error) {
	s.claimKey = key
	return queryadmin.ReplayIdempotencyClaim{Claimed: true}, nil
}

func (s *recordingStore) CompleteReplayIdempotency(context.Context, string, time.Time, int, []string, time.Time) error {
	return nil
}

// RequestReindex records the ingester the workspace reindex route asked for.
func (s *recordingStore) RequestReindex(_ context.Context, ingester string) (time.Time, error) {
	s.reindexIngester = ingester
	return time.Unix(0, 0).UTC(), nil
}

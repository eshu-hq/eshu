// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const (
	failuresRoute = "/api/v0/admin/collector-failures/query"
	acksRoute     = "/api/v0/admin/collector-failures/acknowledgements/query"
	failuresBody  = `{"collector_kind":"security_alert","instance_id":"alerts","limit":2,"cursor":"scope-a"}`
	// acksBody is the documented acknowledgements-query shape. The
	// acknowledgements read is unpaginated, so unlike failuresBody it
	// carries no cursor: strict decoding (#11766) rejects it there.
	acksBody = `{"collector_kind":"security_alert","instance_id":"alerts","limit":2}`
)

// fakeTerminalFailureStore is a read-only terminal-failure store: it records
// the filters it was called with and answers with canned rows or errors.
type fakeTerminalFailureStore struct {
	page     TerminalFailureListPage
	records  []TerminalFailureAckRecord
	listErr  error
	acksErr  error
	gotList  TerminalFailureListFilter
	gotAcks  TerminalFailureAckListFilter
	listHits int
	acksHits int
}

func (f *fakeTerminalFailureStore) ListTerminalFailures(_ context.Context, filter TerminalFailureListFilter) (TerminalFailureListPage, error) {
	f.gotList = filter
	f.listHits++
	return f.page, f.listErr
}

func (f *fakeTerminalFailureStore) ListTerminalFailureAcks(_ context.Context, filter TerminalFailureAckListFilter) ([]TerminalFailureAckRecord, error) {
	f.gotAcks = filter
	f.acksHits++
	return f.records, f.acksErr
}

func serveFailures(t *testing.T, body string, store CollectorFailureStore, hook StoreErrorHandler, allow AdminGate) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, failuresRoute, strings.NewReader(body))
	rec := httptest.NewRecorder()
	ServeCollectorFailuresQueryGated(rec, req, store, hook, allow)
	return rec
}

func serveAcks(t *testing.T, body string, store TerminalFailureAckReader, hook StoreErrorHandler, allow AdminGate) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, acksRoute, strings.NewReader(body))
	rec := httptest.NewRecorder()
	ServeAcknowledgementsQueryGated(rec, req, store, hook, allow)
	return rec
}

func denyAll(*http.Request) bool { return false }

func TestTerminalFailureReadStorePortIsReadOnly(t *testing.T) {
	var full TerminalFailureReadStore = (*fakeTerminalFailureStore)(nil)
	var _ CollectorFailureStore = full
	var _ TerminalFailureAckReader = full
}

func TestServeCollectorFailuresQuerySuccessShape(t *testing.T) {
	at := time.Date(2026, 10, 24, 10, 0, 0, 0, time.UTC)
	store := &fakeTerminalFailureStore{page: TerminalFailureListPage{
		Items: []TerminalFailureListItem{
			{ScopeID: "scope-b", FailureClass: "rate_limited", FailureOperation: "list_org_alerts", FailedAt: at, WorkItemID: "work-b"},
			{
				ScopeID: "scope-c", FailureClass: "auth_denied", FailureOperation: "list_org_alerts", FailedAt: at, WorkItemID: "work-c",
				Acknowledged: true, AcknowledgedAt: at.Add(time.Minute),
			},
		},
		Truncated:  true,
		NextCursor: "scope-c",
	}}
	rec := serveFailures(t, failuresBody, store, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := store.gotList; got.CollectorKind != "security_alert" || got.InstanceID != "alerts" || got.Limit != 2 || got.Cursor != "scope-a" {
		t.Fatalf("store filter = %+v, want the request passed through", got)
	}
	const want = `{"count":2,"items":[` +
		`{"acknowledged":false,"failed_at":"2026-10-24T10:00:00Z","failure_class":"rate_limited","failure_operation":"list_org_alerts","scope_id":"scope-b","work_item_id":"work-b"},` +
		`{"acknowledged":true,"acknowledged_at":"2026-10-24T10:01:00Z","failed_at":"2026-10-24T10:00:00Z","failure_class":"auth_denied","failure_operation":"list_org_alerts","scope_id":"scope-c","work_item_id":"work-c"}` +
		`],"next_cursor":"scope-c","pagination":{"mode":"cursor","returned":2,"limit":2,"total_count":3,"total_count_accuracy":"lower_bound","total_pages":2,"current_page":0,"has_more":true,"next_args":{"cursor":"scope-c"}},"truncated":true}` + "\n"
	if rec.Body.String() != want {
		t.Fatalf("body = %s\nwant   %s", rec.Body.String(), want)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("content-type = %q", ct)
	}
}

func TestServeCollectorFailuresQueryOmitsNextCursorOnTheLastPage(t *testing.T) {
	rec := serveFailures(t, failuresBody, &fakeTerminalFailureStore{}, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "next_cursor") ||
		!strings.Contains(rec.Body.String(), `"truncated":false`) || !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("response = %d %s, want 200 with truncated false, no next_cursor, empty items array", rec.Code, rec.Body.String())
	}
}

func TestServeCollectorFailuresQueryTrimsAndRequiresInstance(t *testing.T) {
	store := &fakeTerminalFailureStore{}
	rec := serveFailures(t, `{"collector_kind":" security_alert ","instance_id":" alerts "}`, store, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if store.gotList.CollectorKind != "security_alert" || store.gotList.InstanceID != "alerts" {
		t.Fatalf("store filter = %+v, want trimmed kind and instance", store.gotList)
	}
	for _, body := range []string{`{"instance_id":"alerts"}`, `{"collector_kind":"security_alert"}`, `{"collector_kind":"  ","instance_id":"alerts"}`} {
		bad := &fakeTerminalFailureStore{}
		rec := serveFailures(t, body, bad, nil, nil)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "collector_kind and instance_id are required") || bad.listHits != 0 {
			t.Fatalf("body %s: got %d %s (store hits %d), want 400 and no store call", body, rec.Code, rec.Body.String(), bad.listHits)
		}
	}
}

func TestServeCollectorFailuresQueryGates(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		store    CollectorFailureStore
		allow    AdminGate
		wantCode int
	}{
		{"no gate is open", failuresBody, &fakeTerminalFailureStore{}, nil, http.StatusOK},
		{"gate allows", failuresBody, &fakeTerminalFailureStore{}, func(*http.Request) bool { return true }, http.StatusOK},
		{"gate denies", failuresBody, &fakeTerminalFailureStore{}, denyAll, http.StatusForbidden},
		// Core order: nil store 503, bad JSON 400, then 403, then field validation.
		{"nil store beats the gate", failuresBody, nil, denyAll, http.StatusServiceUnavailable},
		{"bad JSON beats the gate", `{`, &fakeTerminalFailureStore{}, denyAll, http.StatusBadRequest},
		{"gate beats field validation", `{"instance_id":"alerts"}`, &fakeTerminalFailureStore{}, denyAll, http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := serveFailures(t, tc.body, tc.store, nil, tc.allow)
			if rec.Code != tc.wantCode {
				t.Fatalf("code = %d, want %d: %s", rec.Code, tc.wantCode, rec.Body.String())
			}
			if tc.wantCode == http.StatusForbidden {
				if !strings.Contains(rec.Body.String(), "listing collector terminal failures requires an admin (all-scopes) token") {
					t.Fatalf("403 body = %s, want the core detail", rec.Body.String())
				}
				if f, ok := tc.store.(*fakeTerminalFailureStore); ok && f.listHits != 0 {
					t.Fatalf("a refused caller reached the store")
				}
			}
		})
	}
}

func TestServeCollectorFailuresQueryNilStoreText(t *testing.T) {
	rec := serveFailures(t, failuresBody, nil, nil, nil)
	body := decodeJSONBody(t, rec)
	if rec.Code != http.StatusServiceUnavailable || body["error"] != "Service Unavailable" ||
		body["detail"] != "collector terminal failure acknowledgement is not configured" {
		t.Fatalf("got %d %v, want core 503 text", rec.Code, body)
	}
}

func TestServeCollectorFailuresQueryStoreFaultLeaksNothing(t *testing.T) {
	store := &fakeTerminalFailureStore{listErr: errors.New("pq: connection refused at 10.0.0.7")}
	rec := serveFailures(t, failuresBody, store, nil, nil)
	body := decodeJSONBody(t, rec)
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "10.0.0.7") ||
		body["detail"] != "collector terminal failure query failed" {
		t.Fatalf("got %d %s, want 500 with only the fixed message", rec.Code, rec.Body.String())
	}
}

func TestServeCollectorFailuresQueryClientCancelIs499(t *testing.T) {
	store := &fakeTerminalFailureStore{listErr: context.Canceled}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodPost, failuresRoute, strings.NewReader(failuresBody)).WithContext(ctx)
	rec := httptest.NewRecorder()
	ServeCollectorFailuresQuery(rec, req, store, nil)
	if rec.Code != 499 || !strings.Contains(rec.Body.String(), "collector terminal failure query failed") {
		t.Fatalf("got %d %s, want 499 with the fixed message", rec.Code, rec.Body.String())
	}
	// A context.Canceled on a live request is a server fault, not a client cancel.
	live := serveFailures(t, failuresBody, &fakeTerminalFailureStore{listErr: context.Canceled}, nil, nil)
	if live.Code != http.StatusInternalServerError {
		t.Fatalf("live request cancel = %d, want 500", live.Code)
	}
}

func TestServeCollectorFailuresQueryStoreErrorHookRunsFirst(t *testing.T) {
	store := &fakeTerminalFailureStore{listErr: errors.New("boom")}
	var seen error
	hook := func(w http.ResponseWriter, _ *http.Request, err error) bool {
		seen = err
		w.WriteHeader(http.StatusTeapot)
		return true
	}
	rec := serveFailures(t, failuresBody, store, hook, nil)
	if rec.Code != http.StatusTeapot || seen == nil {
		t.Fatalf("got %d (hook saw %v), want the hook's verdict", rec.Code, seen)
	}
	declined := func(http.ResponseWriter, *http.Request, error) bool { return false }
	rec = serveFailures(t, failuresBody, store, declined, nil)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("declined hook: got %d, want fixed 500", rec.Code)
	}
}

func TestServeAcknowledgementsQueryReturnsTheReason(t *testing.T) {
	at := time.Date(2026, 10, 24, 10, 0, 0, 0, time.UTC)
	store := &fakeTerminalFailureStore{records: []TerminalFailureAckRecord{{
		CollectorKind: "security_alert", InstanceID: "alerts", ScopeID: "org:example", FailureClass: "auth_denied",
		FailureAt: at, WorkItemID: "work-1", Reason: "org left the program", ActorClass: "shared_token",
		CorrelationID: "corr-1", AcknowledgedAt: at.Add(time.Hour),
	}}}
	rec := serveAcks(t, `{"instance_id":"alerts","limit":5}`, store, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := store.gotAcks; got.InstanceID != "alerts" || got.Limit != 6 || got.CollectorKind != "" || got.ScopeID != "" {
		t.Fatalf("filter = %+v, want the request filter passed through", got)
	}
	const want = `{"acknowledgements":[{"acknowledged_at":"2026-10-24T11:00:00Z","actor_class":"shared_token",` +
		`"collector_kind":"security_alert","correlation_id":"corr-1","failed_at":"2026-10-24T10:00:00Z",` +
		`"failure_class":"auth_denied","instance_id":"alerts","reason":"org left the program",` +
		`"scope_id":"org:example","work_item_id":"work-1"}],"count":1,"limit":5,"next_offset":null,"offset":0,` +
		`"pagination":{"mode":"offset","returned":1,"limit":5,"total_count":1,"total_count_accuracy":"exact","total_pages":1,"current_page":1,"has_more":false},"truncated":false}` + "\n"
	if rec.Body.String() != want {
		t.Fatalf("body = %s\nwant   %s", rec.Body.String(), want)
	}
}

func TestServeAcknowledgementsQueryDoesNotTrimSelectors(t *testing.T) {
	// Core passes the selectors through untouched; the store trims them.
	store := &fakeTerminalFailureStore{}
	serveAcks(t, `{"collector_kind":" k ","instance_id":" i ","scope_id":" s "}`, store, nil, nil)
	if got := store.gotAcks; got.CollectorKind != " k " || got.InstanceID != " i " || got.ScopeID != " s " {
		t.Fatalf("filter = %+v, want untrimmed selectors", got)
	}
}

func TestServeAcknowledgementsQueryEmptyIsAnEmptyArray(t *testing.T) {
	rec := serveAcks(t, `{}`, &fakeTerminalFailureStore{}, nil, nil)
	const want = `{"acknowledgements":[],"count":0,"limit":100,"next_offset":null,"offset":0,"pagination":{"mode":"offset","returned":0,"limit":100,"total_count":0,"total_count_accuracy":"exact","total_pages":0,"current_page":1,"has_more":false},"truncated":false}` + "\n"
	if rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Fatalf("got %d %s, want %s", rec.Code, rec.Body.String(), want)
	}
}

func TestServeAcknowledgementsQueryGatesAndFailures(t *testing.T) {
	t.Run("gate denies", func(t *testing.T) {
		store := &fakeTerminalFailureStore{records: []TerminalFailureAckRecord{{Reason: "secret reason"}}}
		rec := serveAcks(t, `{}`, store, nil, denyAll)
		if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "secret reason") || store.acksHits != 0 ||
			!strings.Contains(rec.Body.String(), "reading collector terminal failure acknowledgements requires an admin (all-scopes) token") {
			t.Fatalf("got %d %s (hits %d), want 403 with the core detail and no store call", rec.Code, rec.Body.String(), store.acksHits)
		}
	})
	t.Run("nil store beats the gate", func(t *testing.T) {
		rec := serveAcks(t, `{}`, nil, nil, denyAll)
		body := decodeJSONBody(t, rec)
		if rec.Code != http.StatusServiceUnavailable || body["detail"] != "collector terminal failure acknowledgement is not configured" {
			t.Fatalf("got %d %v, want core 503 text", rec.Code, body)
		}
	})
	t.Run("bad JSON beats the gate", func(t *testing.T) {
		rec := serveAcks(t, `{`, &fakeTerminalFailureStore{}, nil, denyAll)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("got %d, want 400", rec.Code)
		}
	})
	t.Run("store fault leaks nothing", func(t *testing.T) {
		store := &fakeTerminalFailureStore{acksErr: errors.New("pq: boom at 10.0.0.7")}
		rec := serveAcks(t, `{}`, store, nil, nil)
		body := decodeJSONBody(t, rec)
		if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "10.0.0.7") ||
			body["detail"] != "collector terminal failure acknowledgement query failed" {
			t.Fatalf("got %d %s, want 500 with only the fixed message", rec.Code, rec.Body.String())
		}
	})
	t.Run("client cancel is 499", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		req := httptest.NewRequest(http.MethodPost, acksRoute, strings.NewReader(`{}`)).WithContext(ctx)
		rec := httptest.NewRecorder()
		ServeAcknowledgementsQuery(rec, req, &fakeTerminalFailureStore{acksErr: context.Canceled}, nil)
		if rec.Code != 499 {
			t.Fatalf("got %d, want 499", rec.Code)
		}
	})
	t.Run("hook runs first", func(t *testing.T) {
		hook := func(w http.ResponseWriter, _ *http.Request, _ error) bool {
			w.WriteHeader(http.StatusTeapot)
			return true
		}
		rec := serveAcks(t, `{}`, &fakeTerminalFailureStore{acksErr: errors.New("boom")}, hook, nil)
		if rec.Code != http.StatusTeapot {
			t.Fatalf("got %d, want the hook's verdict", rec.Code)
		}
	})
}

func TestMountTerminalFailureReadsRegisterRoutes(t *testing.T) {
	mux := http.NewServeMux()
	store := &fakeTerminalFailureStore{}
	MountCollectorFailuresQuery(mux, store, nil)
	MountAcknowledgementsQuery(mux, store, nil)
	for path, body := range map[string]string{failuresRoute: failuresBody, acksRoute: acksBody} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: got %d, want 200: %s", path, rec.Code, rec.Body.String())
		}
	}
	get := httptest.NewRequest(http.MethodGet, failuresRoute, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, get)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: got %d, want 405", rec.Code)
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// serveKeyed posts route's body with the given Idempotency-Key header
// values; no values sends no header.
func serveKeyed(t *testing.T, h *Handler, route finalizeRoute, body string, keys ...string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodPost, route.path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for _, key := range keys {
		req.Header.Add(idempotencyKeyHeader, key)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// assertReasons fails unless the audit log holds exactly want, in order.
func assertReasons(t *testing.T, a *recordingAudit, want ...string) {
	t.Helper()
	if len(want) == 0 {
		want = nil
	}
	if !slices.Equal(a.reasons, want) {
		t.Fatalf("audit reasons = %v, want %v", a.reasons, want)
	}
}

// assertErrorDetail fails unless rec answers status with detail.
func assertErrorDetail(t *testing.T, rec *httptest.ResponseRecorder, status int, detail string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d; body = %s", rec.Code, status, rec.Body.String())
	}
	if got := decodeFinalizeBody(t, rec)["detail"]; got != detail {
		t.Fatalf("detail = %v, want %q", got, detail)
	}
}

// TestKeyedD7FirstAnswerThenDuplicateReplay proves a keyed D7 request runs
// its mutation once, records the outcome, and answers the first body plus
// idempotency_key and duplicate:false; a same-key retry answers the
// recorded outcome with duplicate:true without running the mutation again.
// Backfill and reindex rebuild the full first body; dead-letter and skip
// answer the recorded count and ids. The audit log holds the accepted event
// and then the idempotent-replay event (#11759).
func TestKeyedD7FirstAnswerThenDuplicateReplay(t *testing.T) {
	t.Parallel()
	for _, route := range keyedFinalizeRoutes() {
		t.Run(route.name, func(t *testing.T) {
			t.Parallel()
			ledger, auditLog := newFinalizeLedger(), &recordingAudit{}
			h := route.handler(ledger, auditLog)

			first := serveKeyed(t, h, route, route.body, "key-1")
			if first.Code != route.status() {
				t.Fatalf("first status = %d, want %d; body = %s", first.Code, route.status(), first.Body.String())
			}
			firstBody := decodeFinalizeBody(t, first)
			if firstBody["duplicate"] != false || firstBody["idempotency_key"] != "key-1" {
				t.Fatalf("first body = %v, want duplicate=false and idempotency_key=key-1", firstBody)
			}
			if ledger.mutations != 1 || !ledger.completed {
				t.Fatalf("mutations = %d, completed = %v; want 1 recorded execution", ledger.mutations, ledger.completed)
			}

			retry := serveKeyed(t, h, route, route.body, "key-1")
			if retry.Code != route.status() {
				t.Fatalf("retry status = %d, want %d; body = %s", retry.Code, route.status(), retry.Body.String())
			}
			retryBody := decodeFinalizeBody(t, retry)
			if retryBody["duplicate"] != true || retryBody["idempotency_key"] != "key-1" || ledger.mutations != 1 {
				t.Fatalf("retry body = %v, mutations = %d; want duplicate=true and no second execution", retryBody, ledger.mutations)
			}
			if route.countKey == "" {
				delete(firstBody, "duplicate")
				delete(retryBody, "duplicate")
				if !reflect.DeepEqual(firstBody, retryBody) {
					t.Fatalf("duplicate body %v does not rebuild the first body %v", retryBody, firstBody)
				}
			} else {
				ids, _ := retryBody["work_item_ids"].([]any)
				if retryBody["count"] != float64(1) || len(ids) != 1 || ids[0] != "wi-1" || retryBody["items"] != nil {
					t.Fatalf("duplicate body = %v, want count 1, work_item_ids [wi-1], and no items", retryBody)
				}
			}
			assertReasons(t, auditLog, route.acceptedReason, route.reasonPrefix+"_idempotent_replay")
		})
	}
}

// TestKeyedD7InProgressAndReusedKey proves the two refusals of a key that is
// already on the ledger: a key whose first request never finalized answers
// 409 in progress with no audit event and no execution, and a key recorded
// for a different request answers 409 key reuse with a deny event.
func TestKeyedD7InProgressAndReusedKey(t *testing.T) {
	t.Parallel()
	for _, route := range keyedFinalizeRoutes() {
		t.Run(route.name+"/in progress", func(t *testing.T) {
			t.Parallel()
			ledger, auditLog := newFinalizeLedger(), &recordingAudit{}
			ledger.finalizeErr = errors.New("ledger finalize failed")
			h := route.handler(ledger, auditLog)
			if first := serveKeyed(t, h, route, route.body, "key-1"); first.Code != http.StatusInternalServerError {
				t.Fatalf("first status = %d, want 500 from the failed finalize", first.Code)
			}
			retry := serveKeyed(t, h, route, route.body, "key-1")
			assertErrorDetail(t, retry, http.StatusConflict, idempotencyKeyInProgressMessage)
			if ledger.mutations != 1 {
				t.Fatalf("mutations = %d, want only the first execution", ledger.mutations)
			}
			assertReasons(t, auditLog)
		})
		t.Run(route.name+"/reused", func(t *testing.T) {
			t.Parallel()
			ledger, auditLog := newFinalizeLedger(), &recordingAudit{}
			ledger.claimed, ledger.completed, ledger.fingerprint = true, true, "a-different-request"
			rec := serveKeyed(t, route.handler(ledger, auditLog), route, route.body, "key-1")
			assertErrorDetail(t, rec, http.StatusConflict, idempotencyKeyReusedMessage)
			if ledger.mutations != 0 {
				t.Fatalf("mutations = %d, want 0", ledger.mutations)
			}
			assertReasons(t, auditLog, route.reasonPrefix+"_idempotency_key_reused")
		})
	}
}

// TestKeyedD7InvalidKeyIsRefusedBeforeTheLedger proves a present but invalid
// Idempotency-Key answers 400 with a deny event and never claims or
// mutates; a blank header is refused, not treated as keyless.
func TestKeyedD7InvalidKeyIsRefusedBeforeTheLedger(t *testing.T) {
	t.Parallel()
	for _, route := range keyedFinalizeRoutes() {
		for name, keys := range map[string][]string{"blank": {" "}, "space": {"a b"}, "two values": {"a", "b"}} {
			t.Run(route.name+"/"+name, func(t *testing.T) {
				t.Parallel()
				ledger, auditLog := newFinalizeLedger(), &recordingAudit{}
				rec := serveKeyed(t, route.handler(ledger, auditLog), route, route.body, keys...)
				assertErrorDetail(t, rec, http.StatusBadRequest, invalidIdempotencyKeyMessage)
				if ledger.claimed || ledger.mutations != 0 {
					t.Fatalf("claimed = %v, mutations = %d; want neither", ledger.claimed, ledger.mutations)
				}
				assertReasons(t, auditLog, route.reasonPrefix+"_refused_invalid_idempotency_key")
			})
		}
	}
}

// TestKeyedD7MutationFailureLeavesKeyInProgress proves a failed mutation
// answers the step's 500, writes no audit event, and leaves the claimed key
// in progress, so a same-key retry answers 409 instead of running again.
func TestKeyedD7MutationFailureLeavesKeyInProgress(t *testing.T) {
	t.Parallel()
	for _, route := range keyedFinalizeRoutes() {
		t.Run(route.name, func(t *testing.T) {
			t.Parallel()
			ledger, auditLog := newFinalizeLedger(), &recordingAudit{}
			ledger.mutationErr = errors.New("store down")
			h := route.handler(ledger, auditLog)
			if rec := serveKeyed(t, h, route, route.body, "key-1"); rec.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500", rec.Code)
			}
			if !ledger.claimed || ledger.completed || ledger.finalizeCalls != 0 {
				t.Fatalf("claimed = %v, completed = %v, finalize calls = %d; want the key left in progress",
					ledger.claimed, ledger.completed, ledger.finalizeCalls)
			}
			assertErrorDetail(t, serveKeyed(t, h, route, route.body, "key-1"), http.StatusConflict, idempotencyKeyInProgressMessage)
			if ledger.mutations != 1 {
				t.Fatalf("mutations = %d, want 1", ledger.mutations)
			}
			assertReasons(t, auditLog)
		})
	}
}

// TestKeyedD7UnreadableOutcomeIsServerFault proves a completed ledger row
// whose recorded outcome does not decode for the operation answers 500 with
// the fixed message instead of panicking or inventing an answer.
func TestKeyedD7UnreadableOutcomeIsServerFault(t *testing.T) {
	t.Parallel()
	for _, route := range keyedFinalizeRoutes() {
		if route.countKey != "" {
			continue // dead-letter and skip replay any id list as recorded
		}
		t.Run(route.name, func(t *testing.T) {
			t.Parallel()
			ledger, auditLog := newFinalizeLedger(), &recordingAudit{}
			h := route.handler(ledger, auditLog)
			if rec := serveKeyed(t, h, route, route.body, "key-1"); rec.Code != route.status() {
				t.Fatalf("first status = %d, want %d", rec.Code, route.status())
			}
			ledger.recordedIDs = []string{"a", "b", "c", "d"}
			rec := serveKeyed(t, h, route, route.body, "key-1")
			if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), idempotencyOutcomeUnreadableMessage) {
				t.Fatalf("status = %d body = %s, want 500 %q", rec.Code, rec.Body.String(), idempotencyOutcomeUnreadableMessage)
			}
			assertReasons(t, auditLog, route.acceptedReason)
		})
	}
}

// keyedRoute returns the keyed route named name.
func keyedRoute(t *testing.T, name string) finalizeRoute {
	t.Helper()
	for _, route := range keyedFinalizeRoutes() {
		if route.name == name {
			return route
		}
	}
	t.Fatalf("no keyed route %q", name)
	return finalizeRoute{}
}

// TestKeyedSkipResolvesScopeBeforeClaim proves keyed skip refuses an
// ambiguous selector before the claim, leaving the key unconsumed, while an
// unknown or generation-less scope proceeds as the keyless skip would.
func TestKeyedSkipResolvesScopeBeforeClaim(t *testing.T) {
	t.Parallel()
	route := keyedRoute(t, "keyed skip")
	ambiguous := ScopeSelectorAmbiguousError{Selector: "repo-a", ScopeIDs: []string{"s1", "s2"}}

	ledger, auditLog := newFinalizeLedger(), &recordingAudit{}
	ledger.resolveErr = ambiguous
	rec := serveKeyed(t, route.handler(ledger, auditLog), route, route.body, "key-1")
	assertErrorDetail(t, rec, http.StatusConflict, ambiguous.Error())
	if ledger.claimed || ledger.mutations != 0 {
		t.Fatalf("claimed = %v, mutations = %d; want the key unconsumed", ledger.claimed, ledger.mutations)
	}
	assertReasons(t, auditLog, "skip_refused_ambiguous_scope")

	for _, err := range []error{ErrScopeSelectorNotFound, ErrReopenNoActiveGeneration} {
		ledger, auditLog := newFinalizeLedger(), &recordingAudit{}
		ledger.resolveErr = err
		if rec := serveKeyed(t, route.handler(ledger, auditLog), route, route.body, "key-1"); rec.Code != http.StatusOK || ledger.mutations != 1 {
			t.Fatalf("resolve %v: status = %d, mutations = %d; want the skip to run", err, rec.Code, ledger.mutations)
		}
	}

	ledger = newFinalizeLedger()
	ledger.resolveErr = errors.New(adminFailureCanary)
	rec = serveKeyed(t, route.handler(ledger, &recordingAudit{}), route, route.body, "key-1")
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), skipResolveFailedMessage) || ledger.claimed {
		t.Fatalf("resolve failure: status = %d body = %s claimed = %v; want 500 %q before the claim",
			rec.Code, rec.Body.String(), ledger.claimed, skipResolveFailedMessage)
	}
}

// TestRepositoryReindexRefusesUnresolvedSelectorsBeforeClaim proves the
// all-or-nothing 400 runs before the claim, keyed or not, with a deny event.
func TestRepositoryReindexRefusesUnresolvedSelectorsBeforeClaim(t *testing.T) {
	t.Parallel()
	route := keyedRoute(t, "keyed repository reindex")
	body := `{"scope":"repository","repositories":["payments","shared"]}`
	for name, keys := range map[string][]string{"keyed": {"key-1"}, "keyless": nil} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ledger, auditLog := newFinalizeLedger(), &recordingAudit{}
			rec := serveKeyed(t, route.handler(ledger, auditLog), route, body, keys...)
			if rec.Code != http.StatusBadRequest || ledger.claimed || ledger.mutations != 0 {
				t.Fatalf("status = %d, claimed = %v, mutations = %d; want 400 before the ledger", rec.Code, ledger.claimed, ledger.mutations)
			}
			assertReasons(t, auditLog, "repository_reindex_refused_unresolved_selectors")
		})
	}
}

// TestKeyedReindexNeedsTheLedgerStore proves a keyed reindex on an API
// instance with no admin store answers 503 instead of silently dropping the
// key, while the keyless request still runs.
func TestKeyedReindexNeedsTheLedgerStore(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"keyed workspace reindex", "keyed repository reindex"} {
		route := keyedRoute(t, name)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ledger := newFinalizeLedger()
			h := route.handler(ledger, &recordingAudit{})
			h.Store = nil
			assertErrorDetail(t, serveKeyed(t, h, route, route.body, "key-1"), http.StatusServiceUnavailable, "admin store not configured")
			if ledger.mutations != 0 {
				t.Fatalf("mutations = %d, want 0", ledger.mutations)
			}
			if rec := serveKeyed(t, h, route, route.body); rec.Code != http.StatusAccepted || ledger.mutations != 1 {
				t.Fatalf("keyless status = %d, mutations = %d; want 202 and one execution", rec.Code, ledger.mutations)
			}
		})
	}
}

// TestKeylessD7MutationsAuditAfterClientCancel proves the keyless path
// writes its accepted audit event after the mutation on a context a client
// cancel cannot abort, and never touches the ledger.
func TestKeylessD7MutationsAuditAfterClientCancel(t *testing.T) {
	t.Parallel()
	for _, route := range keyedFinalizeRoutes() {
		route.keyed = false
		t.Run(route.name, func(t *testing.T) {
			t.Parallel()
			ledger, auditLog := newFinalizeLedger(), &recordingAudit{}
			rec, _, _ := serveFinalize(t, route.handler(ledger, auditLog), ledger, route, true)
			if rec.Code != route.status() || ledger.claimed || ledger.finalizeCalls != 0 {
				t.Fatalf("status = %d, claimed = %v, finalize calls = %d; want %d with no ledger use",
					rec.Code, ledger.claimed, ledger.finalizeCalls, route.status())
			}
			body := decodeFinalizeBody(t, rec)
			if _, ok := body["duplicate"]; ok {
				t.Fatalf("keyless body = %v, want no duplicate field", body)
			}
			assertAcceptedAuditOnLiveContext(t, auditLog, route.acceptedReason)
			assertReasons(t, auditLog, route.acceptedReason)
		})
	}
}

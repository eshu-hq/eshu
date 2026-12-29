// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package claim

// Conformance proof against the eshu-sdk workflowv1 wire contracts: an
// in-process httptest.Server speaks the SDK route table, version header,
// request/response types, and error envelopes, so response shapes (the
// `{"ok":true}` mutation acknowledgement, the 404 empty-queue envelope, the
// 409 stale-fence envelope) are encoded from the SDK contract types and
// never from the retired eshu-workflow server package. Only the storage
// behavior behind the handler is stubbed; routes, validation, and encoding
// are the SDK's.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	workflowv1 "github.com/eshu-hq/eshu-sdk/workflowv1"
)

// stubStore implements only the claim-plane behavior the Client uses.
type stubStore struct {
	mu        sync.Mutex
	mutations []string
	claimNext func(workflowv1.ClaimSelector, time.Time) (workflowv1.ClaimNextResponse, error)
	pin       func(workflowv1.CommitPinRequest) (workflowv1.CommitPinResponse, error)
	mutateErr error
}

func (s *stubStore) record(op string, m workflowv1.ClaimMutation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mutations = append(s.mutations, op+":"+m.ClaimID)
	return s.mutateErr
}

// conformanceHandler serves the claim-plane routes from the SDK route table.
func conformanceHandler(store *stubStore) http.Handler {
	mux := http.NewServeMux()
	register := func(op workflowv1.Operation, handle func(http.ResponseWriter, *http.Request)) {
		route, ok := workflowv1.RouteFor(op)
		if !ok {
			panic("claim conformance: no SDK route for " + string(op))
		}
		mux.HandleFunc(route.Method+" "+route.Path, handle)
	}
	mutation := func(name string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, r *http.Request) {
			var req workflowv1.ClaimMutation
			if !decodeRequest(w, r, &req) {
				return
			}
			if err := req.Validate(); err != nil {
				writeProtocolError(w, &workflowv1.ProtocolError{Code: workflowv1.CodeInvalid, Message: err.Error()})
				return
			}
			if err := store.record(name, req); err != nil {
				writeStoreError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		}
	}
	register(workflowv1.OpHeartbeatClaim, mutation("heartbeat"))
	register(workflowv1.OpCompleteClaim, mutation("complete"))
	register(workflowv1.OpReleaseClaim, mutation("release"))
	register(workflowv1.OpFailClaimRetryable, mutation("fail_retryable"))
	register(workflowv1.OpFailClaimTerminal, mutation("fail_terminal"))
	register(workflowv1.OpClaimNext, func(w http.ResponseWriter, r *http.Request) {
		var req workflowv1.ClaimNextRequest
		if !decodeRequest(w, r, &req) {
			return
		}
		if err := req.Validate(); err != nil {
			writeProtocolError(w, &workflowv1.ProtocolError{Code: workflowv1.CodeInvalid, Message: err.Error()})
			return
		}
		resp, err := store.claimNext(req.Selector, req.ObservedAt)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		if !resp.Issued {
			writeProtocolError(w, &workflowv1.ProtocolError{Code: workflowv1.CodeNotFound, Message: "no eligible work"})
			return
		}
		writeJSON(w, http.StatusOK, resp)
	})
	register(workflowv1.OpValidateAndPinClaimForCommit, func(w http.ResponseWriter, r *http.Request) {
		var req workflowv1.CommitPinRequest
		if !decodeRequest(w, r, &req) {
			return
		}
		if err := req.Validate(); err != nil {
			writeProtocolError(w, &workflowv1.ProtocolError{Code: workflowv1.CodeInvalid, Message: err.Error()})
			return
		}
		resp, err := store.pin(req)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, resp)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := workflowv1.CheckVersion(r.Header.Get(workflowv1.VersionHeader)); err != nil {
			writeStoreError(w, err)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func decodeRequest(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		writeProtocolError(w, &workflowv1.ProtocolError{Code: workflowv1.CodeInvalid, Message: err.Error()})
		return false
	}
	return true
}

func writeStoreError(w http.ResponseWriter, err error) {
	var protoErr *workflowv1.ProtocolError
	if errors.As(err, &protoErr) {
		writeProtocolError(w, protoErr)
		return
	}
	writeProtocolError(w, &workflowv1.ProtocolError{Code: workflowv1.CodeInvalid, Message: err.Error()})
}

func writeProtocolError(w http.ResponseWriter, protoErr *workflowv1.ProtocolError) {
	writeJSON(w, protoErr.HTTPStatus(), protoErr.Envelope())
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func conformanceServerClient(t *testing.T, store *stubStore) *Client {
	t.Helper()
	httpServer := httptest.NewServer(conformanceHandler(store))
	t.Cleanup(httpServer.Close)
	client, err := NewClient(testConfig(httpServer.URL))
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestContract_SDKConformanceAcksEveryLifecycleOperation(t *testing.T) {
	t.Parallel()
	store := &stubStore{}
	client := conformanceServerClient(t, store)
	now := time.Now().UTC()
	ctx := context.Background()
	for name, call := range map[string]func(context.Context, workflowv1.ClaimMutation) error{
		"heartbeat":      client.Heartbeat,
		"complete":       client.Complete,
		"release":        client.Release,
		"fail_retryable": client.FailRetryable,
		"fail_terminal":  client.FailTerminal,
	} {
		if err := call(ctx, validMutation(now)); err != nil {
			t.Errorf("%s against the SDK conformance server = %v, want success on the ok acknowledgement", name, err)
		}
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.mutations) != 5 {
		t.Fatalf("server applied %d mutations (%v), want 5", len(store.mutations), store.mutations)
	}
}

func TestContract_SDKConformanceStaleFenceIsTyped(t *testing.T) {
	t.Parallel()
	store := &stubStore{mutateErr: &workflowv1.ProtocolError{Code: workflowv1.CodeStaleFence, Message: "epoch superseded"}}
	client := conformanceServerClient(t, store)
	err := client.Complete(context.Background(), validMutation(time.Now().UTC()))
	var callErr *CallError
	if !errors.As(err, &callErr) || !callErr.Stale() {
		t.Fatalf("Complete() = %v, want a stale *CallError from the SDK error envelope", err)
	}
}

func TestContract_SDKConformanceClaimNextIssuedAndIdle(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC().Truncate(time.Second)
	store := &stubStore{}
	store.claimNext = func(workflowv1.ClaimSelector, time.Time) (workflowv1.ClaimNextResponse, error) {
		return workflowv1.ClaimNextResponse{Issued: true, Grant: validGrant(now)}, nil
	}
	client := conformanceServerClient(t, store)
	item, found, err := client.ClaimNext(context.Background(), validSelector(), now, time.Minute)
	if err != nil || !found || item.Claim.ClaimID != "claim-1" {
		t.Fatalf("ClaimNext() = (%+v, %v, %v), want the issued grant", item, found, err)
	}

	store.claimNext = func(workflowv1.ClaimSelector, time.Time) (workflowv1.ClaimNextResponse, error) {
		return workflowv1.ClaimNextResponse{}, nil
	}
	_, found, err = client.ClaimNext(context.Background(), validSelector(), now, time.Minute)
	if err != nil || found {
		t.Fatalf("idle ClaimNext() = (found=%v, %v), want the empty-queue signal", found, err)
	}
}

func TestContract_SDKConformancePinForCommit(t *testing.T) {
	t.Parallel()
	store := &stubStore{}
	store.pin = func(workflowv1.CommitPinRequest) (workflowv1.CommitPinResponse, error) {
		return workflowv1.CommitPinResponse{Pinned: true, CommitID: "commit-1"}, nil
	}
	client := conformanceServerClient(t, store)
	pin, err := client.PinForCommit(context.Background(), workflowv1.CommitPinRequest{
		ClaimID:        "claim-1",
		FencingToken:   9,
		ScopeID:        "scope-1",
		SourceRunID:    "sr-1",
		GenerationID:   "gen-1",
		CommitDeadline: time.Now().UTC().Add(time.Minute),
	})
	if err != nil || pin.CommitID != "commit-1" {
		t.Fatalf("PinForCommit() = (%+v, %v), want commit-1", pin, err)
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/claim/store"
	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost"
	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost/vulnerability"
	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
)

type stubCoreRunReader struct {
	calls atomic.Int32
	raw   string
	err   error
}

func (s *stubCoreRunReader) GetRunRequestedScopeSet(_ context.Context, _ string) (string, error) {
	s.calls.Add(1)
	return s.raw, s.err
}

type runScopeRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn runScopeRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestSelectRunScopeSetReaderUsesClaimPlaneGetRunStatus(t *testing.T) {
	t.Parallel()

	osvScopeID := "vuln-intel://osv/go/_slot/0/0"
	const (
		repoID    = "repository:r_12345678"
		commitSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	)
	goScopeID, err := scannercomponent.GoReachabilityScopeID(repoID)
	if err != nil {
		t.Fatalf("GoReachabilityScopeID error = %v", err)
	}
	scopeSets := map[string]string{
		"run-osv": `{"targets":[{"scope_id":"` + osvScopeID + `","queries":[{"ecosystem":"Go","package_name":"golang.org/x/net","version":"v0.25.0"}]}]}`,
		"run-go":  `{"targets":[{"scope_id":"` + goScopeID + `","acceptance_unit_id":"` + goScopeID + `","target_kind":"repository","repository_id":"` + repoID + `","source_commit_sha":"` + commitSHA + `","clone_url":"https://github.com/eshu-hq/eshu"}]}`,
	}

	var planeCalls atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/workflow.v1/GetRunStatus" {
			http.NotFound(w, r)
			return
		}
		planeCalls.Add(1)
		var req struct {
			RunID string `json:"run_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if req.RunID == "run-500" {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": "internal", "message": "temporary failure"})
			return
		}
		raw, ok := scopeSets[req.RunID]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": "not_found", "message": "run not found"})
			return
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"run": map[string]any{
				"run_id":              req.RunID,
				"trigger_kind":        "schedule",
				"status":              "collection_active",
				"requested_scope_set": raw,
				"requested_collector": "derived-planner",
				"created_at":          now,
				"updated_at":          now,
			},
			"as_of": now,
		})
	})

	coreReader := &stubCoreRunReader{err: errors.New("core Postgres must not be called on claim-plane cutover")}
	httpClient := &http.Client{
		Transport: runScopeRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			resp := rec.Result()
			resp.Request = req
			return resp, nil
		}),
	}
	client := claimplane.NewClaimPlaneClient("http://claim-plane.test", httpClient)
	reader := selectRunScopeSetReader(coreReader, store.Selection{
		Backend: store.BackendClaimPlane,
		Pinner:  client,
	})

	osvResolver := vulnerability.SlotScopeQueryResolver(reader)
	resolved, err := osvResolver(context.Background(), workflow.WorkItem{
		RunID:         "run-osv",
		ScopeID:       osvScopeID,
		CollectorKind: scope.CollectorVulnerabilityIntelligence,
	})
	if err != nil {
		t.Fatalf("SlotScopeQueryResolver(claim-plane) error = %v", err)
	}
	if len(resolved.Queries) != 1 {
		t.Fatalf("resolved queries = %d, want 1", len(resolved.Queries))
	}

	targetResolver := extensionhost.GoReachabilityTargetResolver(reader)
	target, err := targetResolver(context.Background(), workflow.WorkItem{
		RunID:         "run-go",
		ScopeID:       goScopeID,
		CollectorKind: scope.CollectorScannerWorker,
	})
	if err != nil {
		t.Fatalf("GoReachabilityTargetResolver(claim-plane) error = %v", err)
	}
	if got := target["source_commit_sha"]; got != commitSHA {
		t.Fatalf("target source_commit_sha = %v, want %s", got, commitSHA)
	}

	installKeyFn := extensionhost.GoReachabilityInstallationKey(reader)
	installKey, err := installKeyFn(context.Background(), workflow.WorkItem{
		RunID:         "run-go",
		ScopeID:       goScopeID,
		CollectorKind: scope.CollectorScannerWorker,
	})
	if err != nil || installKey != "github-owner:github.com/eshu-hq" {
		t.Fatalf("GoReachabilityInstallationKey = (%q, %v), want (github-owner:github.com/eshu-hq, nil)", installKey, err)
	}

	// Missing run on claim plane must fail closed as ErrSlotScopeTransport + ErrRunNotFound.
	_, err = osvResolver(context.Background(), workflow.WorkItem{
		RunID:         "run-missing",
		ScopeID:       osvScopeID,
		CollectorKind: scope.CollectorVulnerabilityIntelligence,
	})
	if !errors.Is(err, collector.ErrSlotScopeTransport) || !errors.Is(err, workflow.ErrRunNotFound) {
		t.Fatalf("missing run err = %v, want ErrSlotScopeTransport wrapping ErrRunNotFound", err)
	}

	// Transient 500 must remain retryable (not ErrSlotScopeTransport).
	_, err = osvResolver(context.Background(), workflow.WorkItem{
		RunID:         "run-500",
		ScopeID:       osvScopeID,
		CollectorKind: scope.CollectorVulnerabilityIntelligence,
	})
	if err == nil || errors.Is(err, collector.ErrSlotScopeTransport) {
		t.Fatalf("500 err = %v, want retryable non-ErrSlotScopeTransport error", err)
	}

	if got := coreReader.calls.Load(); got != 0 {
		t.Fatalf("core Postgres run reader calls = %d, want 0 on claim-plane cutover", got)
	}
	if got := planeCalls.Load(); got != 5 {
		t.Fatalf("claim-plane GetRunStatus calls = %d, want 5", got)
	}

	// Concurrent readers share the single ClaimPlaneClient without data races.
	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for i := range 16 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%2 == 0 {
				if _, err := osvResolver(context.Background(), workflow.WorkItem{
					RunID:         "run-osv",
					ScopeID:       osvScopeID,
					CollectorKind: scope.CollectorVulnerabilityIntelligence,
				}); err != nil {
					errCh <- err
				}
				return
			}
			if _, err := targetResolver(context.Background(), workflow.WorkItem{
				RunID:         "run-go",
				ScopeID:       goScopeID,
				CollectorKind: scope.CollectorScannerWorker,
			}); err != nil {
				errCh <- err
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent claim-plane resolver error = %v", err)
	}
	if got := coreReader.calls.Load(); got != 0 {
		t.Fatalf("core Postgres run reader calls after concurrent pass = %d, want 0", got)
	}
}

func TestSelectRunScopeSetReaderKeepsPostgresWhenNotCutover(t *testing.T) {
	t.Parallel()

	coreReader := &stubCoreRunReader{raw: `{"targets":[]}`}
	reader := selectRunScopeSetReader(coreReader, store.Selection{
		Backend: store.BackendPostgres,
	})
	got, err := reader.GetRunRequestedScopeSet(context.Background(), "run-1")
	if err != nil || got != `{"targets":[]}` {
		t.Fatalf("GetRunRequestedScopeSet(postgres) = (%q, %v), want ({\"targets\":[]}, nil)", got, err)
	}
	if coreReader.calls.Load() != 1 {
		t.Fatalf("coreReader calls = %d, want 1", coreReader.calls.Load())
	}
}

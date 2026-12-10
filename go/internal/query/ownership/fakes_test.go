// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type recordedGraphCall struct {
	cypher string
	params map[string]any
}

type fakeOwnershipGraph struct {
	mu           sync.Mutex
	calls        []recordedGraphCall
	anchorRows   []map[string]any
	provRows     []map[string]any
	repoRows     []map[string]any
	hydrateRows  []map[string]any
	runErr       error
	errOnContain string
}

func (f *fakeOwnershipGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	f.mu.Lock()
	f.calls = append(f.calls, recordedGraphCall{cypher: cypher, params: params})
	f.mu.Unlock()

	if f.runErr != nil && (f.errOnContain == "" || strings.Contains(cypher, f.errOnContain)) {
		return nil, f.runErr
	}
	switch {
	case strings.Contains(cypher, "AS matched_selector"):
		return f.anchorRows, nil
	case strings.Contains(cypher, "AS tier_rank"):
		return f.provRows, nil
	case strings.Contains(cypher, "DECLARES_CODEOWNER"):
		return f.hydrateRows, nil
	case strings.Contains(cypher, "MATCH (r:Repository)"):
		return f.repoRows, nil
	default:
		return nil, fmt.Errorf("unexpected cypher: %s", cypher)
	}
}

func (f *fakeOwnershipGraph) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, errors.New("RunSingle must not be called in batched resolve")
}

func (f *fakeOwnershipGraph) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type fakeOwnershipContent struct {
	querycontract.ContentStore
	mu      sync.Mutex
	calls   int
	entries []querycontract.RepositoryCatalogEntry
	err     error
}

func (f *fakeOwnershipContent) ListRepositories(context.Context) ([]querycontract.RepositoryCatalogEntry, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return f.entries, nil
}

type fakeBatchCatalogStore struct {
	mu            sync.Mutex
	batchCalls    int
	fallbackCalls int
	lastRepoIDs   []string
	lastAllowed   []string
	rows          []querycontract.ServiceCatalogCorrelationRow
	err           error
}

func (f *fakeBatchCatalogStore) ListServiceCatalogCorrelations(
	_ context.Context,
	filter querycontract.ServiceCatalogCorrelationFilter,
) ([]querycontract.ServiceCatalogCorrelationRow, error) {
	f.mu.Lock()
	f.fallbackCalls++
	f.lastRepoIDs = append([]string(nil), filter.AllowedRepositoryIDs...)
	f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

func (f *fakeBatchCatalogStore) ListServiceCatalogCorrelationsBatch(
	_ context.Context,
	_ []string,
	repositoryIDs []string,
	allowedRepositoryIDs []string,
	_ []string,
	_ int,
) ([]querycontract.ServiceCatalogCorrelationRow, error) {
	f.mu.Lock()
	f.batchCalls++
	f.lastRepoIDs = append([]string(nil), repositoryIDs...)
	f.lastAllowed = append([]string(nil), allowedRepositoryIDs...)
	f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

type fakeBaseCatalogStore struct {
	calls int
	rows  []querycontract.ServiceCatalogCorrelationRow
}

func (f *fakeBaseCatalogStore) ListServiceCatalogCorrelations(
	_ context.Context,
	_ querycontract.ServiceCatalogCorrelationFilter,
) ([]querycontract.ServiceCatalogCorrelationRow, error) {
	f.calls++
	return f.rows, nil
}

func invokeResolve(t *testing.T, h *Handler, body string, ctx context.Context, acceptEnvelope bool) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/v0/ownership/resolve", bytes.NewBufferString(body))
	if ctx != nil {
		req = req.WithContext(ctx)
	}
	if acceptEnvelope {
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

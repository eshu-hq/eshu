// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"context"
	"net/http"
	"time"

	"github.com/eshu-hq/eshu/go/internal/runtime"
)

// The D7 mutation steps of the finalizeLedger double (finalize_test.go) and
// the keyed D7 route table (#11759), shared by the finalize tables and the
// keyed handler tests.

func (l *finalizeLedger) DeadLetterWorkItems(context.Context, DeadLetterFilter) ([]WorkItem, error) {
	return l.mutateWorkItems()
}

func (l *finalizeLedger) SkipRepositoryWorkItems(context.Context, string, string) ([]WorkItem, error) {
	return l.mutateWorkItems()
}

func (l *finalizeLedger) mutateWorkItems() ([]WorkItem, error) {
	l.mutations++
	l.cancelRequest()
	if l.mutationErr != nil {
		return nil, l.mutationErr
	}
	return []WorkItem{keylessWorkItem()}, nil
}

func (l *finalizeLedger) RequestBackfill(_ context.Context, input BackfillInput) (*BackfillRequest, error) {
	l.mutations++
	l.cancelRequest()
	if l.mutationErr != nil {
		return nil, l.mutationErr
	}
	scope := input.ScopeID
	return &BackfillRequest{BackfillRequestID: "backfill-1", ScopeID: &scope, CreatedAt: keylessFixtureTime}, nil
}

// cancelingReindexer records both reindex watermarks on the ledger's
// mutation counter and then cancels the request context, like a client
// leaving after the watermark upsert committed.
type cancelingReindexer struct {
	ledger *finalizeLedger
}

func (c *cancelingReindexer) RequestReindex(context.Context, string) (time.Time, error) {
	c.ledger.mutations++
	c.ledger.cancelRequest()
	return keylessFixtureTime, c.ledger.mutationErr
}

func (c *cancelingReindexer) RequestRepositoryReindex(_ context.Context, scopeIDs []string) ([]runtime.RepositoryReindexRequest, error) {
	c.ledger.mutations++
	c.ledger.cancelRequest()
	if c.ledger.mutationErr != nil {
		return nil, c.ledger.mutationErr
	}
	out := make([]runtime.RepositoryReindexRequest, 0, len(scopeIDs))
	for _, scopeID := range scopeIDs {
		out = append(out, runtime.RepositoryReindexRequest{ScopeID: scopeID, RequestedAt: keylessFixtureTime})
	}
	return out, nil
}

// keyedFinalizeRoutes are the D7 four with an Idempotency-Key header
// (#11759), repository reindex counted as its own route.
func keyedFinalizeRoutes() []finalizeRoute {
	store := func(l *finalizeLedger, a *recordingAudit) *Handler { return &Handler{Store: l, Audit: a} }
	return []finalizeRoute{
		{
			name: "keyed backfill", path: "/api/v0/admin/backfill", body: `{"scope_id":"scope-a"}`, keyed: true,
			recordMessage: backfillRecordFailedMessage, acceptedReason: "backfill_accepted", reasonPrefix: "backfill",
			handler: store,
		},
		{
			name: "keyed dead-letter", path: "/api/v0/admin/dead-letter", body: `{"scope_id":"scope-a"}`, keyed: true,
			countKey: "count", recordMessage: deadLetterRecordFailedMessage, acceptedReason: "dead_letter_accepted", reasonPrefix: "dead_letter",
			handler: store,
		},
		{
			name: "keyed skip", path: "/api/v0/admin/skip", body: `{"repository_id":"repo-a"}`, keyed: true,
			countKey: "count", recordMessage: skipRecordFailedMessage, acceptedReason: "skip_accepted", reasonPrefix: "skip",
			handler: store,
		},
		{
			name: "keyed workspace reindex", path: "/api/v0/admin/reindex", body: `{"ingester":"repository"}`, keyed: true,
			recordMessage: reindexRecordFailedMessage, acceptedReason: "reindex_accepted", reasonPrefix: "reindex",
			wantStatus: http.StatusAccepted,
			handler: func(l *finalizeLedger, a *recordingAudit) *Handler {
				return &Handler{Store: l, Audit: a, Reindexer: &cancelingReindexer{ledger: l}}
			},
		},
		{
			name: "keyed repository reindex", path: "/api/v0/admin/reindex", body: `{"scope":"repository","repositories":["payments","orders"]}`,
			keyed: true, recordMessage: reindexRecordFailedMessage, acceptedReason: "repository_reindex_accepted", reasonPrefix: "reindex",
			wantStatus: http.StatusAccepted,
			handler: func(l *finalizeLedger, a *recordingAudit) *Handler {
				return &Handler{Store: l, Audit: a, Repositories: repositoryCatalogFixture(), RepositoryReindexer: &cancelingReindexer{ledger: l}}
			},
		},
	}
}

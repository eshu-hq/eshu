// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Test doubles for the drift-loader collaboration the root inventory and
// multi-cloud loader proofs pin. Each twins a helper in
// aws/drift/*_test.go, which package postgres cannot import; the copies must
// stay identical apart from the fake they wrap (root's fakeExecQueryer
// instead of postgres/fake).

// awsDriftStateARNBoundary marks the end of the shared prefix of the drift
// state join. Twin of aws/drift/state_arn_query_test.go's boundary: the
// shape proof counts exactly one occurrence in the shipped query.
const awsDriftStateARNBoundary = "),\nstate_arn_matches AS MATERIALIZED ("

// stubAWSRuntimeDriftConfigResolver replays one anchor per backend. Twin of
// aws/drift/evidence_test.go's stub.
type stubAWSRuntimeDriftConfigResolver struct {
	anchors      map[string]tfstatebackend.CommitAnchor
	calls        []string
	err          error
	errByBackend map[string]error
}

func (s *stubAWSRuntimeDriftConfigResolver) ResolveConfigCommitForBackend(
	_ context.Context,
	backendKind string,
	locatorHash string,
) (tfstatebackend.CommitAnchor, error) {
	s.calls = append(s.calls, backendKind+":"+locatorHash)
	if err := s.errByBackend[backendKind+":"+locatorHash]; err != nil {
		return tfstatebackend.CommitAnchor{}, err
	}
	if s.err != nil {
		return tfstatebackend.CommitAnchor{}, s.err
	}
	anchor, ok := s.anchors[backendKind+":"+locatorHash]
	if !ok {
		return tfstatebackend.CommitAnchor{}, tfstatebackend.ErrNoConfigRepoOwnsBackend
	}
	return anchor, nil
}

// summaryRecordingQueryer records the db.query.summary label each query
// carries, then delegates to root's fakeExecQueryer. Twin of
// aws/drift/evidence_telemetry_test.go's recorder, which wraps
// postgres/fake instead.
type summaryRecordingQueryer struct {
	fakeExecQueryer *fakeExecQueryer
	summaries       []string
}

// QueryContext records the read label and delegates.
func (q *summaryRecordingQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	q.summaries = append(q.summaries, db.QuerySummaryFromContext(ctx))
	return q.fakeExecQueryer.QueryContext(ctx, query, args...)
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type stubRows struct {
	data    [][]any
	index   int
	err     error
	scanErr error
}

func (r *stubRows) Next() bool {
	if r.index >= len(r.data) {
		return false
	}
	r.index++
	return true
}

func (r *stubRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.data[r.index-1]
	for i := range dest {
		ptr := dest[i].(*string)
		*ptr = row[i].(string)
	}
	return nil
}

func (r *stubRows) Err() error   { return r.err }
func (r *stubRows) Close() error { return nil }

type recordingQueryer struct {
	queries []string
	args    [][]any
	rows    *stubRows
	err     error
}

func (q *recordingQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	q.args = append(q.args, args)
	if q.err != nil {
		return nil, q.err
	}
	return q.rows, nil
}

func TestWorkflowImageStoreBoundedQueryAndTruncation(t *testing.T) {
	t.Parallel()

	q := &recordingQueryer{
		rows: &stubRows{
			data: [][]any{
				{"fact-1", "scope-1", "repo:api", "123456789012.dkr.ecr.us-east-1.amazonaws.com/team/api:v1", "docker_push", "workflow_image_ref", ".github/workflows/build.yml"},
				{"fact-2", "scope-2", "repo:worker", "123456789012.dkr.ecr.us-east-1.amazonaws.com/team/worker:v1", "docker_buildx", "workflow_image_ref", ".github/workflows/build.yml"},
				{"fact-3", "scope-3", "repo:extra", "123456789012.dkr.ecr.us-east-1.amazonaws.com/team/extra:v1", "docker_tag", "workflow_image_ref", ".github/workflows/build.yml"},
			},
		},
	}

	store := NewWorkflowImageStore(q, 2)
	records, truncated, err := store.ListActiveWorkflowImageEvidence(
		context.Background(),
		[]string{" 123456789012.DKR.ECR.US-EAST-1.AMAZONAWS.COM ", "123456789012.dkr.ecr.us-east-1.amazonaws.com"},
		[]string{"123456789012.DKR.ECR.US-EAST-1.AMAZONAWS.COM/team/api/", "123456789012.dkr.ecr.us-east-1.amazonaws.com/team/worker"},
	)
	if err != nil {
		t.Fatalf("ListActiveWorkflowImageEvidence() error = %v", err)
	}
	if !truncated {
		t.Fatal("truncated = false, want true when rows exceed maxRows")
	}
	if got, want := len(records), 2; got != want {
		t.Fatalf("len(records) = %d, want %d", got, want)
	}
	if records[0].RepositoryID != "repo:api" || records[1].RepositoryID != "repo:worker" {
		t.Fatalf("unexpected records = %+v", records)
	}
	if len(q.queries) != 1 {
		t.Fatalf("query count = %d, want 1", len(q.queries))
	}
	sqlText := q.queries[0]
	for _, want := range []string{
		"scope.active_generation_id = fact.generation_id",
		"generation.status = 'active'",
		"fact.fact_kind = 'ci.workflow_image_evidence'",
		"fact.is_tombstone = FALSE",
		"'workflow_image_ref'",
		"'docker_build', 'docker_buildx', 'docker_push', 'docker_tag'",
		"cardinality($2::text[]) = 0",
		"= ANY($2::text[])",
		"LIMIT $3",
	} {
		if !strings.Contains(sqlText, want) {
			t.Fatalf("SQL missing %q:\n%s", want, sqlText)
		}
	}
	if got, want := q.args[0][2], 3; got != want {
		t.Fatalf("LIMIT arg = %v, want maxRows+1 = %d", got, want)
	}
}

func TestWorkflowImageStoreEmptyHostsSkipsQuery(t *testing.T) {
	t.Parallel()

	q := &recordingQueryer{rows: &stubRows{}}
	store := NewWorkflowImageStore(q, 10)
	records, truncated, err := store.ListActiveWorkflowImageEvidence(context.Background(), []string{" ", ""}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if truncated || len(records) != 0 || len(q.queries) != 0 {
		t.Fatalf("expected empty no-op, got records=%d truncated=%v queries=%d", len(records), truncated, len(q.queries))
	}
}

func TestWorkflowImageStoreWrapsQueryError(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("db unavailable")
	store := NewWorkflowImageStore(&recordingQueryer{err: sentinel}, 10)
	_, _, err := store.ListActiveWorkflowImageEvidence(context.Background(), []string{"123456789012.dkr.ecr.us-east-1.amazonaws.com"}, nil)
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want wrapped %v", err, sentinel)
	}
}

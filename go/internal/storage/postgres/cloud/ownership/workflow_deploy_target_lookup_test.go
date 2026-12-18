// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestWorkflowLambdaDeployTargetLookupBoundedQueryAndTruncation(t *testing.T) {
	t.Parallel()

	q := &recordingQueryer{
		rows: &stubRows{
			data: [][]any{
				{"fact-1", "scope-1", "repo:fn", "acme-user-migration-lambda", "", "", ".github/workflows/deploy-prod.yml", "deploy", "Deploy", "17"},
				{"fact-2", "scope-2", "repo:other", "acme-user-migration-lambda", "123456789012", "us-east-1", ".github/workflows/deploy.yml", "deploy", "", "not-a-number"},
				{"fact-3", "scope-3", "repo:extra", "acme-user-migration-lambda", "", "", ".github/workflows/x.yml", "deploy", "", "3"},
			},
		},
	}
	store := NewWorkflowImageStore(q, 2)
	records, truncated, err := store.ListActiveWorkflowLambdaDeployTargets(
		context.Background(),
		[]string{" acme-user-migration-lambda ", "acme-user-migration-lambda", ""},
	)
	if err != nil {
		t.Fatalf("ListActiveWorkflowLambdaDeployTargets() error = %v", err)
	}
	if !truncated {
		t.Fatal("truncated = false, want true when rows exceed maxRows")
	}
	if len(records) != 2 {
		t.Fatalf("len(records) = %d, want 2", len(records))
	}
	if records[0].RepositoryID != "repo:fn" || records[0].LineNumber != 17 ||
		records[0].FunctionName != "acme-user-migration-lambda" || records[0].StepName != "Deploy" {
		t.Fatalf("records[0] = %+v", records[0])
	}
	if records[1].AccountID != "123456789012" || records[1].Region != "us-east-1" || records[1].LineNumber != 0 {
		t.Fatalf("records[1] = %+v, want account/region and zero line for non-numeric line", records[1])
	}
	sqlText := q.queries[0]
	for _, want := range []string{
		"scope.active_generation_id = fact.generation_id",
		"generation.status = 'active'",
		"fact.fact_kind = 'ci.workflow_image_evidence'",
		"fact.is_tombstone = FALSE",
		"= 'workflow_deploy_target'",
		"= 'aws_lambda_update_function_code'",
		"= 'aws_lambda_function'",
		"= ANY($1::text[])",
		"LIMIT $2",
	} {
		if !strings.Contains(sqlText, want) {
			t.Fatalf("SQL missing %q:\n%s", want, sqlText)
		}
	}
	if got, want := q.args[0][1], 3; got != want {
		t.Fatalf("LIMIT arg = %v, want maxRows+1 = %d", got, want)
	}
}

func TestWorkflowLambdaDeployTargetLookupEmptyNamesSkipsQuery(t *testing.T) {
	t.Parallel()

	q := &recordingQueryer{rows: &stubRows{}}
	records, truncated, err := NewWorkflowImageStore(q, 10).ListActiveWorkflowLambdaDeployTargets(context.Background(), []string{" "})
	if err != nil || truncated || records != nil || len(q.queries) != 0 {
		t.Fatalf("records=%v truncated=%v err=%v queries=%d, want no query", records, truncated, err, len(q.queries))
	}
}

func TestWorkflowLambdaDeployTargetLookupNilStoresFailClosed(t *testing.T) {
	t.Parallel()

	var nilStore *WorkflowImageStore
	records, truncated, err := nilStore.ListActiveWorkflowLambdaDeployTargets(context.Background(), []string{"fn"})
	if err == nil || truncated || records != nil {
		t.Fatalf("nil store: records=%v truncated=%v err=%v, want non-nil error and truncated=false", records, truncated, err)
	}
	records, truncated, err = (&WorkflowImageStore{}).ListActiveWorkflowLambdaDeployTargets(context.Background(), []string{"fn"})
	if err == nil || truncated || records != nil {
		t.Fatalf("empty store: records=%v truncated=%v err=%v, want non-nil error and truncated=false", records, truncated, err)
	}
}

func TestWorkflowLambdaDeployTargetLookupWrapsQueryError(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	q := &recordingQueryer{err: boom}
	records, truncated, err := NewWorkflowImageStore(q, 10).ListActiveWorkflowLambdaDeployTargets(context.Background(), []string{"fn"})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want wrapped boom", err)
	}
	if truncated || records != nil {
		t.Fatalf("records=%v truncated=%v, want nil and truncated=false on query error", records, truncated)
	}
}

func TestWorkflowLambdaDeployTargetLookupWrapsScanError(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	q := &recordingQueryer{rows: &stubRows{
		data:    [][]any{{"fact-1", "scope-1", "repo:fn", "fn", "", "", "w.yml", "deploy", "", "1"}},
		scanErr: boom,
	}}
	records, truncated, err := NewWorkflowImageStore(q, 10).ListActiveWorkflowLambdaDeployTargets(context.Background(), []string{"fn"})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want wrapped boom", err)
	}
	if truncated || records != nil {
		t.Fatalf("records=%v truncated=%v, want nil and truncated=false on scan error", records, truncated)
	}
}

func TestWorkflowLambdaDeployTargetLookupWrapsRowsError(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	q := &recordingQueryer{rows: &stubRows{
		data: [][]any{{"fact-1", "scope-1", "repo:fn", "fn", "", "", "w.yml", "deploy", "", "1"}},
		err:  boom,
	}}
	records, truncated, err := NewWorkflowImageStore(q, 10).ListActiveWorkflowLambdaDeployTargets(context.Background(), []string{"fn"})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want wrapped boom", err)
	}
	if truncated || records != nil {
		t.Fatalf("records=%v truncated=%v, want nil and truncated=false on rows error", records, truncated)
	}
}

func TestWorkflowLambdaDeployTargetLookupRejectsNonPositiveLine(t *testing.T) {
	t.Parallel()

	q := &recordingQueryer{rows: &stubRows{
		data: [][]any{{"fact-1", "scope-1", "repo:fn", "fn", "", "", "w.yml", "deploy", "", "-3"}},
	}}
	records, truncated, err := NewWorkflowImageStore(q, 10).ListActiveWorkflowLambdaDeployTargets(context.Background(), []string{"fn"})
	if err != nil || truncated || len(records) != 1 {
		t.Fatalf("records=%v truncated=%v err=%v, want one record", records, truncated, err)
	}
	if records[0].LineNumber != 0 {
		t.Fatalf("LineNumber = %d, want 0 for a negative line value", records[0].LineNumber)
	}
}

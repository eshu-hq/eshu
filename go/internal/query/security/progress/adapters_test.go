// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package progress

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/security/remediation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type stubRows struct {
	values [][]any
	idx    int
	err    error
}

func (r *stubRows) Next() bool {
	if r.idx >= len(r.values) {
		return false
	}
	r.idx++
	return true
}

func (r *stubRows) Scan(dest ...any) error {
	row := r.values[r.idx-1]
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = row[i].(string)
		case *[]byte:
			*d = row[i].([]byte)
		case *time.Time:
			*d = row[i].(time.Time)
		}
	}
	return nil
}

func (r *stubRows) Err() error   { return r.err }
func (r *stubRows) Close() error { return nil }

type stubQueryer struct {
	responses map[string][][]any
	seq       map[string][][][]any
	seqIdx    map[string]int
	queries   []string
	args      [][]any
	err       error
}

func (q *stubQueryer) QueryContext(_ context.Context, sql string, args ...any) (db.Rows, error) {
	q.queries = append(q.queries, sql)
	q.args = append(q.args, append([]any(nil), args...))
	if q.err != nil {
		return nil, q.err
	}
	for k, batches := range q.seq {
		if strings.Contains(sql, k) {
			if q.seqIdx == nil {
				q.seqIdx = map[string]int{}
			}
			idx := q.seqIdx[k]
			q.seqIdx[k] = idx + 1
			if idx < len(batches) {
				return &stubRows{values: batches[idx]}, nil
			}
			return &stubRows{}, nil
		}
	}
	for k, vals := range q.responses {
		if strings.Contains(sql, k) {
			return &stubRows{values: vals}, nil
		}
	}
	return &stubRows{}, nil
}

func TestPostgresAdaptersDecodeWorkItemsAndRegressions(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	qWI := &stubQueryer{
		responses: map[string][][]any{
			"'work_item.record'": {
				{
					"fact-1", "jira:demo", "1.0.0",
					[]byte(`{"provider":"jira","provider_work_item_id":"1001","work_item_key":"DEMO-42","project_key":"DEMO","status_id":"3","status_name":"Done","assignee_present":true}`),
				},
			},
			"'work_item.status_metadata'": {
				{
					"fact-meta", "jira:demo", "1.0.0",
					[]byte(`{"provider":"jira","status_id":"3","status_name":"Done","status_category":"Done","status_category_key":"done"}`),
				},
			},
		},
	}
	items, err := NewPostgresWorkItemReader(qWI).ListWorkItems(context.Background(), remediation.WorkItemFilter{
		ScopeIDs:   []string{"jira:demo"},
		ProjectKey: "DEMO",
		Limit:      10,
	})
	if err != nil {
		t.Fatalf("ListWorkItems err = %v", err)
	}
	if len(items) != 1 || items[0].WorkItemKey != "DEMO-42" || items[0].StatusCategory != "Done" {
		t.Fatalf("unexpected work items: %+v", items)
	}

	qRegr := &stubQueryer{
		responses: map[string][][]any{
			"finding_kind": {
				{
					"aws:123456789012:us-east-1", now,
					[]byte(`{"arn":"arn:aws:ec2:us-east-1:123456789012:launch-template/lt-0123456789abcdef0","evidence":[{"key":"regression_reason","value":"older_ami_creation_date"},{"key":"prior_ami_id","value":"ami-0new"},{"key":"current_ami_id","value":"ami-0old"},{"key":"linked_git_repo_id","value":"repository:infra-live"}]}`),
				},
			},
		},
	}
	regs, err := NewPostgresRegressionReader(qRegr).ListAMIRegressions(context.Background(), remediation.RegressionFilter{
		AccountID: "123456789012",
		Region:    "us-east-1",
		Limit:     10,
	})
	if err != nil {
		t.Fatalf("ListAMIRegressions err = %v", err)
	}
	if len(regs) != 1 || regs[0].LaunchTemplateID != "lt-0123456789abcdef0" || regs[0].PreviousAMIID != "ami-0new" || regs[0].RegressedAMIID != "ami-0old" || regs[0].RepositoryID != "repository:infra-live" {
		t.Fatalf("unexpected regressions: %+v", regs)
	}

	// Unattributed links (both provider_work_item_id and work_item_key blank) and
	// links belonging to other tickets must NOT contaminate unrelated tickets.
	qLinks := &stubQueryer{
		responses: map[string][][]any{
			"'work_item.record'": {
				{
					"fact-a", "jira:demo", "1.0.0",
					[]byte(`{"provider":"jira","provider_work_item_id":"1001","work_item_key":"DEMO-1","project_key":"DEMO","status_name":"Open"}`),
				},
				{
					"fact-b", "jira:demo", "1.0.0",
					[]byte(`{"provider":"jira","provider_work_item_id":"1002","work_item_key":"DEMO-2","project_key":"DEMO","status_name":"Open"}`),
				},
			},
			"'work_item.external_link'": {
				{
					"link-unattributed", "jira:demo", "1.0.0",
					[]byte(`{"provider":"jira","linked_repository_id":"repository:leaked-unattributed"}`),
				},
				{
					"link-other", "jira:demo", "1.0.0",
					[]byte(`{"provider":"jira","provider_work_item_id":"9999","work_item_key":"DEMO-999","linked_repository_id":"repository:other-ticket"}`),
				},
				{
					"link-1", "jira:demo", "1.0.0",
					[]byte(`{"provider":"jira","provider_work_item_id":"1001","work_item_key":"DEMO-1","linked_repository_id":"repository:demo-1-repo"}`),
				},
			},
		},
	}
	linkItems, err := NewPostgresWorkItemReader(qLinks).ListWorkItems(context.Background(), remediation.WorkItemFilter{
		ScopeIDs: []string{"jira:demo"},
		Limit:    10,
	})
	if err != nil {
		t.Fatalf("ListWorkItems(links) err = %v", err)
	}
	if len(linkItems) != 2 {
		t.Fatalf("got %d items, want 2", len(linkItems))
	}
	if len(linkItems[0].LinkedRepositoryIDs) != 1 || linkItems[0].LinkedRepositoryIDs[0] != "repository:demo-1-repo" {
		t.Fatalf("DEMO-1 linked repos = %v, want [repository:demo-1-repo]", linkItems[0].LinkedRepositoryIDs)
	}
	if len(linkItems[1].LinkedRepositoryIDs) != 0 {
		t.Fatalf("DEMO-2 contaminated with linked repos = %v, want empty", linkItems[1].LinkedRepositoryIDs)
	}
	linkSQL := ""
	for _, q := range qLinks.queries {
		if strings.Contains(q, "'work_item.external_link'") {
			linkSQL = q
		}
	}
	if !strings.Contains(linkSQL, "provider_work_item_id") || !strings.Contains(linkSQL, "work_item_key") {
		t.Fatalf("external_link SQL must filter by loaded page IDs/keys:\n%s", linkSQL)
	}

	// Malformed work_item.record rows must not shrink len(out) < limit and cut off pagination.
	qMalformed := &stubQueryer{
		seq: map[string][][][]any{
			"'work_item.record'": {
				{
					{"fact-1", "jira:demo", "1.0.0", []byte(`{"provider":"jira","provider_work_item_id":"1","work_item_key":"DEMO-1","project_key":"DEMO"}`)},
					{"fact-bad-json", "jira:demo", "1.0.0", []byte(`{not-json`)},
					{"fact-bad-schema", "jira:demo", "1.0.0", []byte(`{"provider":"jira"}`)},
				},
				{
					{"fact-2", "jira:demo", "1.0.0", []byte(`{"provider":"jira","provider_work_item_id":"2","work_item_key":"DEMO-2","project_key":"DEMO"}`)},
				},
			},
		},
	}
	refilled, err := NewPostgresWorkItemReader(qMalformed).ListWorkItems(context.Background(), remediation.WorkItemFilter{
		ScopeIDs: []string{"jira:demo"},
		Limit:    2,
	})
	if err != nil {
		t.Fatalf("ListWorkItems(malformed refill) err = %v", err)
	}
	if len(refilled) != 2 || refilled[0].WorkItemKey != "DEMO-1" || refilled[1].WorkItemKey != "DEMO-2" {
		t.Fatalf("expected refill past malformed rows to return 2 valid items, got %+v", refilled)
	}

	// Regression reader escapes LIKE wildcards and pushes region-only SQL predicate.
	qLike := &stubQueryer{}
	if _, err := NewPostgresRegressionReader(qLike).ListAMIRegressions(context.Background(), remediation.RegressionFilter{
		AccountID: `123%456_789\0`,
		Limit:     10,
	}); err != nil {
		t.Fatalf("ListAMIRegressions(like escape) err = %v", err)
	}
	if !strings.Contains(qLike.queries[0], `ESCAPE '\'`) {
		t.Fatalf("expected ESCAPE clause in SQL:\n%s", qLike.queries[0])
	}
	if gotArg, _ := qLike.args[0][1].(string); gotArg != `aws:123\%456\_789\\0:%` {
		t.Fatalf("escaped LIKE arg = %q, want %q", gotArg, `aws:123\%456\_789\\0:%`)
	}

	qRegionOnly := &stubQueryer{}
	if _, err := NewPostgresRegressionReader(qRegionOnly).ListAMIRegressions(context.Background(), remediation.RegressionFilter{
		Region: "us-west-2",
		Limit:  10,
	}); err != nil {
		t.Fatalf("ListAMIRegressions(region only) err = %v", err)
	}
	if !strings.Contains(qRegionOnly.queries[0], "fr.scope_id LIKE") || !strings.Contains(qRegionOnly.queries[0], `ESCAPE '\'`) {
		t.Fatalf("region-only filter must push LIKE predicate into SQL:\n%s", qRegionOnly.queries[0])
	}
}

func TestPostgresWorkItemReaderSignalsMetadataAndLinkTruncation(t *testing.T) {
	t.Parallel()

	q := &stubQueryer{
		responses: map[string][][]any{
			"'work_item.record'": {
				{"fact-1", "jira:demo", "1.0.0", []byte(`{"provider":"jira","provider_work_item_id":"1001","work_item_key":"DEMO-1","project_key":"DEMO","status_id":"st-1"}`)},
			},
			"'work_item.status_metadata'": {
				{"meta-1", "jira:demo", "1.0.0", []byte(`{"provider":"jira","status_id":"st-1","status_name":"Done","status_category":"done"}`)},
				{"meta-2", "jira:demo", "1.0.0", []byte(`{"provider":"jira","status_id":"st-2","status_name":"Open","status_category":"todo"}`)},
			},
			"'work_item.external_link'": {
				{"link-1", "jira:demo", "1.0.0", []byte(`{"provider":"jira","provider_work_item_id":"1001","work_item_key":"DEMO-1","linked_repository_id":"repository:a"}`)},
				{"link-2", "jira:demo", "1.0.0", []byte(`{"provider":"jira","provider_work_item_id":"1001","work_item_key":"DEMO-1","linked_repository_id":"repository:b"}`)},
			},
		},
	}
	reader := NewPostgresWorkItemReader(q)
	reader.maxMetadataRows = 1
	reader.maxLinkRows = 1

	ctx, collector := withWorkItemTruncationCollector(context.Background())
	items, err := reader.ListWorkItems(ctx, remediation.WorkItemFilter{ScopeIDs: []string{"jira:demo"}, Limit: 5})
	if err != nil {
		t.Fatalf("ListWorkItems() err = %v", err)
	}
	if len(items) != 1 || len(items[0].LinkedRepositoryIDs) != 1 {
		t.Fatalf("expected 1 item with 1 capped link, got %+v", items)
	}
	reasons := collector.Reasons()
	if len(reasons) != 2 || reasons[0] != truncationReasonWorkItemMetadata || reasons[1] != truncationReasonWorkItemLinks {
		t.Fatalf("truncation reasons = %v, want [%s %s]", reasons, truncationReasonWorkItemMetadata, truncationReasonWorkItemLinks)
	}
	var report remediation.ProgressReport
	report.Truth.BaselineAvailable = true
	report.Truth.WorkItemsEvaluated = true
	report.Truth.RegressionsEvaluated = true
	report.Truth.TruncationReasons = reasons
	omissions := buildOmissions(report)
	if len(omissions) != 2 || omissions[0].Detail != truncationReasonWorkItemMetadata || omissions[1].Detail != truncationReasonWorkItemLinks {
		t.Fatalf("buildOmissions() = %+v, want both work_item truncation omissions", omissions)
	}
}

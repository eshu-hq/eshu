// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	pgfake "github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
)

// currentRow is one staged work_items_current row in the read projection's
// column order.
func currentRow(scope, id, gen string, token int64, obs time.Time, externalLinks string) []any {
	return []any{
		scope, "jira", id, "PROJ-" + id,
		gen, token, obs, "fact-" + id,
		"PROJ", "Project", "Bug", "Open", "High",
		"", "Fix login", "https://jira.example.com/browse/PROJ-" + id, "PROJ-1", "",
		"", "", `["auth"]`, `[]`, `[]`,
		`[]`, `[{"link_type":"Blocks","direction":"outward","target_work_item_key":"PROJ-9"}]`, `["repo-1"]`,
		externalLinks,
		sql.NullTime{Time: t0, Valid: true},
		sql.NullTime{},
		sql.NullTime{},
	}
}

func TestListCurrentReadsStoredRowsWithTheirOwnFence(t *testing.T) {
	t.Parallel()
	fdb := &pgfake.ExecQueryer{QueryResponses: []pgfake.Rows{{Data: [][]any{
		currentRow("scope-a", "7", "gen-old", 4, t0, `[{"sanitized_url":"https://pd.example.com/incidents/P1","url_fingerprint":"sha256:abc"}]`),
	}}}}
	got, err := readmodel.NewStore(fdb).ListCurrent(context.Background(), "scope-a", []readmodel.Key{
		{Provider: "jira", ProviderWorkItemID: "7"}, {Provider: "jira", ProviderWorkItemID: "7"},
	})
	if err != nil {
		t.Fatalf("ListCurrent() error = %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("ListCurrent() = %d rows, want 1", len(got))
	}
	row := got[0]
	if row.ScopeID != "scope-a" || row.GenerationID != "gen-old" || row.Token != 4 || !row.ObservedAt.Equal(t0) {
		t.Fatalf("row fence = %+v scope %q, want the stored row's own fence", row.Fence, row.ScopeID)
	}
	if row.ParentKey != "PROJ-1" || len(row.IssueLinks) != 1 || row.IssueLinks[0].Direction != "outward" {
		t.Fatalf("row links = parent %q issue links %+v", row.ParentKey, row.IssueLinks)
	}
	if len(row.ExternalLinks) != 1 || row.ExternalLinks[0].URLFingerprint != "sha256:abc" {
		t.Fatalf("external links = %+v, want url_fingerprint decoded", row.ExternalLinks)
	}
	if len(row.Labels) != 1 || row.Labels[0] != "auth" || len(row.LinkedRepositoryIDs) != 1 {
		t.Fatalf("arrays = labels %v repos %v", row.Labels, row.LinkedRepositoryIDs)
	}
	if row.CreatedAt == nil || row.UpdatedAt != nil {
		t.Fatalf("times = created %v updated %v", row.CreatedAt, row.UpdatedAt)
	}
	if len(fdb.Queries) != 1 {
		t.Fatalf("queries = %d, want 1", len(fdb.Queries))
	}
	q := fdb.Queries[0]
	if !strings.Contains(q.Query, "w.scope_id = $1") || q.Args[0] != "scope-a" {
		t.Fatalf("query not scoped: %s %v", q.Query, q.Args)
	}
	if ids, ok := q.Args[2].(array.StringArray); !ok || len(ids) != 1 {
		t.Fatalf("key args = %#v, want one deduplicated id", q.Args[2])
	}
}

func TestListCurrentWithNoKeysMakesNoQuery(t *testing.T) {
	t.Parallel()
	fdb := &pgfake.ExecQueryer{}
	got, err := readmodel.NewStore(fdb).ListCurrent(context.Background(), "scope-a", nil)
	if err != nil || got != nil || len(fdb.Queries) != 0 {
		t.Fatalf("ListCurrent(nil) = %v, %v with %d queries", got, err, len(fdb.Queries))
	}
}

func TestListByLinkFingerprintsSeeksEachFingerprintAcrossScopes(t *testing.T) {
	t.Parallel()
	fdb := &pgfake.ExecQueryer{QueryResponses: []pgfake.Rows{{Data: [][]any{
		currentRow("scope-a", "7", "g1", 1, t0, `[{"url_fingerprint":"sha256:abc"}]`),
		currentRow("scope-b", "8", "g2", 1, t0, `[{"url_fingerprint":"sha256:def"}]`),
	}}}}
	got, err := readmodel.NewStore(fdb).ListByLinkFingerprints(context.Background(), []string{" sha256:def ", "", "sha256:abc", "sha256:abc"})
	if err != nil {
		t.Fatalf("ListByLinkFingerprints() error = %v", err)
	}
	if len(got) != 2 || got[0].ScopeID != "scope-a" || got[1].ScopeID != "scope-b" {
		t.Fatalf("rows = %+v", got)
	}
	q := fdb.Queries[0]
	if !strings.Contains(q.Query, "@> jsonb_build_array(jsonb_build_object('url_fingerprint', fp.value))") {
		t.Fatalf("query does not use the containment seek: %s", q.Query)
	}
	fps, ok := q.Args[0].(array.StringArray)
	if !ok || strings.Join(fps, ",") != "sha256:abc,sha256:def" {
		t.Fatalf("fingerprint args = %#v, want trimmed, deduplicated, sorted", q.Args[0])
	}
}

func TestListByLinkFingerprintsWithOnlyBlanksMakesNoQuery(t *testing.T) {
	t.Parallel()
	fdb := &pgfake.ExecQueryer{}
	got, err := readmodel.NewStore(fdb).ListByLinkFingerprints(context.Background(), []string{" ", ""})
	if err != nil || got != nil || len(fdb.Queries) != 0 {
		t.Fatalf("ListByLinkFingerprints(blanks) = %v, %v with %d queries", got, err, len(fdb.Queries))
	}
}

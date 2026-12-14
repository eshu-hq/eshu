// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
)

var t0 = time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)

func item(id string, gen string, token int64, obs time.Time) readmodel.WorkItem {
	return readmodel.WorkItem{
		Fence:       fenced.Fence{GenerationID: gen, Token: token, ObservedAt: obs},
		Key:         readmodel.Key{Provider: "jira", ProviderWorkItemID: id},
		WorkItemKey: "PROJ-" + id,
		ProjectKey:  "PROJ",
		Summary:     "Fix login",
		Labels:      []string{"auth"},
	}
}

type plainDB struct{}

func (plainDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("unexpected query")
}

func (plainDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected exec")
}

func TestUpsertRequiresTransactionalDatabase(t *testing.T) {
	t.Parallel()
	_, err := readmodel.NewStore(plainDB{}).Upsert(context.Background(), readmodel.Write{ScopeID: "s", GenerationID: "g"})
	if !errors.Is(err, fenced.ErrTransactionRequired) {
		t.Fatalf("err = %v, want ErrTransactionRequired", err)
	}
}

func TestUpsertRejectsInvalidWritesBeforeTouchingTheDatabase(t *testing.T) {
	t.Parallel()
	cases := map[string]readmodel.Write{
		"missing generation": {ScopeID: "s"},
		"blank provider id": {ScopeID: "s", GenerationID: "g", Items: []readmodel.WorkItem{
			{Fence: fenced.Fence{Token: 1, ObservedAt: t0}, Key: readmodel.Key{Provider: "jira"}, WorkItemKey: "P-1"},
		}},
		"blank work item key": {ScopeID: "s", GenerationID: "g", Items: []readmodel.WorkItem{
			{Fence: fenced.Fence{Token: 1, ObservedAt: t0}, Key: readmodel.Key{Provider: "jira", ProviderWorkItemID: "1"}},
		}},
		"zero observed_at": {ScopeID: "s", GenerationID: "g", Items: []readmodel.WorkItem{item("1", "", 1, time.Time{})}},
		"blank deletion key": {ScopeID: "s", GenerationID: "g", Deletions: []readmodel.Deletion{
			{Fence: fenced.Fence{Token: 1, ObservedAt: t0}, Key: readmodel.Key{Provider: "jira"}},
		}},
	}
	for name, write := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			database := &fake.DB{}
			if _, err := readmodel.NewStore(database).Upsert(context.Background(), write); err == nil {
				t.Fatal("Upsert accepted an invalid write")
			}
			if len(database.Statements) != 0 {
				t.Fatalf("invalid write touched the database: %d statements", len(database.Statements))
			}
		})
	}
}

// TestUpsertBindsEachRowsOwnGeneration proves a retained fact from an older
// generation binds its own generation_id (#12769), while a fact with no
// generation binds the write's.
func TestUpsertBindsEachRowsOwnGeneration(t *testing.T) {
	t.Parallel()
	database := &fake.DB{}
	res, err := readmodel.NewStore(database).Upsert(context.Background(), readmodel.Write{
		ScopeID: "scope", GenerationID: "gen-2",
		Items: []readmodel.WorkItem{item("2", "", 1, t0), item("1", "gen-1", 4, t0.Add(-time.Hour))},
	})
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if res.Upserted != 2 || res.Superseded {
		t.Fatalf("result = %+v", res)
	}
	upserts := database.Executed("INSERT INTO work_items_current")
	if len(upserts) != 1 {
		t.Fatalf("upsert statements = %d, want 1", len(upserts))
	}
	args := upserts[0].Args
	ids := args[2].(array.StringArray)
	gens := args[4].(array.StringArray)
	if strings.Join(ids, ",") != "1,2" || strings.Join(gens, ",") != "gen-1,gen-2" {
		t.Fatalf("ids=%v generations=%v, want sorted keys with own generations", ids, gens)
	}
	if !strings.Contains(upserts[0].Query, `COLLATE "C"`) {
		t.Fatal("upsert is not generation-aware fenced")
	}
	if database.Commits != 1 {
		t.Fatalf("commits = %d", database.Commits)
	}
}

func TestUpsertKeepsWinningDuplicate(t *testing.T) {
	t.Parallel()
	database := &fake.DB{}
	stale := item("1", "g", 1, t0)
	stale.Status = "Open"
	fresh := item("1", "g", 2, t0)
	fresh.Status = "Done"
	if _, err := readmodel.NewStore(database).Upsert(context.Background(), readmodel.Write{
		ScopeID: "s", GenerationID: "g", Items: []readmodel.WorkItem{fresh, stale},
	}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	args := database.Executed("INSERT INTO work_items_current")[0].Args
	if status := args[10].(array.StringArray); len(status) != 1 || status[0] != "Done" {
		t.Fatalf("status = %v, want the higher-token duplicate", status)
	}
}

func TestUpsertSupersededWritesNothing(t *testing.T) {
	t.Parallel()
	database := &fake.DB{ActiveGeneration: "gen-new"}
	res, err := readmodel.NewStore(database).Upsert(context.Background(), readmodel.Write{
		ScopeID: "s", GenerationID: "gen-old", Items: []readmodel.WorkItem{item("1", "", 1, t0)},
	})
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if !res.Superseded || res.StaleSkipped != 1 || res.Upserted != 0 {
		t.Fatalf("result = %+v", res)
	}
	if len(database.Executed("INSERT INTO")) != 0 {
		t.Fatal("superseded write executed an upsert")
	}
}

func TestUpsertTombstoneDeletesUnderFence(t *testing.T) {
	t.Parallel()
	database := &fake.DB{}
	res, err := readmodel.NewStore(database).Upsert(context.Background(), readmodel.Write{
		ScopeID: "s", GenerationID: "g",
		Deletions: []readmodel.Deletion{{Fence: fenced.Fence{Token: 3, ObservedAt: t0}, Key: readmodel.Key{Provider: "jira", ProviderWorkItemID: "9"}}},
	})
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	deletes := database.Executed("DELETE FROM work_items_current")
	if len(deletes) != 1 || res.Deleted != 1 {
		t.Fatalf("deletes=%d result=%+v", len(deletes), res)
	}
	args := deletes[0].Args
	if args[0] != "s" || args[3].(array.StringArray)[0] != "g" || args[4].(array.StringArray)[0] != "3" {
		t.Fatalf("delete args = %v", args)
	}
}

func TestUpsertEncodesJSONAndArrays(t *testing.T) {
	t.Parallel()
	database := &fake.DB{}
	w := item("1", "", 1, t0)
	updated := t0.Add(-time.Minute)
	w.UpdatedAt = &updated
	w.IssueLinks = []readmodel.IssueLink{{LinkType: "blocks", Direction: "outward", TargetWorkItemKey: "PROJ-2"}}
	w.ExternalLinks = []readmodel.ExternalLink{{Relationship: "mentioned in", LinkedRepositoryID: "repo-1"}}
	w.LinkedRepositoryIDs = []string{"repo-1"}
	if _, err := readmodel.NewStore(database).Upsert(context.Background(), readmodel.Write{ScopeID: "s", GenerationID: "g", Items: []readmodel.WorkItem{w}}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	args := database.Executed("INSERT INTO work_items_current")[0].Args
	cell := func(i int) string { return args[i].(array.StringArray)[0] }
	if cell(19) != `["auth"]` || cell(20) != "[]" || cell(24) != `["repo-1"]` {
		t.Fatalf("arrays labels=%s components=%s linked=%s", cell(19), cell(20), cell(24))
	}
	if cell(23) != `[{"link_type":"blocks","direction":"outward","target_work_item_key":"PROJ-2"}]` {
		t.Fatalf("issue_links = %s", cell(23))
	}
	if cell(25) != `[{"relationship":"mentioned in","linked_repository_id":"repo-1"}]` {
		t.Fatalf("external_links = %s", cell(25))
	}
	if cell(26) != "" || cell(27) != "2026-12-14T00:59:00Z" {
		t.Fatalf("created=%q updated=%q", cell(26), cell(27))
	}
}

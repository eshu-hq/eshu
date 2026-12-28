// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	repositoryidentity "github.com/eshu-hq/eshu/go/internal/contract/repo/identity"
	"github.com/eshu-hq/eshu/go/internal/graph"
)

// TestRepositoryNormalizedRemoteURLRowsUseTheWriterNormalizer proves each
// candidate gets the value the canonical Repository upsert would write, from
// the same repositoryidentity.NormalizeRemoteURL call, and that a remote that
// normalizes to the empty string is skipped (left null) and counted rather
// than written as "".
func TestRepositoryNormalizedRemoteURLRowsUseTheWriterNormalizer(t *testing.T) {
	t.Parallel()

	page := []map[string]any{
		{"id": "repository:a", "remote_url": "https://github.com/org/repo"},
		{"id": "repository:b", "remote_url": "https://github.com/Org/Repo.git"},
		{"id": "repository:c", "remote_url": "git@github.com:Org/Repo.git"},
		{"id": "repository:d", "remote_url": "   "},
		{"id": "repository:e", "remote_url": "/"},
	}
	rows, lastID, skipped, err := buildRepositoryNormalizedRemoteURLRows(page)
	if err != nil {
		t.Fatalf("buildRepositoryNormalizedRemoteURLRows() error = %v", err)
	}
	if lastID != "repository:e" {
		t.Errorf("lastID = %q, want repository:e: the cursor must pass skipped rows too", lastID)
	}
	if skipped != 2 {
		t.Errorf("skipped = %d, want 2 (whitespace and bare slash normalize to \"\")", skipped)
	}
	want := []struct{ id, raw, normalized string }{
		{"repository:a", "https://github.com/org/repo", "https://github.com/org/repo"},
		{"repository:b", "https://github.com/Org/Repo.git", "https://github.com/org/repo"},
		{"repository:c", "git@github.com:Org/Repo.git", "https://github.com/org/repo"},
	}
	if len(rows) != len(want) {
		t.Fatalf("rows = %v, want %d rows", rows, len(want))
	}
	for i, w := range want {
		row, ok := rows[i].(map[string]any)
		if !ok {
			t.Fatalf("rows[%d] type = %T, want map[string]any", i, rows[i])
		}
		if row["id"] != w.id || row["remote_url"] != w.raw || row["normalized_remote_url"] != w.normalized {
			t.Errorf("rows[%d] = %v, want id=%s remote_url=%s normalized_remote_url=%s", i, row, w.id, w.raw, w.normalized)
		}
		if got := repositoryidentity.NormalizeRemoteURL(w.raw); got != w.normalized {
			t.Errorf("NormalizeRemoteURL(%q) = %q, want %q: the backfill must match the writer", w.raw, got, w.normalized)
		}
	}
}

// TestRepositoryNormalizedRemoteURLRowsRefuseAPageWithoutAnID proves a row
// the cursor cannot advance past fails the backfill instead of looping or
// silently dropping the rest of the page.
func TestRepositoryNormalizedRemoteURLRowsRefuseAPageWithoutAnID(t *testing.T) {
	t.Parallel()

	_, _, _, err := buildRepositoryNormalizedRemoteURLRows([]map[string]any{{"remote_url": "https://github.com/org/repo"}})
	if err == nil {
		t.Fatal("buildRepositoryNormalizedRemoteURLRows() error = nil, want a refusal for a row without a string id")
	}
}

// TestRepositoryNormalizedRemoteURLRowsSkipANonStringRemote proves a
// remote_url that is not a string is counted as unnormalizable, not written.
func TestRepositoryNormalizedRemoteURLRowsSkipANonStringRemote(t *testing.T) {
	t.Parallel()

	rows, lastID, skipped, err := buildRepositoryNormalizedRemoteURLRows([]map[string]any{{"id": "repository:x", "remote_url": int64(7)}})
	if err != nil {
		t.Fatalf("error = %v", err)
	}
	if len(rows) != 0 || skipped != 1 || lastID != "repository:x" {
		t.Fatalf("rows=%v skipped=%d lastID=%q, want no rows, 1 skipped, cursor repository:x", rows, skipped, lastID)
	}
}

// TestRepositoryNormalizedRemoteURLCypherShape pins the keyset read and the
// compare-and-set write: the read seeks the Repository id constraint in id
// order with a bounded page, and the write only fills a still-null property
// on a node whose remote_url has not changed since the read, so a projector
// that wrote the node in between always wins. No evidence_source filter.
func TestRepositoryNormalizedRemoteURLCypherShape(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"MATCH (r:Repository)",
		"WHERE r.id > $after",
		"r.normalized_remote_url IS NULL",
		"r.remote_url IS NOT NULL",
		"r.remote_url <> ''",
		"RETURN r.id AS id, r.remote_url AS remote_url",
		"ORDER BY r.id",
		"LIMIT $limit",
	} {
		if !strings.Contains(repositoryNormalizedRemoteURLReadCypher, want) {
			t.Errorf("read Cypher missing %q:\n%s", want, repositoryNormalizedRemoteURLReadCypher)
		}
	}
	wantWrite := "UNWIND $rows AS row\n" +
		"MATCH (r:Repository {id: row.id})\n" +
		"WHERE r.normalized_remote_url IS NULL AND r.remote_url = row.remote_url\n" +
		"SET r.normalized_remote_url = row.normalized_remote_url\n" +
		"RETURN count(r) AS updated"
	if repositoryNormalizedRemoteURLWriteCypher != wantWrite {
		t.Errorf("write Cypher =\n%s\nwant\n%s", repositoryNormalizedRemoteURLWriteCypher, wantWrite)
	}
	for _, stmt := range []string{repositoryNormalizedRemoteURLReadCypher, repositoryNormalizedRemoteURLWriteCypher} {
		if strings.Contains(stmt, "evidence_source") {
			t.Errorf("statement filters on evidence_source; every Repository needs the property:\n%s", stmt)
		}
	}
}

// pagedRepositoryRunner answers the backfill read with id-ordered pages of a
// fixed Repository set, honoring $after and $limit, and records each write.
type pagedRepositoryRunner struct {
	repos    []map[string]any
	reads    []map[string]any
	writes   [][]any
	casMiss  int
	readErr  error
	writeErr error
}

func (r *pagedRepositoryRunner) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	switch cypher {
	case repositoryNormalizedRemoteURLReadCypher:
		r.reads = append(r.reads, params)
		if r.readErr != nil {
			return nil, r.readErr
		}
		after, _ := params["after"].(string)
		limit, _ := params["limit"].(int64)
		var page []map[string]any
		for _, repo := range r.repos {
			if repo["id"].(string) > after && int64(len(page)) < limit {
				page = append(page, repo)
			}
		}
		return page, nil
	case repositoryNormalizedRemoteURLWriteCypher:
		if r.writeErr != nil {
			return nil, r.writeErr
		}
		rows, _ := params["rows"].([]any)
		r.writes = append(r.writes, rows)
		updated := int64(len(rows) - r.casMiss)
		r.casMiss = 0
		return []map[string]any{{"updated": updated}}, nil
	}
	return nil, fmt.Errorf("unexpected statement %q", cypher)
}

// TestBackfillRepositoryNormalizedRemoteURLsPagesByIDAndLogsCounts proves the
// backfill reads bounded pages keyed by the last id of the previous page,
// stops after the first short page, writes only normalizable rows, and logs
// scanned, set, skipped, and compare-and-set misses.
func TestBackfillRepositoryNormalizedRemoteURLsPagesByIDAndLogsCounts(t *testing.T) {
	t.Parallel()

	runner := &pagedRepositoryRunner{casMiss: 1, repos: []map[string]any{
		{"id": "repository:1", "remote_url": "https://github.com/org/one.git"},
		{"id": "repository:2", "remote_url": "git@github.com:org/two.git"},
		{"id": "repository:3", "remote_url": " "},
		{"id": "repository:4", "remote_url": "https://github.com/org/four"},
		{"id": "repository:5", "remote_url": "https://github.com/org/five"},
	}}
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	if err := backfillRepositoryNormalizedRemoteURLsPaged(context.Background(), runner, logger, 2); err != nil {
		t.Fatalf("backfill error = %v", err)
	}
	wantAfter := []string{"", "repository:2", "repository:4"}
	if len(runner.reads) != len(wantAfter) {
		t.Fatalf("reads = %v, want %d pages", runner.reads, len(wantAfter))
	}
	for i, want := range wantAfter {
		if runner.reads[i]["after"] != want || runner.reads[i]["limit"] != int64(2) {
			t.Errorf("read %d params = %v, want after=%q limit=2", i, runner.reads[i], want)
		}
	}
	if len(runner.writes) != 3 || len(runner.writes[0]) != 2 || len(runner.writes[1]) != 1 || len(runner.writes[2]) != 1 {
		t.Fatalf("writes = %v, want pages of 2, 1 (repository:3 skipped), and 1 rows", runner.writes)
	}
	for _, want := range []string{
		"bootstrap.graph.repository_normalized_remote_url.backfilled",
		`"scanned":5`, `"set":3`, `"skipped_unnormalizable":1`, `"cas_skipped":1`, `"pages":3`, `"page_size":2`,
	} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("logs missing %s: %s", want, logs.String())
		}
	}
}

// TestBackfillRepositoryNormalizedRemoteURLsDropsOversizedIndexKeys proves
// the write goes through graph.GuardIndexKeyWrites like every production
// writer: a normalized value over graph.MaxIndexKeyBytes would make Neo4j
// reject the whole page on every rerun, so that row is dropped, left null,
// and counted, and the rest of the page is still written.
func TestBackfillRepositoryNormalizedRemoteURLsDropsOversizedIndexKeys(t *testing.T) {
	t.Parallel()

	runner := &pagedRepositoryRunner{repos: []map[string]any{
		{"id": "repository:1", "remote_url": "https://github.com/org/" + strings.Repeat("a", graph.MaxIndexKeyBytes)},
		{"id": "repository:2", "remote_url": "https://github.com/org/two"},
	}}
	var logs bytes.Buffer
	if err := backfillRepositoryNormalizedRemoteURLsPaged(context.Background(), runner, slog.New(slog.NewJSONHandler(&logs, nil)), 10); err != nil {
		t.Fatalf("backfill error = %v", err)
	}
	if len(runner.writes) != 1 || len(runner.writes[0]) != 1 {
		t.Fatalf("writes = %d pages, want one page with only repository:2", len(runner.writes))
	}
	if row, _ := runner.writes[0][0].(map[string]any); row["id"] != "repository:2" {
		t.Fatalf("written row = %v, want repository:2", row)
	}
	for _, want := range []string{`"skipped_oversized":1`, `"set":1`, `"scanned":2`} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("logs missing %s: %s", want, logs.String())
		}
	}
}

// TestBackfillRepositoryNormalizedRemoteURLsWrapsStatementErrors proves a
// failed read or write returns an error that names the stage and still
// unwraps to its cause, so the run leaves the marker unset.
func TestBackfillRepositoryNormalizedRemoteURLsWrapsStatementErrors(t *testing.T) {
	t.Parallel()

	cause := errors.New("leader switch")
	repos := []map[string]any{{"id": "repository:1", "remote_url": "https://github.com/org/one"}}
	for _, tc := range []struct {
		name   string
		runner *pagedRepositoryRunner
		stage  string
	}{
		{"read", &pagedRepositoryRunner{repos: repos, readErr: cause}, "read"},
		{"write", &pagedRepositoryRunner{repos: repos, writeErr: cause}, "write"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := backfillRepositoryNormalizedRemoteURLsPaged(context.Background(), tc.runner, slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)), 10)
			if !errors.Is(err, cause) {
				t.Fatalf("error = %v, want it to wrap %v", err, cause)
			}
			if !strings.Contains(err.Error(), "repository normalized_remote_url backfill "+tc.stage) {
				t.Fatalf("error = %q, want the %s stage named", err.Error(), tc.stage)
			}
		})
	}
}

// TestRunBackfillsRepositoryNormalizedRemoteURLBeforeTheMarker proves the
// phase placement: a failed backfill read after the graph DDL and the Module
// migration leaves the schema marker unset, so the next bootstrap reruns it.
func TestRunBackfillsRepositoryNormalizedRemoteURLBeforeTheMarker(t *testing.T) {
	t.Parallel()

	var events []string
	var logs bytes.Buffer
	runner := &fakeGraphRunner{events: &events, repoURLErr: errors.New("connection reset")}
	db, err := runWithGraphRunner(t, "neo4j", runner, &events, &logs)
	if err == nil || !strings.Contains(err.Error(), "repository normalized_remote_url backfill read") {
		t.Fatalf("run() error = %v, want the backfill read error", err)
	}
	if markerWritten(db) {
		t.Fatal("schema marker written after a failed Repository normalized_remote_url backfill")
	}
	if got := strings.Join(events, ","); !strings.HasSuffix(got, "module_verify,repo_url_read") {
		t.Fatalf("events = %s, want the backfill read last, after the Module migration verify", got)
	}
}

// TestAdoptionCannotMarkBeforeTheRepositoryBackfill proves the adoption path,
// which skips the graph DDL, still runs the backfill before its marker.
func TestAdoptionCannotMarkBeforeTheRepositoryBackfill(t *testing.T) {
	t.Parallel()

	var events []string
	db, ddl, err := runNeo4jAdoption(t, &fakeGraphRunner{events: &events, repoURLErr: errors.New("leader switch")}, &events)
	if err == nil || !strings.Contains(err.Error(), "repository normalized_remote_url backfill read: leader switch") {
		t.Fatalf("run() error = %v, want the backfill read error", err)
	}
	if ddl {
		t.Fatal("adoption applied DDL")
	}
	if markerWritten(db) {
		t.Fatalf("adoption wrote the schema marker before the Repository backfill; events = %v", events)
	}
}

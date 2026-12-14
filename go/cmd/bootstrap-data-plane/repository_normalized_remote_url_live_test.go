// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package main

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

// repositoryURLBackfillLiveEnv opts in to the backfill live test on a
// developer backend. The backfill is global by design -- it reads every
// Repository in the database -- so point it only at a disposable Neo4j. The
// live-backend CI runner gives each ledger file a fresh backend and exports
// ESHU_LIVE_GRAPH_BACKEND, which also enables the test.
const repositoryURLBackfillLiveEnv = "ESHU_REPOSITORY_NORMALIZED_REMOTE_URL_BACKFILL_LIVE"

const repoURLLivePrefix = "repourl12263-"

// TestLiveRepositoryNormalizedRemoteURLBackfill seeds Repository nodes the
// way a pre-#12263 projector leaves them and runs the bootstrap backfill
// twice with a page size of 2, so it crosses page boundaries:
//   - an HTTPS remote with a .git suffix and mixed case, and an SCP remote,
//     which must get the writer's normalized form;
//   - a whitespace-only remote, which must stay null;
//   - a node that already has normalized_remote_url, which must keep it;
//   - a node with no remote_url, which must stay null.
//
// Before the backfill it runs the compare-and-set write with a stale
// remote_url and requires it to change nothing. The second backfill run must
// write nothing.
func TestLiveRepositoryNormalizedRemoteURLBackfill(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_DSN"))
	database := strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_DATABASE"))
	switch liveBackend := strings.TrimSpace(os.Getenv("ESHU_LIVE_GRAPH_BACKEND")); {
	case liveBackend != "":
		if liveBackend != "neo4j" {
			t.Skipf("ESHU_LIVE_GRAPH_BACKEND = %q; the backfill runs on Neo4j only", liveBackend)
		}
		dsn = strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
		database = strings.TrimSpace(os.Getenv("ESHU_LIVE_GRAPH_DATABASE"))
	case os.Getenv(repositoryURLBackfillLiveEnv) != "1":
		t.Skipf("set %s=1 and ESHU_CYPHER_BOLT_DSN to a disposable Neo4j to run", repositoryURLBackfillLiveEnv)
	}
	if dsn == "" {
		t.Skip("no Neo4j URI set")
	}
	if database == "" {
		database = "neo4j"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	driver, err := neo4jdriver.NewDriverWithContext(dsn, neo4jdriver.NoAuth())
	if err != nil {
		t.Fatalf("open driver: %v", err)
	}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	runner := &countingRunner{driver: driver, database: database}
	exec := func(cypher string, params map[string]any) []map[string]any {
		t.Helper()
		rows, err := runner.Run(ctx, cypher, params)
		if err != nil {
			t.Fatalf("%s: %v", cypher, err)
		}
		return rows
	}
	cleanup := func() {
		exec(`MATCH (r:Repository) WHERE r.id STARTS WITH $p DETACH DELETE r`, map[string]any{"p": repoURLLivePrefix})
	}
	cleanup()
	t.Cleanup(cleanup)

	exec(`CREATE (:Repository {id: $p + 'a', remote_url: 'https://github.com/Org/One.git'}),
	             (:Repository {id: $p + 'b', remote_url: 'git@github.com:org/two.git'}),
	             (:Repository {id: $p + 'c', remote_url: '   '}),
	             (:Repository {id: $p + 'd', remote_url: 'https://github.com/org/four', normalized_remote_url: 'https://keep.example/four'}),
	             (:Repository {id: $p + 'e'})`,
		map[string]any{"p": repoURLLivePrefix})

	stale := exec(repositoryNormalizedRemoteURLWriteCypher, map[string]any{"rows": []any{map[string]any{
		"id": repoURLLivePrefix + "a", "remote_url": "https://github.com/org/old", "normalized_remote_url": "https://github.com/org/old",
	}}})
	if n := firstRowInt(stale, "updated"); n != 0 {
		t.Fatalf("compare-and-set with a stale remote_url updated %d nodes, want 0", n)
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := backfillRepositoryNormalizedRemoteURLsPaged(ctx, runner, logger, 2); err != nil {
		t.Fatalf("first backfill: %v", err)
	}
	for _, tc := range []struct {
		id   string
		want any
	}{
		{"a", "https://github.com/org/one"},
		{"b", "https://github.com/org/two"},
		{"c", nil},
		{"d", "https://keep.example/four"},
		{"e", nil},
	} {
		rows := exec(`MATCH (r:Repository {id: $id}) RETURN r.normalized_remote_url AS v`, map[string]any{"id": repoURLLivePrefix + tc.id})
		if len(rows) != 1 {
			t.Fatalf("%s: %d rows, want 1", tc.id, len(rows))
		}
		if rows[0]["v"] != tc.want {
			t.Errorf("%s: normalized_remote_url = %v, want %v", tc.id, rows[0]["v"], tc.want)
		}
	}

	runner.writes = 0
	if err := backfillRepositoryNormalizedRemoteURLsPaged(ctx, runner, logger, 2); err != nil {
		t.Fatalf("second backfill: %v", err)
	}
	if runner.writes != 0 {
		t.Fatalf("second backfill wrote %d counters, want 0: the backfill must be idempotent", runner.writes)
	}
}

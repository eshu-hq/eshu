// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/package/registry"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// The graph recorder satisfies the port production graph stores take, so a
// probe can hand it to a store constructor with no adapter.
var _ querycontract.GraphQuery = (*audit.GraphRecorder)(nil)

// TestGraphRecorderAuditsAProductionGraphStore drives the production
// package-registry aggregate store through the graph recorder. The Cypher the
// recorder captures is the store's own, so the audit reports graph when a
// declaration omits it (RED) and nothing when it names it (GREEN), here and
// against the matrix's declaration of the capability the store serves.
func TestGraphRecorderAuditsAProductionGraphStore(t *testing.T) {
	const capability = "package_registry.packages.aggregate"
	recorder := &audit.GraphRecorder{}
	if _, err := registry.NewGraphAggregateStore(recorder).
		CountPackageRegistryPackages(context.Background(), registry.AggregateFilter{Ecosystem: "npm"}); err != nil {
		t.Fatalf("CountPackageRegistryPackages: %v", err)
	}
	reads := recorder.Reads()
	if len(reads) != 2 {
		t.Fatalf("recorded %d graph reads, want the count and the by-ecosystem read", len(reads))
	}
	for _, read := range reads {
		if !strings.Contains(read.Cypher, "MATCH (p:Package)") {
			t.Fatalf("recorded Cypher is not the store's: %q", read.Cypher)
		}
		if read.Params["ecosystem"] != "npm" {
			t.Fatalf("recorded params %v lost the store's ecosystem bind", read.Params)
		}
	}
	used := audit.ClassifyGraph(reads...)
	got := audit.Undeclared([]string{audit.StoreFactRecordsCollector}, used)
	if len(got) != 1 || got[0].Store != audit.StoreGraph {
		t.Fatalf("RED: a declaration without graph passed the audit; got %v", got)
	}
	if got := audit.Undeclared([]string{audit.StoreGraph}, used); len(got) != 0 {
		t.Fatalf("GREEN: a declaration naming graph failed the audit: %v", got)
	}
	if got := audit.UndeclaredFor(capability, declaredStores(t)[capability], used); len(got) != 0 {
		t.Fatalf("GREEN: the matrix declaration of %s fails the audit: %v", capability, got)
	}
}

// TestGraphRecorderRunSingleRecordsOneRead pins the RunSingle contract: one
// call is one recorded read, and an empty answer is (nil, nil), as Neo4jReader
// returns for no rows.
func TestGraphRecorderRunSingleRecordsOneRead(t *testing.T) {
	recorder := &audit.GraphRecorder{}
	row, err := recorder.RunSingle(context.Background(), "MATCH (n:Repository) RETURN n.id AS id LIMIT 1", nil)
	if err != nil || row != nil {
		t.Fatalf("RunSingle = (%v, %v), want (nil, nil)", row, err)
	}
	reads := recorder.Reads()
	if len(reads) != 1 || !reads[0].Single {
		t.Fatalf("RunSingle recorded %+v, want one single-row read", reads)
	}
	recorder.Reset()
	if len(recorder.Reads()) != 0 {
		t.Fatal("Reset kept recorded reads")
	}
}

// TestGraphRecorderCopiesParams proves a store that reuses its parameter map
// after a call cannot rewrite what the recorder captured.
func TestGraphRecorderCopiesParams(t *testing.T) {
	recorder := &audit.GraphRecorder{}
	params := map[string]any{"repo_id": "repository:a"}
	if _, err := recorder.Run(context.Background(), "MATCH (r:Repository {id: $repo_id}) RETURN r", params); err != nil {
		t.Fatal(err)
	}
	params["repo_id"] = "repository:b"
	if got := recorder.Reads()[0].Params["repo_id"]; got != "repository:a" {
		t.Fatalf("recorded repo_id = %v after the caller mutated its map, want repository:a", got)
	}
}

// TestGraphRecorderRowsHook lets a probe answer one read so a multi-step store
// reaches its next read, as Recorder.Rows does for SQL.
func TestGraphRecorderRowsHook(t *testing.T) {
	recorder := &audit.GraphRecorder{Rows: func(cypher string) []map[string]any {
		if strings.Contains(cypher, "count(p) AS total") {
			return []map[string]any{{"total": int64(3)}}
		}
		return nil
	}}
	count, err := registry.NewGraphAggregateStore(recorder).
		CountPackageRegistryPackages(context.Background(), registry.AggregateFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if count.TotalPackages != 3 {
		t.Fatalf("TotalPackages = %d, want the hooked 3", count.TotalPackages)
	}
}

// TestClassifyGraphFailsClosed is the fail-closed pair: a read the recorder
// cannot attribute to the graph store is unresolved, so it fails even a
// declaration that names graph. Each unresolved shape has a GREEN twin that
// reads the same way to a careless scanner.
func TestClassifyGraphFailsClosed(t *testing.T) {
	unresolved := map[string]string{
		"blank statement":                "   \n\t",
		"unterminated string literal":    "MATCH (n) WHERE n.name = 'open RETURN n",
		"unterminated block comment":     "MATCH (n) /* open RETURN n",
		"unterminated quoted identifier": "MATCH (n) RETURN n.`open",
		"create clause":                  "CREATE (n:Repository {id: $id})",
		"merge clause":                   "MATCH (a) MERGE (a)-[:X]->(b:B) RETURN b",
		"set clause":                     "MATCH (n) SET n.seen = true RETURN n",
		"detach delete clause":           "MATCH (n) DETACH DELETE n",
		"remove clause":                  "MATCH (n) REMOVE n.seen RETURN n",
		"foreach clause":                 "MATCH (n) FOREACH (x IN [1] | SET n.v = x)",
		"load csv clause":                "LOAD CSV FROM 'file:///x' AS row RETURN row",
		"lowercase write":                "match (n) delete n",
	}
	for name, cypher := range unresolved {
		used := audit.ClassifyGraph(audit.GraphRead{Cypher: cypher})
		if len(used.Unresolved) == 0 {
			t.Errorf("%s: %q classified as a clean graph read %v, want unresolved", name, cypher, used.Stores)
		}
		if got := audit.Undeclared([]string{audit.StoreGraph}, used); len(got) == 0 {
			t.Errorf("%s: an unattributable read passed a graph declaration", name)
		}
	}
	clean := map[string]string{
		"write word in a string literal":       "MATCH (n) WHERE n.name = 'CREATE or DELETE' RETURN n",
		"write word in a double-quoted string": `MATCH (n) WHERE n.note = "SET me" RETURN n`,
		"escaped quote in a literal":           `MATCH (n) WHERE n.name = 'it\'s MERGE' RETURN n`,
		"write word as a property":             "MATCH (n) RETURN n.create AS created, n.delete AS deleted",
		"write word as a parameter":            "MATCH (n) WHERE n.id = $set RETURN n",
		"write word as a quoted identifier":    "MATCH (n) RETURN n.`remove` AS removed",
		"write word in a line comment":         "MATCH (n) // never DELETE here\nRETURN n",
		"write word in a block comment":        "MATCH (n) /* SET nothing */ RETURN n",
		"write word inside an identifier":      "MATCH (n:Dataset) RETURN n.reset_at AS created_on",
		"procedure call":                       "CALL db.relationshipTypes()",
	}
	for name, cypher := range clean {
		used := audit.ClassifyGraph(audit.GraphRead{Cypher: cypher})
		if len(used.Unresolved) != 0 {
			t.Errorf("%s: %q unresolved %v, want a clean graph read", name, cypher, used.Unresolved)
		}
		if _, ok := used.Stores[audit.StoreGraph]; !ok {
			t.Errorf("%s: %q did not report graph", name, cypher)
		}
	}
}

// TestUnionMergesSQLAndGraphReads proves a probe that drives both a SQL
// recorder and a graph recorder compares one used set: a store from either
// side and an unresolved read from either side survive the merge.
func TestUnionMergesSQLAndGraphReads(t *testing.T) {
	sqlUsed := audit.Classify(audit.Statement{SQL: "SELECT relative_path FROM content_files WHERE repo_id = $1", Args: []any{"r"}})
	cleanGraph := audit.ClassifyGraph(audit.GraphRead{Cypher: "MATCH (n) RETURN n"})
	got := audit.Undeclared([]string{audit.StoreGraph}, audit.Union(sqlUsed, cleanGraph))
	if len(got) != 1 || got[0].Store != audit.StoreContentSearch {
		t.Fatalf("Union dropped the SQL side's content_search: %v", got)
	}
	got = audit.Undeclared([]string{audit.StoreContentSearch}, audit.Union(sqlUsed, cleanGraph))
	if len(got) != 1 || got[0].Store != audit.StoreGraph {
		t.Fatalf("Union dropped the graph side's graph: %v", got)
	}
	withBlank := audit.ClassifyGraph(audit.GraphRead{Cypher: "MATCH (n) RETURN n"}, audit.GraphRead{Cypher: ""})
	got = audit.Undeclared([]string{audit.StoreGraph, audit.StoreContentSearch}, audit.Union(sqlUsed, withBlank))
	if len(got) != 1 || got[0].Store != "unresolved" {
		t.Fatalf("Union lost the graph side's unresolved read: %v", got)
	}
}

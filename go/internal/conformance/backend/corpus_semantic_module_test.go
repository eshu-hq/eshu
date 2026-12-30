// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backend

import (
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	cyphercanonicalwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/writer"
)

// TestSemanticModuleCasesAreInTheCorpora keeps the cases from silently falling
// out of what the live test runs: the reads in DefaultReadCorpus with exact
// rows, the writes in WriteCorpusFor for Neo4j.
func TestSemanticModuleCasesAreInTheCorpora(t *testing.T) {
	t.Parallel()

	for _, name := range []string{
		semanticModuleAbsentFileReadCaseName,
		semanticModulePresentFileReadCaseName,
		semanticModuleImportReadCaseName,
	} {
		c, ok := readCaseByName(name)
		if !ok {
			t.Errorf("read case %q is absent from DefaultReadCorpus", name)
			continue
		}
		if c.WantRows == nil {
			t.Errorf("read case %q has no WantRows; a row count cannot see a uid-bearing vs uid-NULL module", name)
		}
	}
	corpus, err := WriteCorpusFor(BackendNeo4j)
	if err != nil {
		t.Fatalf("WriteCorpusFor(%s) error = %v", BackendNeo4j, err)
	}
	names := map[string]bool{}
	for _, c := range corpus {
		names[c.Name] = true
		if err := validateWriteCase(c); err != nil {
			t.Errorf("WriteCorpusFor(%s) case %q invalid: %v", BackendNeo4j, c.Name, err)
		}
	}
	for _, name := range []string{
		semanticModuleAbsentFileWriteCaseName,
		semanticModuleFileSeedCaseName,
		semanticModulePresentFileWriteCaseName,
		semanticModuleImportWriteCaseName,
	} {
		if !names[name] {
			t.Errorf("WriteCorpusFor(%s) lacks write case %q", BackendNeo4j, name)
		}
	}
}

// TestSemanticModuleAbsentFileReadWantsNoRows pins the decided outcome: a row
// whose File is absent creates no Module. An empty non-nil WantRows is what
// makes RunReadCorpus require zero rows; nil would disable the check.
func TestSemanticModuleAbsentFileReadWantsNoRows(t *testing.T) {
	t.Parallel()

	c, ok := readCaseByName(semanticModuleAbsentFileReadCaseName)
	if !ok {
		t.Fatalf("read case %q missing", semanticModuleAbsentFileReadCaseName)
	}
	if c.WantRows == nil || len(c.WantRows) != 0 {
		t.Fatalf("WantRows = %#v, want empty non-nil", c.WantRows)
	}
	imp, ok := readCaseByName(semanticModuleImportReadCaseName)
	if !ok {
		t.Fatalf("read case %q missing", semanticModuleImportReadCaseName)
	}
	if len(imp.WantRows) != 1 || imp.WantRows[0]["uid"] != nil {
		t.Fatalf("import WantRows = %#v, want exactly one uid-NULL row", imp.WantRows)
	}
	wantKey := cyphercanonicalwriter.CanonicalModuleImportKey(semanticModuleImportName, semanticModuleLanguage)
	if gotKey, _ := imp.Parameters["import_key"].(string); gotKey != wantKey {
		t.Fatalf("import_key = %q, want %q", gotKey, wantKey)
	}
}

// TestSemanticModuleCasesRunNeo4jDialect proves the cases carry the
// MATCH-first statement Neo4j receives.
func TestSemanticModuleCasesRunNeo4jDialect(t *testing.T) {
	t.Parallel()

	const prefix = "UNWIND $rows AS row\nMATCH (f:File {path: row.file_path})\nMERGE (n:Module {uid: row.entity_id})"
	upsert := semanticModuleUpsertStatement(t, BackendNeo4j, semanticModuleAbsentFileWriteCaseName)
	if !strings.HasPrefix(upsert.Cypher, prefix) {
		t.Errorf("%s module upsert = %q, want prefix %q", BackendNeo4j, upsert.Cypher, prefix)
	}
}

// TestSemanticModuleStatementsAreSanitized checks no `_eshu_*` diagnostic key
// reaches the live driver, matching SanitizeStatementParameters in production.
func TestSemanticModuleStatementsAreSanitized(t *testing.T) {
	t.Parallel()

	corpus, err := WriteCorpusFor(BackendNeo4j)
	if err != nil {
		t.Fatalf("WriteCorpusFor(%s) error = %v", BackendNeo4j, err)
	}
	for _, c := range corpus {
		for _, stmt := range c.Statements {
			for key := range stmt.Parameters {
				if strings.HasPrefix(key, "_") {
					t.Errorf("%s case %q carries diagnostic parameter %q", BackendNeo4j, c.Name, key)
				}
			}
		}
	}
}

func TestSemanticEntityWriterForRejectsUnknownBackend(t *testing.T) {
	t.Parallel()

	if _, err := WriteCorpusFor(BackendID("memgraph")); err == nil {
		t.Fatal("WriteCorpusFor(memgraph) error = nil, want unknown-backend error")
	}
}

// semanticModuleUpsertStatement returns the Module upsert statement in the
// named write case of backend's corpus.
func semanticModuleUpsertStatement(t *testing.T, backend BackendID, caseName string) sourcecypher.Statement {
	t.Helper()
	corpus, err := WriteCorpusFor(backend)
	if err != nil {
		t.Fatalf("WriteCorpusFor(%s) error = %v", backend, err)
	}
	for _, c := range corpus {
		if c.Name != caseName {
			continue
		}
		for _, stmt := range c.Statements {
			if strings.Contains(stmt.Cypher, "(n:Module {uid: row.entity_id})") {
				return stmt
			}
		}
	}
	t.Fatalf("%s case %q has no Module upsert statement", backend, caseName)
	return sourcecypher.Statement{}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// Seeded pairs for the content-store CTE shadow rule (#11212 lane 0c). A CTE
// shadows a content store only when its name is a content relation the schema
// creates. A CTE whose name merely starts with content_ (the code-topic
// statement's content_pool) is a local binding like any other.

func TestCTENamedLikeAContentTableIsALocalBinding(t *testing.T) {
	t.Parallel()
	used := audit.Classify(audit.Statement{SQL: `WITH content_pool AS (
			SELECT relative_path FROM content_files WHERE repo_id = $1
		)
		SELECT relative_path FROM content_pool`})
	if len(used.Unresolved) != 0 {
		t.Fatalf("RED: a CTE named content_pool was reported as shadowing a store: %v", used.Unresolved)
	}
	if got, want := storeSet(used), []string{audit.StoreContentSearch}; !slices.Equal(got, want) {
		t.Fatalf("stores = %v, want %v", got, want)
	}
}

func TestCTENamedAsAContentTableStillShadows(t *testing.T) {
	t.Parallel()
	tables := audit.ContentStoreRelations()
	if len(tables) == 0 {
		t.Fatal("the shadow rule names no content relation")
	}
	for _, table := range tables {
		used := audit.Classify(audit.Statement{SQL: `WITH ` + table + ` AS (VALUES (1)) SELECT 1 FROM ` + table})
		if !slices.ContainsFunc(used.Unresolved, func(reason string) bool {
			return strings.Contains(reason, "CTE named "+table+" shadows")
		}) {
			t.Errorf("RED: a CTE named %s was not reported as shadowing the content store: %v", table, used.Unresolved)
		}
	}
}

// TestContentStoreRelationsMatchTheSchema keeps the shadow rule's closed list
// equal to the content_ tables and views the schema creates, so a new content
// table cannot be hidden by a CTE of its name.
func TestContentStoreRelationsMatchTheSchema(t *testing.T) {
	t.Parallel()
	known, err := audit.KnownRelations(filepath.Join(repoRoot(t), "go", "internal", "storage", "postgres"))
	if err != nil {
		t.Fatalf("KnownRelations: %v", err)
	}
	var want []string
	for name := range known {
		if strings.HasPrefix(name, "content_") {
			want = append(want, name)
		}
	}
	sort.Strings(want)
	if len(want) == 0 {
		t.Fatal("the schema creates no content_ relation; the schema walk is broken")
	}
	if got := audit.ContentStoreRelations(); !slices.Equal(got, want) {
		t.Fatalf("contentStoreRelations = %v, schema creates %v", got, want)
	}
}

// TestCodeTopicStatementsClassifyCleanly replays the code-topic statement
// goldens (query/testdata/code_topic_sql, the statements the topic and
// developer-intent request shapes issue) through the classifier: each reads
// only the content store and reports nothing unresolved.
func TestCodeTopicStatementsClassifyCleanly(t *testing.T) {
	t.Parallel()
	paths, err := filepath.Glob(filepath.Join(repoRoot(t), "go", "internal", "query", "testdata", "code_topic_sql", "*.sql"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no code-topic goldens found: %v", err)
	}
	for _, path := range paths {
		// #nosec G304 -- path comes from a Glob over the repository's own testdata directory.
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		used := audit.Classify(audit.Statement{SQL: string(raw)})
		if got, want := storeSet(used), []string{audit.StoreContentSearch}; !slices.Equal(got, want) || len(used.Unresolved) != 0 {
			t.Errorf("%s: stores = %v unresolved = %v, want only %v", filepath.Base(path), got, used.Unresolved, want)
		}
	}
}

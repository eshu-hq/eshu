// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"database/sql"
	"testing"

	"github.com/eshu-hq/eshu/go/coreserve"
)

// TestNewCodeContentReaderNilDB pins that a nil pool gives a literal nil
// interface, so the mounted handlers answer their staying fail-closed 503,
// and pairs it with a real pool, which gives a store. It mirrors the
// code-flow reader contract through the exported surface only.
func TestNewCodeContentReaderNilDB(t *testing.T) {
	if store := coreserve.NewCodeContentReader(nil, nil); store != nil {
		t.Fatalf("NewCodeContentReader(nil, nil) = %#v; want a literal nil interface", store)
	}
	db := sql.OpenDB(&fakeConnector{dialErr: leakError{}})
	t.Cleanup(func() { _ = db.Close() })
	if store := coreserve.NewCodeContentReader(db, nil); store == nil {
		t.Fatal("NewCodeContentReader(pool, nil) = nil; want a store")
	}
}

// TestNewCodeContentRelationshipBuilderNonNil pins that the satellite
// relationship builder is always present: the relationships routes read
// through it, so a nil builder would fail every request closed.
func TestNewCodeContentRelationshipBuilderNonNil(t *testing.T) {
	if builder := coreserve.NewCodeContentRelationshipBuilder(); builder == nil {
		t.Fatal("NewCodeContentRelationshipBuilder() = nil; want the fallback builder")
	}
}

// rankerTestEnv builds a getenv func over fixed pairs for the hybrid-ranker
// constructor tests below.
func rankerTestEnv(t *testing.T, pairs map[string]string) func(string) string {
	t.Helper()
	return func(key string) string { return pairs[key] }
}

// TestNewCodeHybridRankerFromEnvDisabled pins that an empty environment
// yields a literal nil ranker: core gates the find_code hybrid lane on
// searchembedruntime.ConfigFromEnv, and a disabled config serves the
// lexical content order unchanged.
func TestNewCodeHybridRankerFromEnvDisabled(t *testing.T) {
	if ranker := coreserve.NewCodeHybridRankerFromEnv(rankerTestEnv(t, nil)); ranker != nil {
		t.Fatalf("NewCodeHybridRankerFromEnv(empty) = %#v; want a literal nil ranker", ranker)
	}
}

// TestNewCodeHybridRankerFromEnvInvalidConfig pins the fail-closed lane:
// an embedder name core rejects is a boot error in BuildCoreRouter, and
// the satellite constructor answers nil so the search mount keeps serving
// lexical order instead of a half-configured ranker.
func TestNewCodeHybridRankerFromEnvInvalidConfig(t *testing.T) {
	getenv := rankerTestEnv(t, map[string]string{
		"ESHU_SEMANTIC_SEARCH_LOCAL_EMBEDDER": "bogus-embedder",
	})
	if ranker := coreserve.NewCodeHybridRankerFromEnv(getenv); ranker != nil {
		t.Fatalf("NewCodeHybridRankerFromEnv(bogus) = %#v; want a literal nil ranker", ranker)
	}
}

// TestNewCodeHybridRankerFromEnvEnabled pins that the shipped local hash
// embedder yields a ranker with no provider egress: the same lane core
// wires when the local config is enabled.
func TestNewCodeHybridRankerFromEnvEnabled(t *testing.T) {
	getenv := rankerTestEnv(t, map[string]string{
		"ESHU_SEMANTIC_SEARCH_LOCAL_EMBEDDER": "hash",
	})
	if ranker := coreserve.NewCodeHybridRankerFromEnv(getenv); ranker == nil {
		t.Fatal("NewCodeHybridRankerFromEnv(hash) = nil; want a ranker")
	}
}

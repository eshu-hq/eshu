// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package search_test

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

func TestBootstrapDefinitionsIncludeEshuSearchVectorMetadata(t *testing.T) {
	t.Parallel()

	var found postgres.Definition
	for _, def := range postgres.BootstrapDefinitions() {
		if def.Name == "eshu_search_vector_metadata" {
			found = def
			break
		}
	}
	if found.Name == "" {
		t.Fatal("postgres.BootstrapDefinitions missing eshu_search_vector_metadata")
	}
	if found.Path != "go/internal/storage/postgres/migrations/003c_eshu_search_vector_metadata.sql" {
		t.Fatalf("Path = %q", found.Path)
	}
	if !strings.Contains(found.SQL, "CREATE TABLE IF NOT EXISTS eshu_search_vector_metadata") {
		t.Fatalf("definition SQL missing vector metadata table:\n%s", found.SQL)
	}
}

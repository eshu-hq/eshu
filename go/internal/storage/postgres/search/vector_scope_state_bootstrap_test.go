// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package search_test

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

func TestBootstrapDefinitionsIncludeEshuSearchDocumentProjectionState(t *testing.T) {
	t.Parallel()

	var found postgres.Definition
	for _, def := range postgres.BootstrapDefinitions() {
		if def.Name == "eshu_search_document_projection_state" {
			found = def
			break
		}
	}
	if found.Name == "" {
		t.Fatal("postgres.BootstrapDefinitions missing eshu_search_document_projection_state")
	}
	if found.Path != "go/internal/storage/postgres/migrations/054_eshu_search_document_projection_state.sql" {
		t.Fatalf("Path = %q", found.Path)
	}
	if !strings.Contains(found.SQL, "CREATE TABLE IF NOT EXISTS eshu_search_document_projection_state") {
		t.Fatalf("definition SQL missing table:\n%s", found.SQL)
	}
}

func TestBootstrapDefinitionsIncludeEshuSearchVectorScopeState(t *testing.T) {
	t.Parallel()

	var found postgres.Definition
	for _, def := range postgres.BootstrapDefinitions() {
		if def.Name == "eshu_search_vector_scope_state" {
			found = def
			break
		}
	}
	if found.Name == "" {
		t.Fatal("postgres.BootstrapDefinitions missing eshu_search_vector_scope_state")
	}
	if found.Path != "go/internal/storage/postgres/migrations/055_eshu_search_vector_scope_state.sql" {
		t.Fatalf("Path = %q", found.Path)
	}
	if !strings.Contains(found.SQL, "CREATE TABLE IF NOT EXISTS eshu_search_vector_scope_state") {
		t.Fatalf("definition SQL missing table:\n%s", found.SQL)
	}
	if !strings.Contains(found.SQL, "ADD COLUMN IF NOT EXISTS document_cursor TEXT NOT NULL DEFAULT ''") {
		t.Fatalf("definition SQL missing cursor upgrade:\n%s", found.SQL)
	}
}

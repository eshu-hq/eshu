// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// TestListSchemaFilesRejectsMissingDirectory pins the read error passthrough:
// a schema directory that cannot be read is reported, never an empty list
// that would read as "no schemas to compare".
func TestListSchemaFilesRejectsMissingDirectory(t *testing.T) {
	t.Parallel()

	if _, err := listSchemaFiles(filepath.Join(t.TempDir(), "does-not-exist")); err == nil {
		t.Fatal("listSchemaFiles(missing dir) = nil, want a read error")
	}
}

// TestListSchemaFilesSelectsSortedSchemaFiles pins the selection contract:
// only *.schema.json files are listed, in sorted order, with directories
// and other suffixes skipped.
func TestListSchemaFilesSelectsSortedSchemaFiles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	for _, name := range []string{"b.schema.json", "a.schema.json", "notes.txt", "c.json"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600); err != nil {
			t.Fatalf("WriteFile(%s): %v", name, err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "d.schema.json"), 0o750); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}

	got, err := listSchemaFiles(dir)
	if err != nil {
		t.Fatalf("listSchemaFiles() error = %v", err)
	}
	if want := []string{"a.schema.json", "b.schema.json"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("listSchemaFiles() = %v, want %v", got, want)
	}
}

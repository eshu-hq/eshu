// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	codegraphv1 "github.com/eshu-hq/eshu-sdk/factschema/codegraph/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

type recordedImportFlagsFixture struct {
	SourceFile   string         `json:"source_file"`
	SourceSHA256 string         `json:"source_sha256"`
	Payload      map[string]any `json:"payload"`
}

func loadRecordedImportFlagRows(t *testing.T) []map[string]any {
	t.Helper()
	sourcePath := filepath.Join("testdata", "import_flags_fixture.py")
	sourceBytes, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatalf("read %s: %v", sourcePath, err)
	}
	recordedPath := filepath.Join("testdata", "import_flags_fixture.recorded.json")
	raw, err := os.ReadFile(recordedPath)
	if err != nil {
		t.Fatalf("read %s: %v", recordedPath, err)
	}
	var fixture recordedImportFlagsFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("unmarshal %s: %v", recordedPath, err)
	}
	sum := sha256.Sum256(sourceBytes)
	if got := hex.EncodeToString(sum[:]); got != fixture.SourceSHA256 {
		t.Fatalf("%s sha256 = %s, recorded = %s; re-record with eshu-collector-git-satellite record -file", sourcePath, got, fixture.SourceSHA256)
	}
	rawImports, ok := fixture.Payload["imports"].([]any)
	if !ok || len(rawImports) == 0 {
		t.Fatalf("recorded imports = %#v, want non-empty slice", fixture.Payload["imports"])
	}
	rows := make([]map[string]any, 0, len(rawImports))
	for _, entry := range rawImports {
		m, ok := entry.(map[string]any)
		if !ok {
			t.Fatalf("recorded import entry = %T, want map[string]any", entry)
		}
		rows = append(rows, m)
	}
	return rows
}

func findRecordedImportByName(t *testing.T, rows []map[string]any, name string) map[string]any {
	t.Helper()
	for _, row := range rows {
		if row["name"] == name {
			return row
		}
	}
	t.Fatalf("recorded import %q not found in %#v", name, rows)
	return nil
}

// TestImportFlagKeysMatchTheSDKFieldTags pins the string contract between the
// eshu-collector-git satellite parsers and the projector. The satellite writes
// the flags in recorded parser JSON; the projector reads them through named
// fields on codegraph/v1.Import, which decode by their json tags.
func TestImportFlagKeysMatchTheSDKFieldTags(t *testing.T) {
	t.Parallel()

	rows := loadRecordedImportFlagRows(t)
	recordedFlags := map[string]string{
		"TypeOnly": "type_only",
		"Deferred": "deferred",
		"Inferred": "inferred",
	}
	recordedByFlag := map[string]string{
		"type_only": "collections",
		"deferred":  "json",
		"inferred":  "Ghost",
	}
	importType := reflect.TypeOf(codegraphv1.Import{})
	for field, key := range recordedFlags {
		entry := findRecordedImportByName(t, rows, recordedByFlag[key])
		if flag, _ := entry[key].(bool); !flag {
			t.Fatalf("recorded satellite import %q missing %q=true: %#v", recordedByFlag[key], key, entry)
		}
		structField, ok := importType.FieldByName(field)
		if !ok {
			t.Fatalf("codegraphv1.Import has no field %s", field)
		}
		name, _, _ := strings.Cut(structField.Tag.Get("json"), ",")
		if name != key {
			t.Errorf("codegraphv1.Import.%s json tag = %q, satellite recorded key = %q: the projector would read the flag under a name the parsers never write", field, name, key)
		}
	}
}

// TestParserFlagKeysReachTheImportEdgeFold drives each real satellite-recorded
// flagged import through the real materialization path and requires it to land
// on the matching edge property.
func TestParserFlagKeysReachTheImportEdgeFold(t *testing.T) {
	t.Parallel()

	rows := loadRecordedImportFlagRows(t)
	tests := []struct {
		key                                      string
		importName                               string
		wantTypeOnly, wantDeferred, wantInferred bool
	}{
		{key: "type_only", importName: "collections", wantTypeOnly: true},
		{key: "deferred", importName: "json", wantDeferred: true},
		{key: "inferred", importName: "Ghost", wantInferred: true},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.key, func(t *testing.T) {
			t.Parallel()

			recordedEntry := findRecordedImportByName(t, rows, tt.importName)
			result, quarantined, _ := BuildMaterialization(testScope(), testGeneration(), []facts.Envelope{
				importRepositoryFact(),
				fileFactWithImports("f-1", "pkg/a.py", "python", []map[string]any{recordedEntry}),
			})
			if len(quarantined) != 0 {
				t.Fatalf("quarantined = %d, want 0", len(quarantined))
			}
			if len(result.Imports) != 1 {
				t.Fatalf("len(Imports) = %d, want 1", len(result.Imports))
			}
			row := result.Imports[0]
			if row.TypeOnly != tt.wantTypeOnly || row.Deferred != tt.wantDeferred || row.Inferred != tt.wantInferred {
				t.Fatalf("recorded import %q (%s) gave flags type_only:%v deferred:%v inferred:%v, want type_only:%v deferred:%v inferred:%v",
					tt.importName, tt.key, row.TypeOnly, row.Deferred, row.Inferred, tt.wantTypeOnly, tt.wantDeferred, tt.wantInferred)
			}
		})
	}
}

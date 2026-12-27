// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraphquery

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

func TestSchemaGoldensLockstep(t *testing.T) {
	cases := []struct {
		file       string
		reqType    reflect.Type
		dataType   reflect.Type
		capability string
	}{
		{
			file:       "detect_changes.schema.json",
			reqType:    reflect.TypeOf(DetectChangesRequest{}),
			dataType:   reflect.TypeOf(DetectChangesData{}),
			capability: "localgraph.detect_changes",
		},
		{
			file:       "get_repo_map.schema.json",
			reqType:    reflect.TypeOf(RepoMapRequest{}),
			dataType:   reflect.TypeOf(RepoMapData{}),
			capability: "localgraph.get_repo_map",
		},
	}

	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("testdata", tc.file))
			if err != nil {
				t.Fatalf("read golden schema %s: %v", tc.file, err)
			}
			var schema map[string]any
			if err := json.Unmarshal(raw, &schema); err != nil {
				t.Fatalf("unmarshal golden schema %s: %v", tc.file, err)
			}
			if schema["$schema"] == "" || schema["$id"] == "" || schema["title"] == "" {
				t.Fatalf("golden schema %s missing $schema/$id/title", tc.file)
			}

			defs, ok := schema["$defs"].(map[string]any)
			if !ok {
				t.Fatalf("golden schema %s missing $defs", tc.file)
			}
			assertSchemaPropsMatchStruct(t, tc.file+"#request", defs["request"], tc.reqType)
			assertSchemaPropsMatchStruct(t, tc.file+"#response_data", defs["response_data"], tc.dataType)

			truthDef, _ := defs["truth_envelope"].(map[string]any)
			truthProps, _ := truthDef["properties"].(map[string]any)
			capDef, _ := truthProps["capability"].(map[string]any)
			if capDef["const"] != tc.capability {
				t.Errorf("%s truth capability const = %v, want %q", tc.file, capDef["const"], tc.capability)
			}
			profileDef, _ := truthProps["profile"].(map[string]any)
			if profileDef["const"] != string(apicontract.ProfileLocalLightweight) {
				t.Errorf("%s truth profile const = %v, want local_lightweight", tc.file, profileDef["const"])
			}
			basisDef, _ := truthProps["basis"].(map[string]any)
			for _, v := range asAnySlice(basisDef["enum"]) {
				if v == string(apicontract.TruthBasisAuthoritativeGraph) {
					t.Errorf("%s truth basis enum must never include authoritative_graph", tc.file)
				}
			}
		})
	}
}

func TestLiveResponsesConformToSchemaGoldens(t *testing.T) {
	reader := newDefaultMockReader()
	reader.byFileRanges["a.go"] = []localgraph.SymbolRecord{
		{UID: "sym:a", Path: "a.go", Name: "Alpha", Qualified: "pkg.Alpha", Kind: "function", Language: "go", Extractor: localgraph.ExtractorGoAST, StartLine: 1, EndLine: 10},
	}
	populateLargeRepoMapReader(reader, 5, 4)

	svc := NewService(reader, WithClock(fixedClock()), WithGitRunner(func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return []byte("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -2,1 +2,2 @@\n+x\n"), nil
	}))

	dcEnv, err := svc.DetectChanges(context.Background(), DetectChangesRequest{})
	if err != nil {
		t.Fatalf("DetectChanges: %v", err)
	}
	assertEnvelopeRequiredFields(t, "detect_changes.schema.json", dcEnv)

	rmEnv, err := svc.GetRepoMap(context.Background(), RepoMapRequest{})
	if err != nil {
		t.Fatalf("GetRepoMap: %v", err)
	}
	assertEnvelopeRequiredFields(t, "get_repo_map.schema.json", rmEnv)

	// Validate tree_sitter payloads against both golden schemas as well.
	tsReader := newDefaultMockReader()
	tsReader.status.Extractors = []string{localgraph.ExtractorTreeSitter}
	tsReader.byFileRanges["web/app.ts"] = []localgraph.SymbolRecord{
		{UID: "sym:web/app.ts:render", Path: "web/app.ts", Name: "render", Qualified: "web.render", Kind: "function", Language: "typescript", Extractor: localgraph.ExtractorTreeSitter, StartLine: 1, EndLine: 10},
	}
	tsReader.hubs = []localgraph.HubRecord{
		{
			Symbol:   localgraph.SymbolRecord{UID: "sym:web/app.ts:render", Path: "web/app.ts", Name: "render", Qualified: "web.render", Kind: "function", Language: "typescript", Extractor: localgraph.ExtractorTreeSitter, StartLine: 1, EndLine: 10},
			InDegree: 4,
			OutCount: 1,
		},
	}
	tsSvc := NewService(tsReader, WithClock(fixedClock()), WithGitRunner(func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return []byte("diff --git a/web/app.ts b/web/app.ts\n--- a/web/app.ts\n+++ b/web/app.ts\n@@ -2,1 +2,2 @@\n+x\n"), nil
	}))
	tsDC, err := tsSvc.DetectChanges(context.Background(), DetectChangesRequest{})
	if err != nil {
		t.Fatalf("DetectChanges (tree_sitter): %v", err)
	}
	assertEnvelopeRequiredFields(t, "detect_changes.schema.json", tsDC)
	assertSymbolExtractorAllowed(t, "detect_changes.schema.json", "symbol_record", localgraph.ExtractorTreeSitter)

	tsRM, err := tsSvc.GetRepoMap(context.Background(), RepoMapRequest{})
	if err != nil {
		t.Fatalf("GetRepoMap (tree_sitter): %v", err)
	}
	assertEnvelopeRequiredFields(t, "get_repo_map.schema.json", tsRM)
	assertSymbolExtractorAllowed(t, "get_repo_map.schema.json", "repo_map_hub", localgraph.ExtractorTreeSitter)
}

func assertSymbolExtractorAllowed(t *testing.T, schemaFile, defName, extractor string) {
	t.Helper()
	rawSchema, err := os.ReadFile(filepath.Join("testdata", schemaFile))
	if err != nil {
		t.Fatalf("read %s: %v", schemaFile, err)
	}
	var schema map[string]any
	if err := json.Unmarshal(rawSchema, &schema); err != nil {
		t.Fatalf("unmarshal %s: %v", schemaFile, err)
	}
	defs := schema["$defs"].(map[string]any)
	objDef := defs[defName].(map[string]any)
	props := objDef["properties"].(map[string]any)
	extProp := props["extractor"].(map[string]any)
	for _, v := range asAnySlice(extProp["enum"]) {
		if v == extractor {
			return
		}
	}
	t.Errorf("%s#/$defs/%s extractor enum missing %q", schemaFile, defName, extractor)
}

func assertSchemaPropsMatchStruct(t *testing.T, label string, rawDef any, typ reflect.Type) {
	t.Helper()
	def, ok := rawDef.(map[string]any)
	if !ok {
		t.Fatalf("%s missing schema object definition", label)
	}
	props, ok := def["properties"].(map[string]any)
	if !ok {
		t.Fatalf("%s missing properties map", label)
	}

	structFields := make(map[string]struct{}, typ.NumField())
	for i := 0; i < typ.NumField(); i++ {
		tag := typ.Field(i).Tag.Get("json")
		name := strings.Split(tag, ",")[0]
		if name == "" || name == "-" {
			continue
		}
		structFields[name] = struct{}{}
		if _, exists := props[name]; !exists {
			t.Errorf("%s schema missing Go struct field %q", label, name)
		}
	}
	for prop := range props {
		if _, exists := structFields[prop]; !exists {
			t.Errorf("%s schema declares unknown property %q not in Go struct %s", label, prop, typ.Name())
		}
	}
}

func assertEnvelopeRequiredFields(t *testing.T, schemaFile string, env apicontract.ResponseEnvelope) {
	t.Helper()
	rawSchema, err := os.ReadFile(filepath.Join("testdata", schemaFile))
	if err != nil {
		t.Fatalf("read %s: %v", schemaFile, err)
	}
	var schema map[string]any
	if err := json.Unmarshal(rawSchema, &schema); err != nil {
		t.Fatalf("unmarshal %s: %v", schemaFile, err)
	}
	defs := schema["$defs"].(map[string]any)
	dataDef := defs["response_data"].(map[string]any)
	dataProps := dataDef["properties"].(map[string]any)

	rawEnv, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal env: %v", err)
	}
	var wire map[string]any
	if err := json.Unmarshal(rawEnv, &wire); err != nil {
		t.Fatalf("unmarshal env: %v", err)
	}
	dataMap, ok := wire["data"].(map[string]any)
	if !ok {
		t.Fatalf("%s: wire data is not an object: %T", schemaFile, wire["data"])
	}
	for _, reqKey := range asAnySlice(dataDef["required"]) {
		key := reqKey.(string)
		if _, exists := dataMap[key]; !exists {
			t.Errorf("%s: live data missing required key %q", schemaFile, key)
		}
	}
	for key := range dataMap {
		if _, allowed := dataProps[key]; !allowed {
			t.Errorf("%s: live data emitted undocumented key %q", schemaFile, key)
		}
	}
	truthMap, ok := wire["truth"].(map[string]any)
	if !ok {
		t.Fatalf("%s: wire truth is not an object", schemaFile)
	}
	if _, hasBackend := truthMap["backend"]; hasBackend {
		t.Errorf("%s: live truth emitted forbidden backend key", schemaFile)
	}
}

func asAnySlice(v any) []any {
	s, _ := v.([]any)
	return s
}

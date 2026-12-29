// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

import (
	"encoding/json"
	"reflect"
	"testing"
)

const typedFileFixture = `{"repo_id":"  r1  ","repository_id":"<nil>","relative_path":"a/b.py",` +
	`"parsed_file_data":{"language":" python ","lang":"","imports":[{"source":"os","name":"","alias":null,"import_type":"x","lang":"py","full_import_name":""}],` +
	`"function_calls":[],"function_calls_scip":[],"functions":[{"decorators":["  deco  ","",42]}],"classes":[]}}`

func TestDecodeTypedFilePayloadFastExact(t *testing.T) {
	t.Parallel()

	typed, err := DecodeTypedFilePayloadFast([]byte(typedFileFixture))
	if err != nil {
		t.Fatalf("DecodeTypedFilePayloadFast() error = %v", err)
	}
	if typed.RepoID != "r1" {
		t.Fatalf("RepoID = %q, want r1", typed.RepoID)
	}
	if typed.RepositoryID != "" {
		t.Fatalf("RepositoryID = %q, want empty (<nil> normalizes away)", typed.RepositoryID)
	}
	if typed.RelativePath != "a/b.py" {
		t.Fatalf("RelativePath = %q, want a/b.py", typed.RelativePath)
	}
	if typed.Parsed == nil {
		t.Fatal("Parsed is nil, want non-nil")
	}
	if typed.Parsed.Language != "python" {
		t.Fatalf("Language = %q, want python", typed.Parsed.Language)
	}
	if len(typed.Parsed.Imports) != 1 || typed.Parsed.Imports[0].Source != "os" {
		t.Fatalf("Imports = %+v, want one os row", typed.Parsed.Imports)
	}
	if typed.Parsed.Imports[0].Name != "" || typed.Parsed.Imports[0].Alias != "" {
		t.Fatalf("Imports[0] name/alias = %+v, want empty", typed.Parsed.Imports[0])
	}
	if len(typed.Parsed.Functions) != 1 || len(typed.Parsed.Functions[0].Decorators) != 1 ||
		typed.Parsed.Functions[0].Decorators[0] != "deco" {
		t.Fatalf("Functions = %+v, want one [deco] row", typed.Parsed.Functions)
	}
	if typed.Parsed.Classes != nil {
		t.Fatalf("Classes = %+v, want nil (empty bucket drops)", typed.Parsed.Classes)
	}
}

func TestDecodeTypedFilePayloadFastMalformed(t *testing.T) {
	t.Parallel()

	if _, err := DecodeTypedFilePayloadFast([]byte(`{"repo_id":`)); err == nil {
		t.Fatal("DecodeTypedFilePayloadFast(malformed) = nil error, want error")
	}
	if typed, err := DecodeTypedFilePayloadFast(nil); err != nil || typed != (TypedFilePayload{}) {
		t.Fatalf("DecodeTypedFilePayloadFast(nil) = %+v, %v; want zero, nil", typed, err)
	}
}

func TestTypedFilePayloadFromMapMatchesFast(t *testing.T) {
	t.Parallel()

	fast, err := DecodeTypedFilePayloadFast([]byte(typedFileFixture))
	if err != nil {
		t.Fatalf("DecodeTypedFilePayloadFast() error = %v", err)
	}
	var wide map[string]any
	if err := json.Unmarshal([]byte(typedFileFixture), &wide); err != nil {
		t.Fatalf("fixture is not valid JSON: %v", err)
	}
	if got := TypedFilePayloadFromMap(wide); !reflect.DeepEqual(got, fast) {
		t.Fatalf("TypedFilePayloadFromMap() != fast phase:\nmap:  %+v\nfast: %+v", got, fast)
	}
}

func TestProjectTypedFilePayloadMapExact(t *testing.T) {
	t.Parallel()

	typed, err := DecodeTypedFilePayloadFast([]byte(typedFileFixture))
	if err != nil {
		t.Fatalf("DecodeTypedFilePayloadFast() error = %v", err)
	}
	got := ProjectTypedFilePayloadMap(typed)
	want := map[string]any{
		"repo_id": "r1", "repository_id": "", "relative_path": "a/b.py",
		"parsed_file_data": map[string]any{
			"language": "python", "lang": "",
			"imports": []any{map[string]any{
				"source": "os", "name": "", "alias": "",
				"import_type": "x", "lang": "py", "full_import_name": "",
			}},
			"function_calls":      []any{},
			"function_calls_scip": []any{},
			"functions": []any{map[string]any{
				"decorators": []any{"deco"},
			}},
			"classes": []any{},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ProjectTypedFilePayloadMap() =\n%#v\nwant\n%#v", got, want)
	}
}

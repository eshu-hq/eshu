// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package working

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"

	openapirepo "github.com/eshu-hq/eshu/go/internal/query/openapi/paths/repository"
)

// TestOpenAPIFragmentMatchesResponseShape pins the published 200 schema to the
// Response struct: every JSON field the route writes is documented, no
// documented field is phantom, and nested objects and array items match too.
func TestOpenAPIFragmentMatchesResponseShape(t *testing.T) {
	t.Parallel()
	trimmed := strings.TrimSuffix(strings.TrimSpace(openapirepo.WorkingContext), ",")
	var doc map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("WorkingContext fragment is not valid JSON: %v", err)
	}
	get := objectAt(t, doc, "/api/v0/repositories/{repo_id}/working-context", "get")
	if get["x-scoped-token-support"] != true {
		t.Errorf("x-scoped-token-support = %#v, want true", get["x-scoped-token-support"])
	}
	responses := objectAt(t, get, "responses")
	for _, status := range []string{"200", "400", "404", "500", "501", "503", "504"} {
		if _, ok := responses[status]; !ok {
			t.Errorf("responses missing %s", status)
		}
	}
	schema := objectAt(t, responses, "200", "content", "application/json", "schema")
	compareSchema(t, "data", schema, reflect.TypeOf(Response{}))

	params, _ := get["parameters"].([]any)
	var names []string
	for _, raw := range params {
		if param, ok := raw.(map[string]any); ok && param["name"] != nil {
			names = append(names, param["name"].(string))
		}
	}
	if !reflect.DeepEqual(names, []string{"environment"}) {
		t.Errorf("query parameters = %v, want [environment]", names)
	}
}

func objectAt(t *testing.T, node map[string]any, keys ...string) map[string]any {
	t.Helper()
	for _, key := range keys {
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("schema missing object %q (path %v)", key, keys)
		}
		node = next
	}
	return node
}

// compareSchema checks an object schema declares exactly the JSON fields of
// typ, recursing into struct fields and slice elements.
func compareSchema(t *testing.T, where string, schema map[string]any, typ reflect.Type) {
	t.Helper()
	props, _ := schema["properties"].(map[string]any)
	fields := map[string]reflect.Type{}
	for i := range typ.NumField() {
		tag := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
		if tag != "" && tag != "-" {
			fields[tag] = typ.Field(i).Type
		}
	}
	var missing, phantom []string
	for name := range fields {
		if _, ok := props[name]; !ok {
			missing = append(missing, name)
		}
	}
	for name := range props {
		if _, ok := fields[name]; !ok {
			phantom = append(phantom, name)
		}
	}
	sort.Strings(missing)
	sort.Strings(phantom)
	if len(missing) > 0 || len(phantom) > 0 {
		t.Errorf("%s: undocumented fields %v, phantom fields %v", where, missing, phantom)
	}
	for name, fieldType := range fields {
		prop, ok := props[name].(map[string]any)
		if !ok {
			continue
		}
		if desc, _ := prop["description"].(string); desc == "" {
			t.Errorf("%s.%s has no description", where, name)
		}
		switch {
		case fieldType.Kind() == reflect.Struct:
			compareSchema(t, where+"."+name, prop, fieldType)
		case fieldType.Kind() == reflect.Slice && fieldType.Elem().Kind() == reflect.Struct:
			items, _ := prop["items"].(map[string]any)
			compareSchema(t, where+"."+name+"[]", items, fieldType.Elem())
		}
	}
}

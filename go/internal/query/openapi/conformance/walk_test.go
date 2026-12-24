// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package conformance

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/openapi"
)

// document is the assembled OpenAPI spec decoded once per test so every
// helper resolves "$ref" pointers against the same tree.
type document struct {
	root map[string]any
}

// loadDocument decodes openapi.Spec() and fails the test when it is not a
// JSON object with a paths block.
func loadDocument(t *testing.T) document {
	t.Helper()
	return parseDocument(t, openapi.Spec())
}

// parseDocument decodes one OpenAPI JSON document; negative tests feed it
// synthetic fixtures.
func parseDocument(t *testing.T, raw string) document {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal([]byte(raw), &root); err != nil {
		t.Fatalf("unmarshal OpenAPI document: %v", err)
	}
	if _, ok := root["paths"].(map[string]any); !ok {
		t.Fatal("OpenAPI document has no paths object")
	}
	return document{root: root}
}

// operation is one method on one path of the assembled spec.
type operation struct {
	method string
	path   string
	node   map[string]any
	shared []any
}

// key renders the operation the way testdata/route_channels.json names routes.
func (o operation) key() string {
	return strings.ToUpper(o.method) + " " + o.path
}

// httpMethods lists the OpenAPI operation keys a path item may hold.
var httpMethods = []string{"get", "put", "post", "delete", "patch", "head", "options", "trace"}

// operations returns every operation in the spec keyed by "METHOD /path".
func (d document) operations() map[string]operation {
	out := map[string]operation{}
	paths, _ := d.root["paths"].(map[string]any)
	for path, raw := range paths {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		shared, _ := item["parameters"].([]any)
		for _, method := range httpMethods {
			node, ok := item[method].(map[string]any)
			if !ok {
				continue
			}
			op := operation{method: method, path: path, node: node, shared: shared}
			out[op.key()] = op
		}
	}
	return out
}

// resolve follows a local "$ref" chain ("#/components/...") and returns the
// referenced object. Non-ref nodes are returned unchanged; an unresolvable
// ref returns nil.
func (d document) resolve(node map[string]any) map[string]any {
	for depth := 0; node != nil && depth < 16; depth++ {
		ref, ok := node["$ref"].(string)
		if !ok {
			return node
		}
		node = d.pointer(ref)
	}
	return node
}

// pointer evaluates a local JSON pointer against the document root.
func (d document) pointer(ref string) map[string]any {
	if !strings.HasPrefix(ref, "#/") {
		return nil
	}
	var cur any = d.root
	for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = obj[part]
	}
	obj, _ := cur.(map[string]any)
	return obj
}

// properties returns the property schemas of an object schema, resolving the
// schema ref and merging allOf members so composed request bodies are seen
// whole.
func (d document) properties(schema map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	d.collectProperties(d.resolve(schema), out, 0)
	return out
}

func (d document) collectProperties(schema map[string]any, out map[string]map[string]any, depth int) {
	if schema == nil || depth > 8 {
		return
	}
	if props, ok := schema["properties"].(map[string]any); ok {
		for name, raw := range props {
			if prop, ok := raw.(map[string]any); ok {
				out[name] = d.resolve(prop)
			}
		}
	}
	if members, ok := schema["allOf"].([]any); ok {
		for _, raw := range members {
			if member, ok := raw.(map[string]any); ok {
				d.collectProperties(d.resolve(member), out, depth+1)
			}
		}
	}
}

// inputs returns the name -> schema map of every query/path parameter and
// every top-level JSON request-body property an operation accepts.
func (d document) inputs(op operation) map[string]map[string]any {
	out := map[string]map[string]any{}
	params, _ := op.node["parameters"].([]any)
	for _, raw := range append(append([]any{}, op.shared...), params...) {
		param := d.resolve(asObject(raw))
		name, _ := param["name"].(string)
		if name == "" {
			continue
		}
		out[name] = d.resolve(asObject(param["schema"]))
	}
	for name, schema := range d.properties(d.jsonSchema(op.node["requestBody"])) {
		out[name] = schema
	}
	return out
}

// jsonSchema returns content["application/json"].schema of a request body or
// response object, resolving refs at each hop.
func (d document) jsonSchema(raw any) map[string]any {
	holder := d.resolve(asObject(raw))
	content := asObject(holder["content"])
	media := asObject(content["application/json"])
	return d.resolve(asObject(media["schema"]))
}

// okSchema returns the JSON schema of the operation's 200 response.
func (d document) okSchema(op operation) map[string]any {
	responses := asObject(op.node["responses"])
	return d.jsonSchema(responses["200"])
}

// paginationRef is the only accepted declaration of list pagination: the
// top-level pagination property of the 200 schema must reference the
// canonical component.
const paginationRef = "#/components/schemas/PaginationMetadata"

// documentsPagination reports whether the 200 response schema declares a
// top-level pagination property that references PaginationMetadata. A
// lookalike inline object or a nested envelope does not count.
func (d document) documentsPagination(op operation) bool {
	raw := d.rawProperties(d.okSchema(op))
	ref, _ := raw["pagination"]["$ref"].(string)
	return ref == paginationRef
}

// rawProperties is properties without resolving each property's own ref, so
// a caller can see whether a property is declared by reference.
func (d document) rawProperties(schema map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	d.collectRaw(d.resolve(schema), out, 0)
	return out
}

func (d document) collectRaw(schema map[string]any, out map[string]map[string]any, depth int) {
	if schema == nil || depth > 8 {
		return
	}
	if props, ok := schema["properties"].(map[string]any); ok {
		for name, raw := range props {
			if prop, ok := raw.(map[string]any); ok {
				out[name] = prop
			}
		}
	}
	if members, ok := schema["allOf"].([]any); ok {
		for _, raw := range members {
			if member, ok := raw.(map[string]any); ok {
				d.collectRaw(d.resolve(member), out, depth+1)
			}
		}
	}
}

// arrayProperties returns the sorted names of array-typed properties in the
// 200 schema at the top level ("name") and one level down ("parent.name").
// A scalar allowlist entry pins this list so a new array on a scalar route
// fails the gate.
func (d document) arrayProperties(op operation) []string {
	var out []string
	for name, prop := range d.properties(d.okSchema(op)) {
		if prop["type"] == "array" {
			out = append(out, name)
			continue
		}
		for child, nested := range d.properties(prop) {
			if nested["type"] == "array" {
				out = append(out, name+"."+child)
			}
		}
	}
	sort.Strings(out)
	return out
}

func asObject(raw any) map[string]any {
	obj, _ := raw.(map[string]any)
	return obj
}

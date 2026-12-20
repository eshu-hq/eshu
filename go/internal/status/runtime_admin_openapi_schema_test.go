// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status

import (
	"fmt"
	"math"
	"os"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// runtimeAdminOpenAPIPath is the checked-in runtime admin contract, relative
// to this package directory.
const runtimeAdminOpenAPIPath = "../../../docs/openapi/runtime-admin-v1.yaml"

// openAPIDoc is the decoded runtime admin contract plus its component schemas.
type openAPIDoc struct {
	root    map[string]any
	schemas map[string]any
}

// loadRuntimeAdminOpenAPI decodes docs/openapi/runtime-admin-v1.yaml.
func loadRuntimeAdminOpenAPI(t *testing.T) openAPIDoc {
	t.Helper()
	raw, err := os.ReadFile(runtimeAdminOpenAPIPath)
	if err != nil {
		t.Fatalf("read %s: %v", runtimeAdminOpenAPIPath, err)
	}
	var root map[string]any
	if err := yaml.Unmarshal(raw, &root); err != nil {
		t.Fatalf("decode %s: %v", runtimeAdminOpenAPIPath, err)
	}
	components, _ := root["components"].(map[string]any)
	schemas, _ := components["schemas"].(map[string]any)
	if len(schemas) == 0 {
		t.Fatalf("%s has no components.schemas", runtimeAdminOpenAPIPath)
	}
	return openAPIDoc{root: root, schemas: schemas}
}

// component returns one named component schema or fails the test.
func (d openAPIDoc) component(t *testing.T, name string) map[string]any {
	t.Helper()
	schema, ok := d.schemas[name].(map[string]any)
	if !ok {
		t.Fatalf("components.schemas.%s is missing", name)
	}
	return schema
}

// resolve follows a local #/components/schemas/ $ref chain. Sibling keywords
// next to a $ref (such as description) do not change the structure.
func (d openAPIDoc) resolve(node map[string]any) (map[string]any, error) {
	for range 16 {
		ref, ok := node["$ref"].(string)
		if !ok {
			return node, nil
		}
		name, found := strings.CutPrefix(ref, "#/components/schemas/")
		if !found {
			return nil, fmt.Errorf("unsupported $ref %q", ref)
		}
		next, ok := d.schemas[name].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("unresolved $ref %q", ref)
		}
		node = next
	}
	return nil, fmt.Errorf("$ref chain too deep")
}

// schemaTypes returns the JSON Schema type keyword as a list; OpenAPI 3.1
// allows either one string or an array such as ["array", "null"].
func schemaTypes(node map[string]any) []string {
	switch value := node["type"].(type) {
	case string:
		return []string{value}
	case []any:
		out := make([]string, 0, len(value))
		for _, entry := range value {
			if text, ok := entry.(string); ok {
				out = append(out, text)
			}
		}
		return out
	}
	return nil
}

func hasType(node map[string]any, want string) bool {
	return slices.Contains(schemaTypes(node), want)
}

func schemaProperties(node map[string]any) map[string]any {
	props, _ := node["properties"].(map[string]any)
	return props
}

func requiredNames(node map[string]any) map[string]bool {
	out := map[string]bool{}
	list, _ := node["required"].([]any)
	for _, entry := range list {
		if name, ok := entry.(string); ok {
			out[name] = true
		}
	}
	return out
}

func joinJSONPath(prefix, key string) string {
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}

// validateInstance checks one decoded JSON value against a schema node: every
// emitted key is documented, every required key is present, null appears only
// where the schema allows it, and scalar types, enums, and date-times agree.
func (d openAPIDoc) validateInstance(node map[string]any, value any, path string, errs *[]string) {
	fail := func(format string, args ...any) {
		*errs = append(*errs, fmt.Sprintf("%s: %s", path, fmt.Sprintf(format, args...)))
	}
	schema, err := d.resolve(node)
	if err != nil {
		fail("%v", err)
		return
	}
	switch typed := value.(type) {
	case nil:
		if !hasType(schema, "null") {
			fail("rendered null but the schema does not allow null")
		}
	case map[string]any:
		if !hasType(schema, "object") {
			fail("rendered an object but the schema type is %v", schemaTypes(schema))
			return
		}
		for name := range requiredNames(schema) {
			if _, ok := typed[name]; !ok {
				fail("required property %q is absent from the rendered object", name)
			}
		}
		props := schemaProperties(schema)
		for key, child := range typed {
			childPath := joinJSONPath(path, key)
			if prop, ok := props[key].(map[string]any); ok {
				d.validateInstance(prop, child, childPath, errs)
				continue
			}
			if extra, ok := schema["additionalProperties"].(map[string]any); ok {
				d.validateInstance(extra, child, childPath, errs)
				continue
			}
			*errs = append(*errs, fmt.Sprintf("%s: rendered key is not documented in the schema", childPath))
		}
	case []any:
		if !hasType(schema, "array") {
			fail("rendered an array but the schema type is %v", schemaTypes(schema))
			return
		}
		items, ok := schema["items"].(map[string]any)
		if !ok {
			fail("array schema has no items")
			return
		}
		for _, entry := range typed {
			d.validateInstance(items, entry, path, errs)
		}
	case string:
		if !hasType(schema, "string") {
			fail("rendered a string but the schema type is %v", schemaTypes(schema))
			return
		}
		if enum, ok := schema["enum"].([]any); ok && !slices.Contains(enum, any(typed)) {
			fail("value %q is not in the documented enum %v", typed, enum)
		}
		if schema["format"] == "date-time" {
			if _, err := time.Parse(time.RFC3339, typed); err != nil {
				fail("value %q is not an RFC 3339 date-time", typed)
			}
		}
	case float64:
		switch {
		case hasType(schema, "integer") && typed == math.Trunc(typed):
		case hasType(schema, "number"):
		default:
			fail("rendered number %v but the schema type is %v", typed, schemaTypes(schema))
		}
	case bool:
		if !hasType(schema, "boolean") {
			fail("rendered a boolean but the schema type is %v", schemaTypes(schema))
		}
	default:
		fail("unexpected decoded JSON type %T", value)
	}
}

// lookupDottedPath resolves one dotted key path (arrays transparent, map keys
// matched through additionalProperties) from the given schema.
func (d openAPIDoc) lookupDottedPath(root map[string]any, dotted string) error {
	node := root
	for _, segment := range strings.Split(dotted, ".") {
		schema, err := d.resolve(node)
		if err != nil {
			return err
		}
		for hasType(schema, "array") {
			items, ok := schema["items"].(map[string]any)
			if !ok {
				return fmt.Errorf("array schema without items before %q", segment)
			}
			if schema, err = d.resolve(items); err != nil {
				return err
			}
		}
		if prop, ok := schemaProperties(schema)[segment].(map[string]any); ok {
			node = prop
			continue
		}
		if extra, ok := schema["additionalProperties"].(map[string]any); ok {
			node = extra
			continue
		}
		return fmt.Errorf("segment %q is not documented", segment)
	}
	return nil
}

// walkSchemaNodes visits every mapping in the document with its JSON pointer.
// It skips example payloads, which are data rather than schema.
func walkSchemaNodes(node any, pointer string, visit func(pointer string, node map[string]any)) {
	switch typed := node.(type) {
	case map[string]any:
		visit(pointer, typed)
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if key == "example" || key == "examples" {
				continue
			}
			escaped := strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
			walkSchemaNodes(typed[key], pointer+"/"+escaped, visit)
		}
	case []any:
		for index, entry := range typed {
			walkSchemaNodes(entry, pointer+"/"+strconv.Itoa(index), visit)
		}
	}
}

// goWireChecker compares a Go JSON wire type against a schema: every json
// field is a documented property and every property is a json field, required
// matches the absence of omitempty, scalar types agree, and a field that can
// encode null (a nil slice, map, or pointer without omitempty) is either
// nullable in the schema or recorded in nonNull with the builder that
// guarantees it is never nil.
type goWireChecker struct {
	doc     openAPIDoc
	nonNull map[string]string
	used    map[string]bool
	errs    []string
}

func newGoWireChecker(doc openAPIDoc, nonNull map[string]string) *goWireChecker {
	return &goWireChecker{doc: doc, nonNull: nonNull, used: map[string]bool{}}
}

func (c *goWireChecker) fail(path, format string, args ...any) {
	c.errs = append(c.errs, fmt.Sprintf("%s: %s", path, fmt.Sprintf(format, args...)))
}

var timeReflectType = reflect.TypeOf(time.Time{})

func (c *goWireChecker) compare(goType reflect.Type, node map[string]any, path string) {
	schema, err := c.doc.resolve(node)
	if err != nil {
		c.fail(path, "%v", err)
		return
	}
	for goType.Kind() == reflect.Pointer {
		goType = goType.Elem()
	}
	expect := func(want string) {
		if !hasType(schema, want) {
			c.fail(path, "Go type %s encodes %s but the schema type is %v", goType, want, schemaTypes(schema))
		}
	}
	switch goType.Kind() {
	case reflect.Struct:
		if goType == timeReflectType {
			expect("string")
			return
		}
		c.compareStruct(goType, schema, path)
	case reflect.Slice, reflect.Array:
		expect("array")
		items, ok := schema["items"].(map[string]any)
		if !ok {
			c.fail(path, "array schema has no items")
			return
		}
		c.compare(goType.Elem(), items, path)
	case reflect.Map:
		expect("object")
		extra, ok := schema["additionalProperties"].(map[string]any)
		if !ok {
			c.fail(path, "Go map %s needs an additionalProperties schema", goType)
			return
		}
		c.compare(goType.Elem(), extra, path)
	case reflect.String:
		expect("string")
	case reflect.Bool:
		expect("boolean")
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		expect("integer")
	case reflect.Float32, reflect.Float64:
		expect("number")
	default:
		c.fail(path, "unsupported Go kind %s", goType.Kind())
	}
}

func (c *goWireChecker) compareStruct(goType reflect.Type, schema map[string]any, path string) {
	if !hasType(schema, "object") {
		c.fail(path, "Go struct %s but the schema type is %v", goType, schemaTypes(schema))
		return
	}
	props := schemaProperties(schema)
	required := requiredNames(schema)
	seen := map[string]bool{}
	for _, field := range goJSONFields(goType) {
		seen[field.name] = true
		fieldPath := joinJSONPath(path, field.name)
		propNode, ok := props[field.name].(map[string]any)
		if !ok {
			c.fail(fieldPath, "Go %s emits this key but the schema has no such property", goType)
			continue
		}
		switch {
		case field.omitempty && required[field.name]:
			c.fail(fieldPath, "listed in required but the Go field is omitempty")
		case !field.omitempty && !required[field.name]:
			c.fail(fieldPath, "always emitted (no omitempty) but missing from required")
		}
		kind := field.typ.Kind()
		nilable := kind == reflect.Slice || kind == reflect.Map || kind == reflect.Pointer
		nullable := hasType(propNode, "null")
		switch {
		case nullable && field.omitempty:
			c.fail(fieldPath, "nullable in the schema but omitempty in Go, so null is never emitted")
		case nullable && !nilable:
			c.fail(fieldPath, "nullable in the schema but Go type %s cannot encode null", field.typ)
		case !nullable && nilable && !field.omitempty:
			if _, ok := c.nonNull[fieldPath]; ok {
				c.used[fieldPath] = true
			} else {
				c.fail(fieldPath, "a nil Go %s without omitempty encodes null, but the schema does not allow null", field.typ)
			}
		}
		c.compare(field.typ, propNode, fieldPath)
	}
	for name := range props {
		if !seen[name] {
			c.fail(joinJSONPath(path, name), "schema property has no json field on Go %s", goType)
		}
	}
	for name := range required {
		if _, ok := props[name]; !ok {
			c.fail(joinJSONPath(path, name), "listed in required but not declared in properties")
		}
	}
}

// goJSONField is one encoding/json-visible struct field.
type goJSONField struct {
	name      string
	omitempty bool
	typ       reflect.Type
}

// goJSONFields lists the fields encoding/json emits for a struct type,
// flattening untagged embedded structs the way encoding/json does.
func goJSONFields(goType reflect.Type) []goJSONField {
	var out []goJSONField
	for index := range goType.NumField() {
		field := goType.Field(index)
		tag := field.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, options, _ := strings.Cut(tag, ",")
		if field.Anonymous && name == "" && field.Type.Kind() == reflect.Struct {
			out = append(out, goJSONFields(field.Type)...)
			continue
		}
		if !field.IsExported() {
			continue
		}
		if name == "" {
			name = field.Name
		}
		optionList := strings.Split(options, ",")
		out = append(out, goJSONField{
			name:      name,
			omitempty: slices.Contains(optionList, "omitempty") || slices.Contains(optionList, "omitzero"),
			typ:       field.Type,
		})
	}
	return out
}

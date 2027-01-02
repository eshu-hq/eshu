// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack_test

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	sdkmanifest "github.com/eshu-hq/eshu-sdk/rulepack/manifest"

	contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/contract/phase"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/bundled"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
)

const (
	manifestSchemaPath = "../../../../specs/schemas/rule-pack-manifest.v1.schema.json"
	manifestSchemaID   = "https://eshu.dev/schemas/rule-pack-manifest/v1/rule-pack-manifest.v1.schema.json"
)

func loadJSONSchema(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read schema %s: %v", path, err)
	}
	var schema map[string]any
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("schema %s is not valid JSON: %v", path, err)
	}
	return schema
}

func structJSONTags(rt reflect.Type) (all, required []string) {
	for i := 0; i < rt.NumField(); i++ {
		tag := rt.Field(i).Tag.Get("json")
		name, opts, _ := strings.Cut(tag, ",")
		all = append(all, name)
		if !strings.Contains(opts, "omitempty") {
			required = append(required, name)
		}
	}
	slices.Sort(all)
	slices.Sort(required)
	return all, required
}

func mapKeysSorted(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func schemaEnum(node any) []string {
	var out []string
	for _, v := range node.(map[string]any)["enum"].([]any) {
		out = append(out, v.(string))
	}
	slices.Sort(out)
	return out
}

// TestManifestSchemaMatchesGoTypes keeps specs/schemas/rule-pack-manifest.v1.schema.json
// in lockstep with rulepack.Manifest and its nested structs, tags, bounds, and enums.
func TestManifestSchemaMatchesGoTypes(t *testing.T) {
	t.Parallel()

	schema := loadJSONSchema(t, manifestSchemaPath)
	if got, _ := schema["$id"].(string); got != manifestSchemaID {
		t.Errorf("schema $id = %q, want %q", got, manifestSchemaID)
	}

	props := schema["properties"].(map[string]any)
	if got := props["api_version"].(map[string]any)["const"]; got != rulepack.ManifestAPIVersion {
		t.Errorf("api_version const = %v, want %q", got, rulepack.ManifestAPIVersion)
	}
	if got := int(props["packs"].(map[string]any)["maxItems"].(float64)); got != sdkmanifest.MaxManifestPacks {
		t.Errorf("packs maxItems = %d, want %d", got, sdkmanifest.MaxManifestPacks)
	}

	defs := schema["$defs"].(map[string]any)
	cases := map[string]struct {
		node map[string]any
		typ  reflect.Type
	}{
		"Manifest":        {schema, reflect.TypeOf(rulepack.Manifest{})},
		"Entry":           {defs["entry"].(map[string]any), reflect.TypeOf(rulepack.Entry{})},
		"Grants":          {defs["grants"].(map[string]any), reflect.TypeOf(rulepack.Grants{})},
		"EdgeBinding":     {defs["edge_binding"].(map[string]any), reflect.TypeOf(rulepack.EdgeBinding{})},
		"DeltaRetraction": {defs["delta_retraction"].(map[string]any), reflect.TypeOf(rulepack.DeltaRetraction{})},
	}
	for name, tc := range cases {
		all, required := structJSONTags(tc.typ)
		if got := mapKeysSorted(tc.node["properties"].(map[string]any)); !slices.Equal(got, all) {
			t.Errorf("%s: schema properties %v != Go json tags %v", name, got, all)
		}
		if tc.node["additionalProperties"] != false {
			t.Errorf("%s: schema must set additionalProperties false", name)
		}
		var schemaRequired []string
		if r, ok := tc.node["required"].([]any); ok {
			for _, v := range r {
				schemaRequired = append(schemaRequired, v.(string))
			}
		}
		for _, field := range required {
			if !slices.Contains(schemaRequired, field) {
				t.Errorf("%s: Go field %q has no omitempty but is not required in schema", name, field)
			}
		}
		for i := 0; i < tc.typ.NumField(); i++ {
			f := tc.typ.Field(i)
			jsonName, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			yamlName, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
			if jsonName != yamlName {
				t.Errorf("%s.%s: json tag %q != yaml tag %q", name, f.Name, jsonName, yamlName)
			}
		}
	}

	entryProps := defs["entry"].(map[string]any)["properties"].(map[string]any)
	wantLanes := []string{
		contractdomain.WorkerLaneCloudInfra,
		contractdomain.WorkerLaneCodeSearch,
		contractdomain.WorkerLaneCorrelation,
		contractdomain.WorkerLaneVulnImpact,
	}
	slices.Sort(wantLanes)
	if got := schemaEnum(entryProps["worker_lane"]); !slices.Equal(got, wantLanes) {
		t.Errorf("worker_lane enum = %v, want %v", got, wantLanes)
	}

	wantPhases := []string{string(phase.PhaseCanonicalNodesCommitted)}
	if got := schemaEnum(defs["phase"]); !slices.Equal(got, wantPhases) {
		t.Errorf("phase enum = %v, want %v", got, wantPhases)
	}

	wantKeyspaces := []string{
		string(phase.KeyspaceAPIEndpointRepoPath),
		string(phase.KeyspaceCloudResourceUID),
		string(phase.KeyspaceCodeEntitiesUID),
		string(phase.KeyspaceCrossRepoEvidence),
		string(phase.KeyspaceDeployableUnitUID),
		string(phase.KeyspaceKubernetesWorkloadUID),
		string(phase.KeyspaceRepoWorkloadPresence),
		string(phase.KeyspaceSecurityGroupEndpointUID),
		string(phase.KeyspaceSecurityGroupRuleUID),
		string(phase.KeyspaceServiceUID),
		string(phase.KeyspaceTerraformModuleUID),
		string(phase.KeyspaceTerraformResourceUID),
		string(phase.KeyspaceWebhookEventUID),
	}
	slices.Sort(wantKeyspaces)
	gotKeyspaces := schemaEnum(defs["keyspace"])
	if !slices.Equal(gotKeyspaces, wantKeyspaces) {
		t.Errorf("keyspace enum = %v, want %v", gotKeyspaces, wantKeyspaces)
	}
	for _, ks := range gotKeyspaces {
		if !phase.Keyspace(ks).Valid() {
			t.Errorf("schema keyspace %q fails phase.Keyspace.Valid()", ks)
		}
	}

	wantPropTypes := []string{
		string(rulepack.PropertyTypeBool),
		string(rulepack.PropertyTypeInt),
		string(rulepack.PropertyTypeString),
		string(rulepack.PropertyTypeStringList),
	}
	slices.Sort(wantPropTypes)
	propTypeSchema := entryProps["property_types"].(map[string]any)["additionalProperties"]
	if got := schemaEnum(propTypeSchema); !slices.Equal(got, wantPropTypes) {
		t.Errorf("property_types enum = %v, want %v", got, wantPropTypes)
	}

	wantDeltaModes := []string{
		rulepack.DeltaRetractionCandidatePathsWholeRepo,
		rulepack.DeltaRetractionRepoPathFenced,
	}
	slices.Sort(wantDeltaModes)
	deltaProps := defs["delta_retraction"].(map[string]any)["properties"].(map[string]any)
	if got := schemaEnum(deltaProps["mode"]); !slices.Equal(got, wantDeltaModes) {
		t.Errorf("delta_retraction.mode enum = %v, want %v", got, wantDeltaModes)
	}
}

func TestBundledManifestConformsToSchema(t *testing.T) {
	t.Parallel()

	schema := loadJSONSchema(t, manifestSchemaPath)
	raw, err := bundled.FS.ReadFile(rulepack.ManifestFileName)
	if err != nil {
		t.Fatalf("read bundled manifest: %v", err)
	}
	m, err := rulepack.DecodeManifest(raw)
	if err != nil {
		t.Fatalf("DecodeManifest(bundled): %v", err)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("Manifest.Validate(bundled): %v", err)
	}
	doc := marshalToGeneric(t, m)
	if err := validateJSONSchema(schema, schema, doc, "$"); err != nil {
		t.Fatalf("bundled manifest violates schema: %v", err)
	}
}

func TestManifestSchemaRejectsMalformedDocuments(t *testing.T) {
	t.Parallel()

	schema := loadJSONSchema(t, manifestSchemaPath)
	base := map[string]any{
		"api_version": rulepack.ManifestAPIVersion,
		"packs": []any{
			map[string]any{
				"file":               "packs/example.yaml",
				"digest":             "sha256:" + strings.Repeat("a", 64),
				"domain":             "example_domain",
				"worker_lane":        contractdomain.WorkerLaneCloudInfra,
				"readiness_keyspace": string(phase.KeyspaceCloudResourceUID),
				"readiness_phase":    string(phase.PhaseCanonicalNodesCommitted),
				"grants": map[string]any{
					"labels":     []any{"CloudResource"},
					"edge_types": []any{"LOGS_TO"},
				},
				"edges": map[string]any{
					"LOGS_TO": map[string]any{
						"source_label": "CloudResource",
						"source_key":   "uid",
						"target_label": "CloudResource",
						"target_key":   "uid",
					},
				},
			},
		},
	}
	encoded, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	mutate := func(fn func(doc map[string]any)) any {
		var doc map[string]any
		if err := json.Unmarshal(encoded, &doc); err != nil {
			t.Fatal(err)
		}
		fn(doc)
		return doc
	}
	entry := func(doc map[string]any) map[string]any {
		return doc["packs"].([]any)[0].(map[string]any)
	}

	if err := validateJSONSchema(schema, schema, mutate(func(map[string]any) {}), "$"); err != nil {
		t.Fatalf("valid baseline manifest rejected: %v", err)
	}

	cases := map[string]any{
		"unknown top-level field": mutate(func(d map[string]any) { d["extra"] = true }),
		"wrong api_version":       mutate(func(d map[string]any) { d["api_version"] = "rule-pack-manifest/v2" }),
		"bad digest format":       mutate(func(d map[string]any) { entry(d)["digest"] = "sha256:nothex" }),
		"parent traversal file":   mutate(func(d map[string]any) { entry(d)["file"] = "../escape.yaml" }),
		"absolute file":           mutate(func(d map[string]any) { entry(d)["file"] = "/abs/pack.yaml" }),
		"dot segment file":        mutate(func(d map[string]any) { entry(d)["file"] = "./packs/example.yaml" }),
		"whitespace padded file":  mutate(func(d map[string]any) { entry(d)["file"] = " packs/example.yaml" }),
		"unknown worker_lane":     mutate(func(d map[string]any) { entry(d)["worker_lane"] = "reducer-unknown" }),
		"half readiness":          mutate(func(d map[string]any) { delete(entry(d), "readiness_phase") }),
		"half publish":            mutate(func(d map[string]any) { entry(d)["publish_keyspace"] = "cloud_resource_uid" }),
		"prefixes without phase": mutate(func(d map[string]any) {
			delete(entry(d), "readiness_keyspace")
			delete(entry(d), "readiness_phase")
			entry(d)["readiness_entity_key_prefixes"] = []any{"p:"}
		}),
		"unknown property_type": mutate(func(d map[string]any) { entry(d)["property_types"] = map[string]any{"x": "float"} }),
		"both source_key and keys": mutate(func(d map[string]any) {
			entry(d)["edges"].(map[string]any)["LOGS_TO"].(map[string]any)["source_keys"] = []any{"uid"}
		}),
		"fenced with candidates": mutate(func(d map[string]any) {
			entry(d)["delta_retraction"] = map[string]any{"mode": "repo_path_fenced", "repo_property": "r", "path_property": "p", "candidate_paths": []any{"a"}}
		}),
		"candidate mode empty": mutate(func(d map[string]any) {
			entry(d)["delta_retraction"] = map[string]any{"mode": "candidate_paths_whole_repo"}
		}),
		"stub labels without adopt": mutate(func(d map[string]any) { entry(d)["adopt_unowned_stub_labels"] = []any{"CodeownerTeam"} }),
	}
	for name, doc := range cases {
		if err := validateJSONSchema(schema, schema, doc, "$"); err == nil {
			t.Errorf("%s: schema accepted malformed manifest", name)
		}
	}
}

func marshalToGeneric(t *testing.T, v any) any {
	t.Helper()
	encoded, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var doc any
	if err := json.Unmarshal(encoded, &doc); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	return doc
}

// validateJSONSchema validates doc against a Draft 2020-12 JSON Schema using
// only the exact keywords present in specs/schemas/*.schema.json, failing
// closed on any unrecognized keyword.
func validateJSONSchema(root, node map[string]any, value any, at string) error {
	if r, ok := node["$ref"].(string); ok {
		target := root
		for _, part := range strings.Split(strings.TrimPrefix(r, "#/"), "/") {
			target = target[part].(map[string]any)
		}
		return validateJSONSchema(root, target, value, at)
	}
	for keyword, spec := range node {
		var err error
		switch keyword {
		case "$schema", "$id", "title", "description", "default", "$defs":
		case "type":
			err = checkSchemaType(spec.(string), value, at)
		case "const":
			if !reflect.DeepEqual(spec, value) {
				err = fmt.Errorf("%s: want const %v, got %v", at, spec, value)
			}
		case "enum":
			if !slices.ContainsFunc(spec.([]any), func(c any) bool { return reflect.DeepEqual(c, value) }) {
				err = fmt.Errorf("%s: %v is not in enum %v", at, value, spec)
			}
		case "pattern":
			if s, ok := value.(string); ok && !regexp.MustCompile(spec.(string)).MatchString(s) {
				err = fmt.Errorf("%s: %q does not match %s", at, s, spec)
			}
		case "minLength", "maxLength":
			if s, ok := value.(string); ok {
				n := float64(len(s))
				if (keyword == "minLength" && n < spec.(float64)) || (keyword == "maxLength" && n > spec.(float64)) {
					err = fmt.Errorf("%s: length %v violates %s %v", at, n, keyword, spec)
				}
			}
		case "minimum", "maximum":
			if n, ok := value.(float64); ok {
				if (keyword == "minimum" && n < spec.(float64)) || (keyword == "maximum" && n > spec.(float64)) {
					err = fmt.Errorf("%s: %v violates %s %v", at, n, keyword, spec)
				}
			}
		case "minItems", "maxItems", "items":
			err = checkSchemaArray(root, keyword, spec, value, at)
		case "required", "properties", "additionalProperties", "maxProperties", "propertyNames":
			err = checkSchemaObject(root, node, keyword, spec, value, at)
		case "allOf":
			for _, sub := range spec.([]any) {
				if err = validateJSONSchema(root, sub.(map[string]any), value, at); err != nil {
					break
				}
			}
		case "oneOf":
			matches := 0
			for _, sub := range spec.([]any) {
				if validateJSONSchema(root, sub.(map[string]any), value, at) == nil {
					matches++
				}
			}
			if matches != 1 {
				err = fmt.Errorf("%s: matches %d of oneOf branches, want exactly 1", at, matches)
			}
		case "anyOf":
			matches := 0
			for _, sub := range spec.([]any) {
				if validateJSONSchema(root, sub.(map[string]any), value, at) == nil {
					matches++
				}
			}
			if matches == 0 {
				err = fmt.Errorf("%s: matches 0 of anyOf branches, want at least 1", at)
			}
		case "if", "then":
			if keyword == "then" {
				if validateJSONSchema(root, node["if"].(map[string]any), value, at) == nil {
					err = validateJSONSchema(root, spec.(map[string]any), value, at)
				}
			}
		default:
			err = fmt.Errorf("%s: validator does not support keyword %q", at, keyword)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func checkSchemaType(want string, value any, at string) error {
	ok := false
	switch want {
	case "object":
		_, ok = value.(map[string]any)
	case "array":
		_, ok = value.([]any)
	case "string":
		_, ok = value.(string)
	case "number":
		_, ok = value.(float64)
	case "integer":
		n, isNum := value.(float64)
		ok = isNum && n == float64(int64(n))
	case "boolean":
		_, ok = value.(bool)
	}
	if !ok {
		return fmt.Errorf("%s: want %s, got %T", at, want, value)
	}
	return nil
}

func checkSchemaArray(root map[string]any, keyword string, spec, value any, at string) error {
	list, ok := value.([]any)
	if !ok {
		return nil
	}
	switch keyword {
	case "minItems":
		if float64(len(list)) < spec.(float64) {
			return fmt.Errorf("%s: %d items, want at least %v", at, len(list), spec)
		}
	case "maxItems":
		if float64(len(list)) > spec.(float64) {
			return fmt.Errorf("%s: %d items, want at most %v", at, len(list), spec)
		}
	case "items":
		for i, item := range list {
			if err := validateJSONSchema(root, spec.(map[string]any), item, fmt.Sprintf("%s[%d]", at, i)); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkSchemaObject(root, node map[string]any, keyword string, spec, value any, at string) error {
	obj, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	props, _ := node["properties"].(map[string]any)
	switch keyword {
	case "required":
		for _, name := range spec.([]any) {
			if _, present := obj[name.(string)]; !present {
				return fmt.Errorf("%s: missing required %q", at, name)
			}
		}
	case "maxProperties":
		if float64(len(obj)) > spec.(float64) {
			return fmt.Errorf("%s: %d properties, want at most %v", at, len(obj), spec)
		}
	case "propertyNames":
		for name := range obj {
			if err := validateJSONSchema(root, spec.(map[string]any), name, at+"."+name); err != nil {
				return err
			}
		}
	case "properties":
		for name, sub := range props {
			child, present := obj[name]
			if !present {
				continue
			}
			if b, isBool := sub.(bool); isBool {
				if !b {
					return fmt.Errorf("%s: property %q is not allowed here", at, name)
				}
				continue
			}
			if err := validateJSONSchema(root, sub.(map[string]any), child, at+"."+name); err != nil {
				return err
			}
		}
	case "additionalProperties":
		for name, child := range obj {
			if _, declared := props[name]; declared {
				continue
			}
			switch s := spec.(type) {
			case bool:
				if !s {
					return fmt.Errorf("%s: unknown property %q", at, name)
				}
			case map[string]any:
				if err := validateJSONSchema(root, s, child, at+"."+name); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

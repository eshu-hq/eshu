// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pack_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

const schemaPath = "../../../../specs/schemas/correlation-pack.v1.schema.json"

func loadSchema(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("schema is not valid JSON: %v", err)
	}
	return schema
}

// jsonTags returns the json field names of a struct and which are required
// (no omitempty).
func jsonTags(rt reflect.Type) (all, required []string) {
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

func keysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// TestSchemaMatchesGoTypes keeps the committed schema and the typed decoder
// from drifting: same property names per object, required covers every
// non-omitempty field, every Go yaml tag equals its json tag, and the hard caps
// and enums match the Go constants.
func TestSchemaMatchesGoTypes(t *testing.T) {
	t.Parallel()

	schema := loadSchema(t)
	if got, _ := schema["$id"].(string); got != "https://eshu.dev/schemas/correlation-pack/v1/correlation-pack.v1.schema.json" {
		t.Errorf("schema $id = %q, want %q", got, "https://eshu.dev/schemas/correlation-pack/v1/correlation-pack.v1.schema.json")
	}
	defs := schema["$defs"].(map[string]any)
	cases := map[string]struct {
		node map[string]any
		typ  reflect.Type
	}{
		"Pack":          {schema, reflect.TypeOf(pack.Pack{})},
		"Metadata":      {defs["metadata"].(map[string]any), reflect.TypeOf(pack.Metadata{})},
		"Input":         {defs["input"].(map[string]any), reflect.TypeOf(pack.Input{})},
		"Index":         {defs["index"].(map[string]any), reflect.TypeOf(pack.Index{})},
		"JoinSpec":      {defs["join_spec"].(map[string]any), reflect.TypeOf(pack.JoinSpec{})},
		"RollupClass":   {defs["rollup_class"].(map[string]any), reflect.TypeOf(pack.RollupClass{})},
		"RollupCollect": {defs["rollup_collect"].(map[string]any), reflect.TypeOf(pack.RollupCollect{})},
		"Rule":          {defs["rule"].(map[string]any), reflect.TypeOf(pack.Rule{})},
		"ForEach":       {defs["for_each"].(map[string]any), reflect.TypeOf(pack.ForEach{})},
		"Expr":          {defs["expr"].(map[string]any), reflect.TypeOf(pack.Expr{})},
		"StableID":      {defs["stable_id"].(map[string]any), reflect.TypeOf(pack.StableID{})},
		"Normalizer":    {defs["normalizer"].(map[string]any), reflect.TypeOf(pack.Normalizer{})},
		"Predicate":     {defs["predicate"].(map[string]any), reflect.TypeOf(pack.Predicate{})},
		"Output":        {defs["output"].(map[string]any), reflect.TypeOf(pack.Output{})},
		"Retraction":    {defs["retraction"].(map[string]any), reflect.TypeOf(pack.Retraction{})},
		"Limits":        {defs["limits"].(map[string]any), reflect.TypeOf(pack.Limits{})},
	}
	for name, tc := range cases {
		all, required := jsonTags(tc.typ)
		if got := keysOf(tc.node["properties"].(map[string]any)); !slices.Equal(got, all) {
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
				t.Errorf("%s: Go field %q has no omitempty but is not required in the schema", name, field)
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

	limitProps := defs["limits"].(map[string]any)["properties"].(map[string]any)
	for field, want := range map[string]int{
		"max_rules": pack.HardMaxRules, "max_matches": pack.HardMaxMatches, "max_for_each": pack.HardMaxForEach,
		"max_intents": pack.HardMaxIntents, "max_expression_depth": pack.HardMaxExpressionDepth,
		"max_input_facts": pack.HardMaxInputFacts,
	} {
		if got := limitProps[field].(map[string]any)["maximum"].(float64); int(got) != want {
			t.Errorf("limits.%s maximum = %v, want hard cap %d", field, got, want)
		}
	}

	enumOf := func(node any) []string {
		var out []string
		for _, v := range node.(map[string]any)["enum"].([]any) {
			out = append(out, v.(string))
		}
		slices.Sort(out)
		return out
	}
	enums := []struct {
		name string
		node any
		want []string
	}{
		{
			"rule kind", defs["rule"].(map[string]any)["properties"].(map[string]any)["kind"],
			[]string{"extract_key", "match", "rollup", "admit", "derive", "explain"},
		},
		{
			"predicate op", defs["predicate"].(map[string]any)["properties"].(map[string]any)["op"],
			[]string{
				string(pack.PredEquals), string(pack.PredNotEquals), string(pack.PredIn), string(pack.PredExists),
				string(pack.PredIsTrue), string(pack.PredAllOf), string(pack.PredAnyOf), string(pack.PredNot),
				string(pack.PredAggregate), string(pack.PredListEmpty),
			},
		},
		{
			"normalizer op", defs["normalizer"].(map[string]any)["properties"].(map[string]any)["op"],
			[]string{
				string(pack.NormTrim), string(pack.NormLower), string(pack.NormUpper), string(pack.NormARNTail),
				string(pack.NormStripPrefix), string(pack.NormStripSuffix), string(pack.NormRegexExtract),
				string(pack.NormCIDRCanonical),
				string(pack.NormPortToken),
			},
		},
		{
			"output kind", defs["output"].(map[string]any)["properties"].(map[string]any)["kind"],
			[]string{string(pack.OutputNode), string(pack.OutputEdge), string(pack.OutputNodeProperties), string(pack.OutputFinding)},
		},
		{
			"tie policy", schema["properties"].(map[string]any)["tie_policy"],
			[]string{string(pack.TieAbstainAmbiguous), string(pack.TieAbstainOnConflict)},
		},
		{
			"conflict policy", defs["index"].(map[string]any)["properties"].(map[string]any)["conflict_policy"],
			[]string{string(pack.ConflictFirstWriterWins), string(pack.ConflictMarkAmbiguous)},
		},
		{
			"scope", defs["input"].(map[string]any)["properties"].(map[string]any)["scope"],
			[]string{string(pack.ScopeSame), string(pack.ScopeCross)},
		},
		{
			"aggregate mode", defs["predicate"].(map[string]any)["properties"].(map[string]any)["mode"],
			[]string{string(pack.AggregateAll), string(pack.AggregateAny), string(pack.AggregateNone)},
		},
		{
			"rollup collect mode", defs["rollup_collect"].(map[string]any)["properties"].(map[string]any)["mode"],
			[]string{string(pack.RollupCollectUniqueValues), string(pack.RollupCollectMaxInt)},
		},
	}
	for _, e := range enums {
		want := slices.Clone(e.want)
		slices.Sort(want)
		if got := enumOf(e.node); !slices.Equal(got, want) {
			t.Errorf("%s: schema enum %v != Go constants %v", e.name, got, want)
		}
	}
	// Truth-level enums exclude exact because core caps packs at derived.
	wantTruth := []string{string(pack.TruthLevelDerived), string(pack.TruthLevelFallback), string(pack.TruthLevelPartial)}
	for name, node := range map[string]any{
		"truth_ceiling": schema["properties"].(map[string]any)["truth_ceiling"],
		"truth_level":   defs["output"].(map[string]any)["properties"].(map[string]any)["truth_level"],
	} {
		if got := enumOf(node); !slices.Equal(got, wantTruth) {
			t.Errorf("%s: schema enum %v, want %v (exact is above CoreTruthCeiling %q)", name, got, wantTruth, pack.CoreTruthCeiling)
		}
	}
}

func TestPilotPacksConformToSchema(t *testing.T) {
	t.Parallel()

	schema := loadSchema(t)
	paths, _ := filepath.Glob("testdata/aws/*.yaml")
	for _, path := range paths {
		p, err := pack.Decode(mustRead(t, path))
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		var doc any
		if err := json.Unmarshal(encoded, &doc); err != nil {
			t.Fatal(err)
		}
		if err := validateSchema(schema, schema, doc, "$"); err != nil {
			t.Errorf("%s: %v", filepath.Base(path), err)
		}
	}
}

// TestExplicitZeroConfidenceSurvivesEncodingAndConformsToSchema pins the
// pointer fields: an admit rule that states confidence 0 and min_confidence 0
// is valid, marshals both keys (omitempty must not drop a non-nil zero), still
// conforms to the schema, and decodes back with the zeros present.
func TestExplicitZeroConfidenceSurvivesEncodingAndConformsToSchema(t *testing.T) {
	t.Parallel()

	p, err := pack.Decode(readPilot(t, "ec2_uses_profile"))
	if err != nil {
		t.Fatal(err)
	}
	idx := ruleIdx(t, p, "admit-ec2-uses-profile")
	p.Rules[idx].Confidence, p.Rules[idx].MinConfidence = ptr(0.0), ptr(0.0)
	if err := p.Validate(); err != nil {
		t.Fatalf("Validate() with explicit zero confidences error = %v, want nil", err)
	}
	encoded, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(encoded, &doc); err != nil {
		t.Fatal(err)
	}
	rule := doc["rules"].([]any)[idx].(map[string]any)
	for _, key := range []string{"confidence", "min_confidence"} {
		if v, ok := rule[key]; !ok || v != 0.0 {
			t.Fatalf("marshaled rule %s = %v (present=%t), want explicit 0", key, v, ok)
		}
	}
	schema := loadSchema(t)
	if err := validateSchema(schema, schema, doc, "$"); err != nil {
		t.Fatalf("explicit zero confidences violate the schema: %v", err)
	}
	decoded, err := pack.Decode(encoded)
	if err != nil {
		t.Fatalf("Decode(marshaled pack) error = %v", err)
	}
	if c, m := decoded.Rules[idx].Confidence, decoded.Rules[idx].MinConfidence; c == nil || m == nil || *c != 0 || *m != 0 {
		t.Fatalf("decoded confidences = %v, %v, want explicit zeros", c, m)
	}

	// The omission the schema forbids is rejected by Go too, so both agree.
	delete(rule, "confidence")
	if err := validateSchema(schema, schema, doc, "$"); err == nil {
		t.Fatal("schema accepted an admit rule without confidence")
	}
	omitted, _ := json.Marshal(doc)
	if _, err := pack.Decode(omitted); !errors.Is(err, pack.ErrInvalid) {
		t.Fatalf("Decode(admit without confidence) error = %v, want ErrInvalid", err)
	}
}

func TestSchemaRejectsMalformedDocuments(t *testing.T) {
	t.Parallel()

	schema := loadSchema(t)
	base, err := pack.Decode(readPilot(t, "ec2_block_device_kms_posture"))
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(base)
	mutate := func(fn func(doc map[string]any)) any {
		var doc map[string]any
		_ = json.Unmarshal(encoded, &doc)
		fn(doc)
		return doc
	}
	rules := func(doc map[string]any) []any { return doc["rules"].([]any) }
	tests := map[string]any{
		"unknown top-level field":   mutate(func(d map[string]any) { d["extra"] = 1 }),
		"missing limits":            mutate(func(d map[string]any) { delete(d, "limits") }),
		"limit above hard cap":      mutate(func(d map[string]any) { d["limits"].(map[string]any)["max_intents"] = 10001 }),
		"wrong api version":         mutate(func(d map[string]any) { d["api_version"] = "correlation-pack/v2" }),
		"truth ceiling exact":       mutate(func(d map[string]any) { d["truth_ceiling"] = "exact" }),
		"rule of wrong kind field":  mutate(func(d map[string]any) { rules(d)[0].(map[string]any)["emit"] = []any{"x"} }),
		"match without max_matches": mutate(func(d map[string]any) { delete(rules(d)[1].(map[string]any), "max_matches") }),
		"expr with two sources":     mutate(func(d map[string]any) { rules(d)[0].(map[string]any)["key"].(map[string]any)["literal"] = "x" }),
		"confidence above one":      mutate(func(d map[string]any) { rules(d)[2].(map[string]any)["confidence"] = 1.5 }),
	}
	for name, doc := range tests {
		if err := validateSchema(schema, schema, doc, "$"); err == nil {
			t.Errorf("%s: schema accepted a malformed document", name)
		}
	}
	if err := validateSchema(schema, schema, mutate(func(map[string]any) {}), "$"); err != nil {
		t.Errorf("unmutated document rejected: %v", err)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// validateSchema is a minimal JSON Schema checker covering exactly the
// keywords the committed schema uses, so the schema is exercised without adding
// a dependency. It fails on a keyword it does not understand rather than
// ignoring it.
func validateSchema(root, node map[string]any, value any, at string) error {
	if r, ok := node["$ref"].(string); ok {
		target := root
		for _, part := range strings.Split(strings.TrimPrefix(r, "#/"), "/") {
			target = target[part].(map[string]any)
		}
		return validateSchema(root, target, value, at)
	}
	for keyword, spec := range node {
		var err error
		switch keyword {
		case "$schema", "$id", "title", "description", "default", "$defs":
		case "type":
			err = checkType(spec.(string), value, at)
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
			err = checkArray(root, keyword, spec, value, at)
		case "required", "properties", "additionalProperties", "maxProperties", "propertyNames":
			err = checkObject(root, node, keyword, spec, value, at)
		case "allOf":
			for _, sub := range spec.([]any) {
				if err = validateSchema(root, sub.(map[string]any), value, at); err != nil {
					break
				}
			}
		case "oneOf":
			matches := 0
			for _, sub := range spec.([]any) {
				if validateSchema(root, sub.(map[string]any), value, at) == nil {
					matches++
				}
			}
			if matches != 1 {
				err = fmt.Errorf("%s: matches %d of oneOf branches, want exactly 1", at, matches)
			}
		case "anyOf":
			matches := 0
			for _, sub := range spec.([]any) {
				if validateSchema(root, sub.(map[string]any), value, at) == nil {
					matches++
				}
			}
			if matches == 0 {
				err = fmt.Errorf("%s: matches 0 of anyOf branches, want at least 1", at)
			}
		case "if", "then":
			if keyword == "then" {
				if validateSchema(root, node["if"].(map[string]any), value, at) == nil {
					err = validateSchema(root, spec.(map[string]any), value, at)
				}
			}
		default:
			err = fmt.Errorf("%s: test validator does not support keyword %q", at, keyword)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func checkType(want string, value any, at string) error {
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

func checkArray(root map[string]any, keyword string, spec, value any, at string) error {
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
			if err := validateSchema(root, spec.(map[string]any), item, fmt.Sprintf("%s[%d]", at, i)); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkObject(root, node map[string]any, keyword string, spec, value any, at string) error {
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
			if err := validateSchema(root, spec.(map[string]any), name, at+"."+name); err != nil {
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
			if err := validateSchema(root, sub.(map[string]any), child, at+"."+name); err != nil {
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
				if err := validateSchema(root, s, child, at+"."+name); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package activation

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
)

// integerFieldPaths walks the decode tree of typ and returns the path of every
// integer-kind field. IsConfiguration turns a decode error into "this is an
// activation document", and PostgreSQL jsonb re-renders an exponent literal
// such as 1e2 as 100. An integer field in Config would therefore decode the
// stored text but fail on the raw text (or the reverse), splitting startup and
// scheduler verdicts for one document (#11722). Config holds only strings,
// structs, and json.RawMessage so a number literal fails or passes the same way
// in any rendering.
func integerFieldPaths(typ reflect.Type, path string, seen map[reflect.Type]bool) []string {
	if typ == reflect.TypeOf(json.RawMessage(nil)) {
		return nil // opaque bytes: the decoder never interprets a number in them
	}
	switch typ.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array:
		return integerFieldPaths(typ.Elem(), path+"[]", seen)
	case reflect.Map:
		return integerFieldPaths(typ.Elem(), path+"{}", seen)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return []string{fmt.Sprintf("%s (%s)", path, typ)}
	case reflect.Struct:
		if seen[typ] {
			return nil
		}
		seen[typ] = true
		defer delete(seen, typ)
		var found []string
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			if !field.IsExported() || field.Tag.Get("json") == "-" {
				continue
			}
			found = append(found, integerFieldPaths(field.Type, path+"."+field.Name, seen)...)
		}
		return found
	default:
		return nil
	}
}

func walkIntegerFields(typ reflect.Type) []string {
	return integerFieldPaths(typ, typ.Name(), map[reflect.Type]bool{})
}

func TestConfigDecodeTreeHasNoIntegerFields(t *testing.T) {
	t.Parallel()

	if got := walkIntegerFields(reflect.TypeOf(Config{})); len(got) != 0 {
		t.Fatalf("activation.Config decode tree has integer fields %v: a decode error on an exponent number "+
			"would make IsConfiguration disagree between raw and jsonb-stored text (#11722)", got)
	}
}

// TestIntegerFieldWalkFlagsSeededViolations proves the walk catches an integer
// at any depth, so the guard above cannot pass by walking too little.
func TestIntegerFieldWalkFlagsSeededViolations(t *testing.T) {
	t.Parallel()

	type inner struct {
		Retries int `json:"retries"`
	}
	type seeded struct {
		Name   string          `json:"name"`
		Opaque json.RawMessage `json:"opaque"`
		Nested *inner          `json:"nested"`
		List   []inner         `json:"list"`
		Skip   int             `json:"-"`
		Small  uint8           `json:"small"`
	}
	got := walkIntegerFields(reflect.TypeOf(seeded{}))
	if len(got) != 3 {
		t.Fatalf("walkIntegerFields(seeded) = %v, want exactly the Nested, List, and Small integers", got)
	}
}

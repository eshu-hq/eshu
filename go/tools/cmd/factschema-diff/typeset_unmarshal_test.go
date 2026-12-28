// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"encoding/json"
	"reflect"
	"testing"
)

// TestTypeSetUnmarshalSortsArrayForm pins the canonical ordering: the JSON
// array form of a type set unmarshals sorted, so schema comparison is stable
// regardless of declaration order.
func TestTypeSetUnmarshalSortsArrayForm(t *testing.T) {
	t.Parallel()

	var got typeSet
	if err := json.Unmarshal([]byte(`["string","null","integer"]`), &got); err != nil {
		t.Fatalf("Unmarshal(array) error = %v", err)
	}
	want := typeSet{"integer", "null", "string"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Unmarshal(array) = %v, want %v", got, want)
	}
}

// TestTypeSetUnmarshalAcceptsSingleString pins the shorthand form: one bare
// JSON string is a one-member type set.
func TestTypeSetUnmarshalAcceptsSingleString(t *testing.T) {
	t.Parallel()

	var got typeSet
	if err := json.Unmarshal([]byte(`"object"`), &got); err != nil {
		t.Fatalf("Unmarshal(string) error = %v", err)
	}
	if want := (typeSet{"object"}); !reflect.DeepEqual(got, want) {
		t.Fatalf("Unmarshal(string) = %v, want %v", got, want)
	}
}

// TestTypeSetUnmarshalRejectsMalformedJSON pins the error passthrough: broken
// JSON is reported, never silently kept as an empty set.
func TestTypeSetUnmarshalRejectsMalformedJSON(t *testing.T) {
	t.Parallel()

	var got typeSet
	if err := json.Unmarshal([]byte(`["string",`), &got); err == nil {
		t.Fatal("Unmarshal(truncated array) = nil, want a JSON error")
	}
	var single typeSet
	if err := json.Unmarshal([]byte(`42`), &single); err == nil {
		t.Fatal("Unmarshal(number) = nil, want a JSON error")
	}
}

// TestSchemaPropertyUnmarshalRejectsMalformedJSON pins the error passthrough
// on the property decoder: broken property JSON is reported, never a
// zero-valued property that would read as an unconstrained schema.
func TestSchemaPropertyUnmarshalRejectsMalformedJSON(t *testing.T) {
	t.Parallel()

	var got schemaProperty
	if err := json.Unmarshal([]byte(`{"type":`), &got); err == nil {
		t.Fatal("Unmarshal(truncated property) = nil, want a JSON error")
	}
}

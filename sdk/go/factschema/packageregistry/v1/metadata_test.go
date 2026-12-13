// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

import (
	"encoding/json"
	"reflect"
	"strconv"
	"testing"
)

func TestPackageMetadataWireShape(t *testing.T) {
	t.Parallel()

	assertWireShape(t, `{"package_id":"p","licenses":["MIT"],"maintainers":["octo"]}`,
		Package{PackageID: "p", Licenses: []string{"MIT"}, Maintainers: []string{"octo"}})
}

func TestPackageVersionMetadataWireShape(t *testing.T) {
	t.Parallel()

	// false must survive the round trip: nil means "not checked".
	for _, present := range []bool{true, false} {
		wire := `{"package_id":"p","version_id":"v","version":"1.0.0","licenses":["Apache-2.0"],"attestations_present":` +
			strconv.FormatBool(present) + `}`
		assertWireShape(t, wire, PackageVersion{
			PackageID: "p", VersionID: "v", Version: "1.0.0",
			Licenses: []string{"Apache-2.0"}, AttestationsPresent: new(present),
		})
	}
}

func TestMetadataOmittedWhenUnset(t *testing.T) {
	t.Parallel()

	assertEncodes(t, Package{PackageID: "p"}, `{"package_id":"p"}`)
	assertEncodes(t, PackageVersion{PackageID: "p", VersionID: "v", Version: "1"},
		`{"package_id":"p","version_id":"v","version":"1"}`)
}

// assertWireShape decodes wire into T, requires every field to land on the
// struct field want names, and requires want to encode back to exactly wire.
func assertWireShape[T any](t *testing.T, wire string, want T) {
	t.Helper()
	var got T
	if err := json.Unmarshal([]byte(wire), &got); err != nil {
		t.Fatalf("unmarshal wire: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded = %#v, want %#v", got, want)
	}
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var gotWire, wantWire map[string]any
	if err := json.Unmarshal(encoded, &gotWire); err != nil {
		t.Fatalf("unmarshal encoded: %v", err)
	}
	if err := json.Unmarshal([]byte(wire), &wantWire); err != nil {
		t.Fatalf("unmarshal wire: %v", err)
	}
	if !reflect.DeepEqual(gotWire, wantWire) {
		t.Fatalf("encoded = %s, want %s", encoded, wire)
	}
}

// assertEncodes requires value to encode to exactly want, which pins the
// omitempty behavior of its optional fields.
func assertEncodes(t *testing.T, value any, want string) {
	t.Helper()
	got, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(got) != want {
		t.Fatalf("marshal = %s, want %s", got, want)
	}
}

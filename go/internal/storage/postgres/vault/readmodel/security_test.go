// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"reflect"
	"strings"
	"testing"
)

// forbiddenFragments name the material vault_inventory_current must never
// hold (#12262 security invariant): secret values, tokens, leases, and
// credentials.
var forbiddenFragments = []string{"secret", "token", "lease", "credential", "password", "value", "description", "ttl"}

// allowedNames are reviewed exceptions: fencing_token is the write fence,
// not a Vault token.
var allowedNames = map[string]bool{"fencing_token": true}

// forbiddenFragment returns the first forbidden fragment name contains, or
// "" when name is allowed.
func forbiddenFragment(name string) string {
	if allowedNames[name] {
		return ""
	}
	lower := strings.ToLower(name)
	for _, f := range forbiddenFragments {
		if strings.Contains(lower, f) {
			return f
		}
	}
	return ""
}

func assertNoForbidden(t *testing.T, where, name string) {
	t.Helper()
	if f := forbiddenFragment(name); f != "" {
		t.Errorf("%s field %q contains forbidden fragment %q", where, name, f)
	}
}

func TestInventoryColumnsCarryNoSecretMaterial(t *testing.T) {
	t.Parallel()
	for _, c := range inventoryTable.Columns {
		assertNoForbidden(t, "column", c.Name)
	}
}

func TestInventoryTypesCarryNoSecretMaterial(t *testing.T) {
	t.Parallel()
	for _, typ := range []reflect.Type{reflect.TypeOf(Entry{}), reflect.TypeOf(Rule{}), reflect.TypeOf(Metadata{})} {
		for i := range typ.NumField() {
			f := typ.Field(i)
			if f.Anonymous {
				continue
			}
			name := f.Name
			if tag := strings.Split(f.Tag.Get("json"), ",")[0]; tag != "" {
				name = tag
			}
			assertNoForbidden(t, typ.Name(), name)
			assertNoForbidden(t, typ.Name(), f.Name)
		}
	}
}

// TestForbiddenFragmentGuardIsSensitive proves the guard fires, so the
// negative tests above are not vacuous.
func TestForbiddenFragmentGuardIsSensitive(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"default_lease_ttl_seconds", "secret_value", "client_token", "Credentials"} {
		if forbiddenFragment(name) == "" {
			t.Errorf("guard did not flag %q", name)
		}
	}
	if forbiddenFragment("fencing_token") != "" || forbiddenFragment("mount_path") != "" {
		t.Error("guard flagged an allowed name")
	}
}

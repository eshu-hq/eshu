// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"testing"

	"github.com/eshu-hq/eshu-sdk/terraformschema"
)

// resetTerraformSchemaRegistryForTest drops the cached registry load so the
// next lookup reads ESHU_TERRAFORM_SCHEMA_DIR again, and registers the same
// reset as cleanup so later tests never inherit an override.
func resetTerraformSchemaRegistryForTest(t *testing.T) {
	t.Helper()
	reset := func() {
		terraformSchemaLoadMu.Lock()
		defer terraformSchemaLoadMu.Unlock()
		terraformSchemaCache.Store(nil)
		terraformSchemaLoadCount.Store(0)
	}
	reset()
	t.Cleanup(reset)
}

// useTerraformSchemaDirForTest points the registry at dir (or the embedded
// bundles when dir is "") for the rest of the test.
func useTerraformSchemaDirForTest(t *testing.T, dir string) {
	t.Helper()
	t.Setenv(terraformschema.SchemaDirEnv, dir)
	resetTerraformSchemaRegistryForTest(t)
}

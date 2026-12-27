// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package envregistry

import (
	"strings"
	"testing"
)

func TestDefaultRegistryTerraformSchemaDirReferencesSDKModule(t *testing.T) {
	t.Parallel()

	entry, ok := Default().Lookup("ESHU_TERRAFORM_SCHEMA_DIR")
	if !ok {
		t.Fatal("ESHU_TERRAFORM_SCHEMA_DIR missing from default registry")
	}
	if entry.Type != VarString || entry.Subsystem != "runtime" {
		t.Fatalf("ESHU_TERRAFORM_SCHEMA_DIR metadata = (%q, %q), want (string, runtime)", entry.Type, entry.Subsystem)
	}
	if !strings.Contains(entry.Description, "github.com/eshu-hq/eshu-sdk/terraformschema") {
		t.Fatalf("ESHU_TERRAFORM_SCHEMA_DIR description = %q, want SDK terraformschema reference", entry.Description)
	}
	if strings.Contains(entry.Description, "internal/terraformschema") {
		t.Fatalf("ESHU_TERRAFORM_SCHEMA_DIR description still references retired internal/terraformschema: %q", entry.Description)
	}
}

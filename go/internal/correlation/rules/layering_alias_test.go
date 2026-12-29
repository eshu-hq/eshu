// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rules

import (
	"testing"

	tfdrift "github.com/eshu-hq/eshu/go/internal/contract/drift/tf"
)

func TestTerraformConfigStateDriftPackNameAlias(t *testing.T) {
	t.Parallel()

	if TerraformConfigStateDriftPackName != tfdrift.TerraformConfigStateDriftPackName {
		t.Fatalf("TerraformConfigStateDriftPackName = %q, want %q", TerraformConfigStateDriftPackName, tfdrift.TerraformConfigStateDriftPackName)
	}
}

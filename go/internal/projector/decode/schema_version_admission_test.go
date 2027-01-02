// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package decode

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	factscode "github.com/eshu-hq/eshu/go/internal/facts/code"
)

func TestValidateFactSchemaVersionCodeDataflowTransition(t *testing.T) {
	t.Parallel()

	kinds := factscode.DataflowFactKinds()
	if len(kinds) != 6 {
		t.Fatalf("len(DataflowFactKinds()) = %d, want 6 (%v)", len(kinds), kinds)
	}

	for _, kind := range kinds {
		for _, accepted := range []string{"", "0.0.0", "1.0.0"} {
			env := facts.Envelope{
				FactID:        "fact-" + kind + "-" + accepted,
				FactKind:      kind,
				SchemaVersion: accepted,
			}
			if err := ValidateFactSchemaVersion(env); err != nil {
				t.Errorf("ValidateFactSchemaVersion(%q, %q) = %v, want nil", kind, accepted, err)
			}
		}
		for _, rejected := range []string{"2.0.0", "1.1.0", "0.9.0"} {
			env := facts.Envelope{
				FactID:        "fact-" + kind + "-" + rejected,
				FactKind:      kind,
				SchemaVersion: rejected,
			}
			if err := ValidateFactSchemaVersion(env); err == nil {
				t.Errorf("ValidateFactSchemaVersion(%q, %q) = nil, want rejection", kind, rejected)
			}
		}
	}

	// Non-code_dataflow registered kinds must still fail closed on "" and "0.0.0".
	for _, rejected := range []string{"", "0.0.0", "2.0.0"} {
		env := facts.Envelope{
			FactID:        "fact-azure-" + rejected,
			FactKind:      cloud.AzureCloudResourceFactKind,
			SchemaVersion: rejected,
		}
		if err := ValidateFactSchemaVersion(env); err == nil {
			t.Errorf("ValidateFactSchemaVersion(%q, %q) = nil, want rejection", env.FactKind, rejected)
		}
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// Seeded pairs for structural answers (the #10880 arbiter ruling on
// operator.repository_catalog.lookup, design 3): a structural table carries no
// store token, except for a capability whose structuralAnswers entry promotes
// it.

// catalogMatchShape has the shape of ContentReader.MatchRepositories: it reads
// only ingestion_scopes.
const catalogMatchShape = `SELECT scope_id, payload->>'name' AS name FROM ingestion_scopes
WHERE scope_kind = 'repository' AND (scope_id = $1 OR payload->>'local_path' = $1) ORDER BY scope_id`

const plantedCapability = "planted.catalog.lookup"

var plantedEntry = audit.NewStructuralAnswer(plantedCapability, "ingestion_scopes", "planted: the catalog match is the answer")

func TestStructuralReadIsRecordedWithNoStore(t *testing.T) {
	t.Parallel()
	used := audit.Classify(audit.Statement{SQL: catalogMatchShape, Args: []any{"repository:r"}})
	if len(used.Stores) != 0 || len(used.Unresolved) != 0 {
		t.Fatalf("an ingestion_scopes-only read gave stores %v unresolved %v, want none", used.Stores, used.Unresolved)
	}
	if _, ok := used.Structural["ingestion_scopes"]; !ok || len(used.Structural) != 1 {
		t.Fatalf("Structural = %v, want exactly ingestion_scopes", used.Structural)
	}
	// A system catalog is not structural: it answers nothing, ever.
	catalog := audit.Classify(audit.Statement{SQL: "SELECT relname FROM pg_class"})
	if len(catalog.Stores) != 0 || len(catalog.Structural) != 0 {
		t.Errorf("a system catalog read gave stores %v structural %v, want neither", catalog.Stores, catalog.Structural)
	}
	// Union keeps the structural reads of every part.
	merged := audit.Union(audit.Classify(audit.Statement{SQL: "SELECT 1 FROM scope_generations"}), used)
	if got := sortedKeys(merged.Structural); !slices.Equal(got, []string{"ingestion_scopes", "scope_generations"}) {
		t.Errorf("Union Structural = %v, want both tables", got)
	}
}

func TestStructuralAnswerPromotesOnlyForItsCapability(t *testing.T) {
	t.Parallel()
	used := audit.Classify(audit.Statement{SQL: catalogMatchShape, Args: []any{"repository:r"}})
	entries := []audit.StructuralAnswer{plantedEntry}
	promoted := audit.PromoteStructuralWith(entries, plantedCapability, used)
	if got := audit.Undeclared([]string{audit.StoreFactRecordsReducer}, promoted); len(got) != 1 ||
		got[0].Store != "read_table:ingestion_scopes" || !strings.HasSuffix(got[0].Evidence, "[structural answer]") {
		t.Errorf("RED: with an entry the read passed under [fact_records_reducer] or failed on the wrong token: %v", got)
	}
	if got := audit.Undeclared([]string{"read_table:ingestion_scopes"}, promoted); len(got) != 0 {
		t.Errorf("GREEN: with an entry the read failed under its token: %v", got)
	}
	// Without an entry, or for another capability, the read stays tokenless.
	for name, promoted := range map[string]audit.Used{
		"no entry":           audit.PromoteStructuralWith(nil, plantedCapability, used),
		"another capability": audit.PromoteStructuralWith(entries, "planted.other", used),
	} {
		if len(promoted.Stores) != 0 {
			t.Errorf("%s: the structural read was promoted: %v", name, promoted.Stores)
		}
	}
	// Promotion does not change the used set it was given.
	if len(used.Stores) != 0 {
		t.Errorf("promotion mutated its input: %v", used.Stores)
	}
}

// TestUndeclaredForUsesTheRealEntries checks the choke point against the real
// table: the catalog lookup's entry promotes ingestion_scopes for it alone.
func TestUndeclaredForUsesTheRealEntries(t *testing.T) {
	t.Parallel()
	used := audit.Classify(audit.Statement{SQL: catalogMatchShape, Args: []any{"repository:r"}})
	if got := audit.UndeclaredFor(catalogLookupCapability, []string{audit.StoreFactRecordsReducer}, used); len(got) != 1 {
		t.Errorf("RED: the catalog match passed %s under [fact_records_reducer]: %v", catalogLookupCapability, got)
	}
	if got := audit.UndeclaredFor(catalogLookupCapability, []string{"read_table:ingestion_scopes"}, used); len(got) != 0 {
		t.Errorf("GREEN: the catalog match failed %s under its token: %v", catalogLookupCapability, got)
	}
	if got := audit.UndeclaredFor("code_search.symbol_lookup", nil, used); len(got) != 0 {
		t.Errorf("the catalog match was promoted for a capability with no entry: %v", got)
	}
}

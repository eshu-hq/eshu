// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/eshu-hq/eshu/go/internal/content"
	contractcanonical "github.com/eshu-hq/eshu/go/internal/contract/canonical"
)

// boundaryName draws either a short identifier or a byte length straddling
// the MaxIndexedKeyBytes limit, so every property exercises both the keeping
// and the dropping branch of DropOversizedIndexKeys.
func boundaryName(t *rapid.T, label string) string {
	t.Helper()
	if rapid.Bool().Draw(t, label+"-long") {
		return strings.Repeat("k", rapid.IntRange(contractcanonical.MaxIndexedKeyBytes-10, contractcanonical.MaxIndexedKeyBytes+10).Draw(t, label+"-len"))
	}
	return rapid.StringMatching(`[A-Za-z0-9_/.]{0,24}`).Draw(t, label+"-short")
}

func testMaterialization(t *rapid.T) CanonicalMaterialization {
	t.Helper()
	mat := CanonicalMaterialization{}
	for range rapid.IntRange(0, 4).Draw(t, "module-count") {
		mat.Modules = append(mat.Modules, ModuleRow{
			Name:     boundaryName(t, "module"),
			Language: rapid.StringMatching(`[a-z]{0,8}`).Draw(t, "language"),
		})
	}
	for range rapid.IntRange(0, 6).Draw(t, "entity-count") {
		mat.Entities = append(mat.Entities, EntityRow{
			Label:      rapid.SampledFrom([]string{"Function", "Class", "Module", "Parameter"}).Draw(t, "label"),
			EntityID:   rapid.StringMatching(`[A-Za-z0-9_-]{0,16}`).Draw(t, "entity-id"),
			EntityName: boundaryName(t, "entity"),
			FilePath:   rapid.StringMatching(`[A-Za-z0-9_/.]{0,32}`).Draw(t, "file"),
		})
	}
	for range rapid.IntRange(0, 4).Draw(t, "parameter-count") {
		mat.Parameters = append(mat.Parameters, ParameterRow{
			ParamName:    boundaryName(t, "param"),
			FilePath:     rapid.StringMatching(`[A-Za-z0-9_/.]{0,32}`).Draw(t, "param-file"),
			FunctionName: boundaryName(t, "function"),
		})
	}
	// Imports, class members, and nested funcs are edge rows the filter
	// reads (ImportRow via ModuleImportKey, the member rows via
	// name+path pairs), so the generator draws non-empty slices with
	// boundary-straddling key fields. Leaving them nil would make the
	// reverse below a no-op and the kept-set assertions vacuous for
	// exactly the row types most likely to regress order-sensitivity.
	for range rapid.IntRange(0, 4).Draw(t, "import-count") {
		mat.Imports = append(mat.Imports, ImportRow{
			FilePath:       rapid.StringMatching(`[A-Za-z0-9_/.]{0,32}`).Draw(t, "import-file"),
			ModuleName:     boundaryName(t, "import-module"),
			ModuleLanguage: rapid.StringMatching(`[a-z]{0,8}`).Draw(t, "import-language"),
			ImportedName:   rapid.StringMatching(`[A-Za-z0-9_]{0,16}`).Draw(t, "imported-name"),
		})
	}
	for range rapid.IntRange(0, 4).Draw(t, "member-count") {
		mat.ClassMembers = append(mat.ClassMembers, ClassMemberRow{
			ClassName:    boundaryName(t, "member-class"),
			FunctionName: boundaryName(t, "member-function"),
			FilePath:     rapid.StringMatching(`[A-Za-z0-9_/.]{0,32}`).Draw(t, "member-file"),
		})
	}
	for range rapid.IntRange(0, 4).Draw(t, "nested-count") {
		mat.NestedFuncs = append(mat.NestedFuncs, NestedFunctionRow{
			OuterName: boundaryName(t, "nested-outer"),
			InnerName: boundaryName(t, "nested-inner"),
			FilePath:  rapid.StringMatching(`[A-Za-z0-9_/.]{0,32}`).Draw(t, "nested-file"),
		})
	}
	return mat
}

// keptEntityKeys renders the surviving entity rows as an order-free set so a
// permuted input can be compared with the unpermuted run.
func keptEntityKeys(mat CanonicalMaterialization) []string {
	keys := make([]string, 0, len(mat.Entities))
	for _, entity := range mat.Entities {
		keys = append(keys, entity.Label+"\x00"+entity.EntityName+"\x00"+entity.FilePath+"\x00"+entity.EntityID)
	}
	slices.Sort(keys)
	return keys
}

// keptModuleKeys renders the surviving module rows as an order-free set. The
// filter measures the ModuleImportKey (name + "@" + language), so both fields
// join the key.
func keptModuleKeys(mat CanonicalMaterialization) []string {
	keys := make([]string, 0, len(mat.Modules))
	for _, module := range mat.Modules {
		keys = append(keys, module.Name+"\x00"+module.Language)
	}
	slices.Sort(keys)
	return keys
}

// keptParameterKeys renders the surviving parameter rows as an order-free
// set. The filter reads ParamName, FunctionName, and FilePath, so all three
// join the key.
func keptParameterKeys(mat CanonicalMaterialization) []string {
	keys := make([]string, 0, len(mat.Parameters))
	for _, param := range mat.Parameters {
		keys = append(keys, param.ParamName+"\x00"+param.FilePath+"\x00"+param.FunctionName)
	}
	slices.Sort(keys)
	return keys
}

// keptImportKeys renders the surviving import edge rows as an order-free set.
// The filter measures ModuleImportKey(ModuleName, ModuleLanguage), so both
// fields join the key alongside the edge identity.
func keptImportKeys(mat CanonicalMaterialization) []string {
	keys := make([]string, 0, len(mat.Imports))
	for _, imp := range mat.Imports {
		keys = append(keys, imp.FilePath+"\x00"+imp.ModuleName+"\x00"+imp.ModuleLanguage+"\x00"+imp.ImportedName)
	}
	slices.Sort(keys)
	return keys
}

// keptClassMemberKeys renders the surviving class-member edge rows as an
// order-free set. The filter reads ClassName, FunctionName, and FilePath.
func keptClassMemberKeys(mat CanonicalMaterialization) []string {
	keys := make([]string, 0, len(mat.ClassMembers))
	for _, member := range mat.ClassMembers {
		keys = append(keys, member.ClassName+"\x00"+member.FunctionName+"\x00"+member.FilePath)
	}
	slices.Sort(keys)
	return keys
}

// keptNestedFuncKeys renders the surviving nested-function edge rows as an
// order-free set. The filter reads OuterName, InnerName, and FilePath.
func keptNestedFuncKeys(mat CanonicalMaterialization) []string {
	keys := make([]string, 0, len(mat.NestedFuncs))
	for _, nested := range mat.NestedFuncs {
		keys = append(keys, nested.OuterName+"\x00"+nested.InnerName+"\x00"+nested.FilePath)
	}
	slices.Sort(keys)
	return keys
}

// TestDropOversizedIndexKeysIdempotent pins the filter's fixpoint: dropping
// twice changes nothing and reports nothing the second time. The graph writer
// applies the filter before every write, including re-projections, so a
// non-idempotent filter would shrink the materialization on every retry.
func TestDropOversizedIndexKeysIdempotent(t *testing.T) {
	t.Parallel()
	rapid.Check(t, func(t *rapid.T) {
		mat := testMaterialization(t)
		once, droppedOnce := contractcanonical.DropOversizedIndexKeys(mat)
		twice, droppedTwice := contractcanonical.DropOversizedIndexKeys(once)
		if !reflect.DeepEqual(once, twice) {
			t.Fatalf("DropOversizedIndexKeys not idempotent:\nfirst:  %#v\nsecond: %#v", once, twice)
		}
		if len(droppedTwice) != 0 {
			t.Fatalf("second drop reported %d rows the first drop kept: %#v", len(droppedTwice), droppedTwice)
		}
		_ = droppedOnce
	})
}

// TestDropOversizedIndexKeysPermutationInvariant pins that the surviving row
// set and the dropped record set depend only on the input's members, never on
// row order. Extractor emission order is worker-dependent, so an
// order-sensitive filter would persist different graphs for the same
// generation.
func TestDropOversizedIndexKeysPermutationInvariant(t *testing.T) {
	t.Parallel()
	rapid.Check(t, func(t *rapid.T) {
		mat := testMaterialization(t)
		// Deep-copy every row slice the filter reads before reversing: a
		// plain struct copy shares the backing arrays, so reversing the
		// copy would reverse the original and the test would compare a
		// run against itself (always green, even on order-sensitive
		// code). Rows themselves are never mutated by the filter, so a
		// slice-level copy is sufficient.
		reversed := mat
		reversed.Modules = append([]ModuleRow(nil), mat.Modules...)
		reversed.Entities = append([]EntityRow(nil), mat.Entities...)
		reversed.Parameters = append([]ParameterRow(nil), mat.Parameters...)
		reversed.Imports = append([]ImportRow(nil), mat.Imports...)
		reversed.ClassMembers = append([]ClassMemberRow(nil), mat.ClassMembers...)
		reversed.NestedFuncs = append([]NestedFunctionRow(nil), mat.NestedFuncs...)
		slices.Reverse(reversed.Modules)
		slices.Reverse(reversed.Entities)
		slices.Reverse(reversed.Parameters)
		slices.Reverse(reversed.Imports)
		slices.Reverse(reversed.ClassMembers)
		slices.Reverse(reversed.NestedFuncs)
		kept, dropped := contractcanonical.DropOversizedIndexKeys(mat)
		keptReversed, droppedReversed := contractcanonical.DropOversizedIndexKeys(reversed)
		if !slices.Equal(keptModuleKeys(kept), keptModuleKeys(keptReversed)) {
			t.Fatalf("surviving modules depend on row order:\nforward: %q\nreversed: %q",
				keptModuleKeys(kept), keptModuleKeys(keptReversed))
		}
		if !slices.Equal(keptEntityKeys(kept), keptEntityKeys(keptReversed)) {
			t.Fatalf("surviving entities depend on row order:\nforward: %q\nreversed: %q",
				keptEntityKeys(kept), keptEntityKeys(keptReversed))
		}
		if !slices.Equal(keptParameterKeys(kept), keptParameterKeys(keptReversed)) {
			t.Fatalf("surviving parameters depend on row order:\nforward: %q\nreversed: %q",
				keptParameterKeys(kept), keptParameterKeys(keptReversed))
		}
		if !slices.Equal(keptImportKeys(kept), keptImportKeys(keptReversed)) {
			t.Fatalf("surviving imports depend on row order:\nforward: %q\nreversed: %q",
				keptImportKeys(kept), keptImportKeys(keptReversed))
		}
		if !slices.Equal(keptClassMemberKeys(kept), keptClassMemberKeys(keptReversed)) {
			t.Fatalf("surviving class members depend on row order:\nforward: %q\nreversed: %q",
				keptClassMemberKeys(kept), keptClassMemberKeys(keptReversed))
		}
		if !slices.Equal(keptNestedFuncKeys(kept), keptNestedFuncKeys(keptReversed)) {
			t.Fatalf("surviving nested funcs depend on row order:\nforward: %q\nreversed: %q",
				keptNestedFuncKeys(kept), keptNestedFuncKeys(keptReversed))
		}
		droppedKeys := make([]string, 0, len(dropped))
		for _, record := range dropped {
			droppedKeys = append(droppedKeys, record.Label+"\x00"+record.Property+"\x00"+record.EntityID)
		}
		droppedReversedKeys := make([]string, 0, len(droppedReversed))
		for _, record := range droppedReversed {
			droppedReversedKeys = append(droppedReversedKeys, record.Label+"\x00"+record.Property+"\x00"+record.EntityID)
		}
		slices.Sort(droppedKeys)
		slices.Sort(droppedReversedKeys)
		if !slices.Equal(droppedKeys, droppedReversedKeys) {
			t.Fatalf("dropped records depend on row order:\nforward: %q\nreversed: %q", droppedKeys, droppedReversedKeys)
		}
	})
}

// TestCanonicalEntityIDNormalizationInvariant pins the canonical identity
// normalization: padding and entity-type letter case in the identity fields
// never change the id, while a different line still identifies a different
// entity. The graph MERGEs entities on this id across generations, so a
// normalization leak would fork one entity into two rows.
func TestCanonicalEntityIDNormalizationInvariant(t *testing.T) {
	t.Parallel()
	rapid.Check(t, func(t *rapid.T) {
		repo := rapid.StringMatching(`[A-Za-z0-9_.-]{1,16}`).Draw(t, "repo")
		path := rapid.StringMatching(`[A-Za-z0-9_./-]{1,32}`).Draw(t, "path")
		entityType := rapid.SampledFrom([]string{"Function", "Class", "Method", "Interface"}).Draw(t, "type")
		name := rapid.StringMatching(`[A-Za-z0-9_]{1,16}`).Draw(t, "name")
		line := rapid.IntRange(1, 100000).Draw(t, "line")
		want := content.CanonicalEntityID(repo, path, entityType, name, line)
		padded := content.CanonicalEntityID("  "+repo+" ", " "+path+"\t", strings.ToUpper(entityType), "\n"+name+" ", line)
		if padded != want {
			t.Fatalf("CanonicalEntityID normalization leak:\nplain: %q\npadded: %q", want, padded)
		}
		moved := content.CanonicalEntityID(repo, path, entityType, name, line+1)
		if moved == want {
			t.Fatalf("CanonicalEntityID ignores line number: %q for lines %d and %d", want, line, line+1)
		}
	})
}

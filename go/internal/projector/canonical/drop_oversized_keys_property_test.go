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
)

// boundaryName draws either a short identifier or a byte length straddling
// the MaxIndexedKeyBytes limit, so every property exercises both the keeping
// and the dropping branch of DropOversizedIndexKeys.
func boundaryName(t *rapid.T, label string) string {
	t.Helper()
	if rapid.Bool().Draw(t, label+"-long") {
		return strings.Repeat("k", rapid.IntRange(MaxIndexedKeyBytes-10, MaxIndexedKeyBytes+10).Draw(t, label+"-len"))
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

// TestDropOversizedIndexKeysIdempotent pins the filter's fixpoint: dropping
// twice changes nothing and reports nothing the second time. The graph writer
// applies the filter before every write, including re-projections, so a
// non-idempotent filter would shrink the materialization on every retry.
func TestDropOversizedIndexKeysIdempotent(t *testing.T) {
	t.Parallel()
	rapid.Check(t, func(t *rapid.T) {
		mat := testMaterialization(t)
		once, droppedOnce := DropOversizedIndexKeys(mat)
		twice, droppedTwice := DropOversizedIndexKeys(once)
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
		kept, dropped := DropOversizedIndexKeys(mat)
		keptReversed, droppedReversed := DropOversizedIndexKeys(reversed)
		if !slices.Equal(keptEntityKeys(kept), keptEntityKeys(keptReversed)) {
			t.Fatalf("surviving entities depend on row order:\nforward: %q\nreversed: %q",
				keptEntityKeys(kept), keptEntityKeys(keptReversed))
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

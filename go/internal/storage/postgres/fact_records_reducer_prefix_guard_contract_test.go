// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
)

// TestContractFactWriteImportersAreScanned is the seeded pair for the
// loadFactwriteImporters widening: the storage/postgres package imports
// contract/fact/write directly (never reducer/factwrite), so a synthetic
// file overlaid into it that constructs a write.VersionedRow with an
// unprefixed kind must be reported, and a reducer_-prefixed literal must
// stay clean. Before the widening this package was not scanned at all and
// the unprefixed seed passed silently.
func TestContractFactWriteImportersAreScanned(t *testing.T) {
	abs, err := absFromModule("internal/storage/postgres/zz_seeded_contract_write.go")
	if err != nil {
		t.Fatal(err)
	}
	overlay := map[string][]byte{
		abs: []byte("package postgres\n\nimport writecontract \"github.com/eshu-hq/eshu/go/internal/contract/fact/write\"\n\n" +
			"func seededContractWriteBad() writecontract.VersionedRow { return writecontract.VersionedRow{FactKind: \"seeded_kind\"} }\n" +
			"func seededContractWriteGood() writecontract.VersionedRow { return writecontract.VersionedRow{FactKind: \"reducer_seeded\"} }\n"),
	}
	pkgs := onlyPackage(loadFactwriteImporters(t, overlay), "/storage/postgres")
	if len(pkgs) == 0 {
		t.Fatal("storage/postgres (a direct contract/fact/write importer) was not loaded by loadFactwriteImporters; its VersionedRow literals are unchecked")
	}
	violations, _, _ := checkReducerWriterKinds(pkgs)
	var mine []string
	for _, v := range violations {
		if strings.Contains(v, "zz_seeded_contract_write.go") {
			mine = append(mine, v)
		}
	}
	if len(mine) != 1 || !strings.Contains(mine[0], "lacks the \"reducer_\" prefix") {
		t.Fatalf("seeded contract/write violations = %v, want exactly the unprefixed literal reported", mine)
	}
	for _, v := range violations {
		if !strings.Contains(v, "zz_seeded_contract_write.go") {
			t.Errorf("production writer reported while checking the contract/write seed: %s", v)
		}
	}
}

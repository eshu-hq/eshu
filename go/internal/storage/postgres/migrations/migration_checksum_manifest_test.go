// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"fmt"
	"path"
	"strings"
	"testing"
)

// migrationShippedChecksums pins the sha256 of every shipped migration
// file's SQL bytes, keyed by filename. It is the per-file companion to
// goldenBootstrapDefinitionsDigest in embed_invariant_test.go: that single
// combined hash catches any drift across the whole set but its failure
// message does not say which file changed. validateMigrationManifest below
// names the exact file.
//
// #7002: a shipped migration edited in place (#6785, #6923) is what this
// manifest exists to prevent from recurring silently. Wave 2A squashed
// the pre-squash sequence into these three baselines under the one-time
// v1.0 exemption in scripts/verify-migration-immutability.sh; from here
// the baselines are immutable like any shipped migration.
//
// Adding a new migration appends its line here (run
// `go test ./internal/storage/postgres/migrations -run TestMigrationChecksumManifestPinsEveryShippedMigration -v`
// against the new file and copy its reported checksum). Never edit or remove
// an existing line: a shipped migration's bytes are immutable once applied to
// any real database. Widen it through a new guarded migration instead.
var migrationShippedChecksums = map[string]string{
	"001_baseline.sql":                                             "8b5f8e6de348a9717ed9f1987624060f85cab897c455d080bc76893e95d2a949",
	"002_baseline_public_only.sql":                                 "489c9573b64f96ac9ca7c12becd1f019a49e6f84eba54b837bb119627dc6b0ba",
	"003_kubernetes_live_object_ownership_current.sql":             "b992ddec0c3868ab3cc357a3f86bee4784036de2b29003f79b5dbb3447861938",
	"004_security_alert_reconciliations_current.sql":               "dc60d5902b923970e439d414d6b32f8a38257b08337cb4f0ae80ef41c2c1bc3b",
	"005_dns_records_current_provider_keyset_idx.sql":              "72e9523601eb1b2b0e97b5b9f60365e1b60aaad06086677dc78b430a6925db02",
	"006_security_alert_reconciliations_current_backfill.sql":      "bccd9a8ef4dbcc3a525a840a50a6ea7f13f1ce708ab0a35e978d2cc573033781",
	"007_harden_security_definer_search_path.sql":                  "8c8741f74472a8aee2aab91fca7006c521a176cf4ba5a1736724411f73e113ab",
	"008_fact_records_active_fact_kind_idx_parent.sql":             "c1e0a6d46764c77826f54f00626ea6700aef6052732408d29833e1a5afff03a9",
	"009_fact_records_cloud_infra_active_fact_kind_idx.sql":        "28d6508547d528679069c48d2e9ad76b06ca3a6c5728f1cb31e36411a9887c1b",
	"010_fact_records_code_active_fact_kind_idx.sql":               "5d69ec3ad7182a777ca8f82a35b7c3e6d945c481260e0a85ac13778a2a76eba2",
	"011_fact_records_documentation_active_fact_kind_idx.sql":      "181c609662658025a8b020b4cd1b448934f9a6dc455c5a67331842fd67ade605",
	"012_fact_records_identity_secrets_active_fact_kind_idx.sql":   "9ccb00f902625788ba35756e650a5edaa631d14e30a64371a7932c31e82c5707",
	"013_fact_records_kubernetes_runtime_active_fact_kind_idx.sql": "59f36fd0353f965420590b544fa79a6da1f09eadabd77db4f9a63a8b2c921dee",
	"014_fact_records_operations_active_fact_kind_idx.sql":         "3b3ff60201da52262f8ce39e6b9eaeddf90227f6b195b94d7c83623aaaaf1085",
	"015_fact_records_reducer_derived_active_fact_kind_idx.sql":    "3053ab2269a409a6e52172af4907ca6f04dd780a4308b40c860daf2d44e66c1c",
	"016_fact_records_supply_chain_active_fact_kind_idx.sql":       "f0658a37b8a515f4d7c1e08ebb74d0ffe32fe670984bd3405376e68321fcaa92",
	"017_fact_records_active_fact_kind_idx_attach.sql":             "8d7bbe71446203cbff9f41d994b4c45a5f7045fb5b6f0bd477b6c6dd3747c000",
}

// validateMigrationManifest checks defs against manifest: every definition
// must be pinned with a matching checksum, and every pinned entry must still
// have a definition (a deletion is refused just like an edit).
func validateMigrationManifest(defs []Definition, manifest map[string]string) error {
	seen := make(map[string]bool, len(manifest))
	for _, def := range defs {
		name := path.Base(def.Path)
		want, ok := manifest[name]
		if !ok {
			return fmt.Errorf("migration %q is not in the checksum manifest -- #7002: append its shipped checksum instead of leaving it unpinned", name)
		}
		seen[name] = true
		if got := Checksum(def.SQL); got != want {
			return fmt.Errorf("migration %q bytes changed: manifest %s, current %s -- #7002: a shipped migration must never be edited; widen it through a new guarded migration instead",
				name, want, got)
		}
	}
	for name := range manifest {
		if !seen[name] {
			return fmt.Errorf("migration %q is pinned in the checksum manifest but missing from BootstrapDefinitions() -- #7002: a shipped migration must never be deleted", name)
		}
	}
	return nil
}

func TestMigrationChecksumManifestPinsEveryShippedMigration(t *testing.T) {
	if err := validateMigrationManifest(BootstrapDefinitions(), migrationShippedChecksums); err != nil {
		t.Fatal(err)
	}
}

// TestMigrationChecksumManifestDetectsTamperedFile is the seeded-violation
// RED half of the #7002 immutability guard: it plants a one-byte edit in
// memory (no file on disk is touched) and requires the failure to name the
// tampered file.
func TestMigrationChecksumManifestDetectsTamperedFile(t *testing.T) {
	defs := append([]Definition(nil), BootstrapDefinitions()...)
	tampered := defs[0]
	tampered.SQL += "-- #7002 seeded violation"
	defs[0] = tampered

	err := validateMigrationManifest(defs, migrationShippedChecksums)
	if err == nil {
		t.Fatal("validateMigrationManifest() = nil, want an error for a tampered migration")
	}
	if !strings.Contains(err.Error(), path.Base(tampered.Path)) {
		t.Fatalf("error %v does not name the tampered file %q", err, tampered.Path)
	}
	if !strings.Contains(err.Error(), "7002") {
		t.Fatalf("error %v does not point at #7002", err)
	}
}

// TestMigrationChecksumManifestDetectsDeletedFile is the deletion half of the
// guard: removing a shipped migration from the definitions list must fail
// loud, naming the missing file, rather than silently shrinking the applied
// set.
func TestMigrationChecksumManifestDetectsDeletedFile(t *testing.T) {
	defs := BootstrapDefinitions()
	removed := defs[0]
	without := append([]Definition(nil), defs[1:]...)

	err := validateMigrationManifest(without, migrationShippedChecksums)
	if err == nil {
		t.Fatal("validateMigrationManifest() = nil, want an error for a deleted migration")
	}
	if !strings.Contains(err.Error(), path.Base(removed.Path)) {
		t.Fatalf("error %v does not name the deleted file %q", err, removed.Path)
	}
}

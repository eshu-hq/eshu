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
	"001_baseline.sql":                                                "8b5f8e6de348a9717ed9f1987624060f85cab897c455d080bc76893e95d2a949",
	"002_baseline_public_only.sql":                                    "489c9573b64f96ac9ca7c12becd1f019a49e6f84eba54b837bb119627dc6b0ba",
	"003_kubernetes_live_object_ownership_current.sql":                "b992ddec0c3868ab3cc357a3f86bee4784036de2b29003f79b5dbb3447861938",
	"004_security_alert_reconciliations_current.sql":                  "dc60d5902b923970e439d414d6b32f8a38257b08337cb4f0ae80ef41c2c1bc3b",
	"005_dns_records_current_provider_keyset_idx.sql":                 "72e9523601eb1b2b0e97b5b9f60365e1b60aaad06086677dc78b430a6925db02",
	"006_security_alert_reconciliations_current_backfill.sql":         "bccd9a8ef4dbcc3a525a840a50a6ea7f13f1ce708ab0a35e978d2cc573033781",
	"007_harden_security_definer_search_path.sql":                     "8c8741f74472a8aee2aab91fca7006c521a176cf4ba5a1736724411f73e113ab",
	"008_fact_records_active_fact_kind_idx_parent.sql":                "dce588965c5bbc7c9d3225f30457c874aa919c8b80910246de3f752ad70ba78b",
	"009_fact_records_cloud_infra_active_fact_kind_idx.sql":           "f051045c520b1d077fd19c5ee3b6a15a8e7700f25769ffe099d3d6fc6f4ce4b2",
	"010_fact_records_code_active_fact_kind_idx.sql":                  "a45e7086436989662876da70762f66b5be91678b270620490021f1f85be593f1",
	"011_fact_records_documentation_active_fact_kind_idx.sql":         "39d2a06f090f14fb625fc7ffe407d6ff4cd62b7b1d5337a61892ec3bd7f9b415",
	"012_fact_records_identity_secrets_active_fact_kind_idx.sql":      "266ef7afb29a2c0edbd9e07c79ee380ddcf6cd62079171181beddee198e67ce5",
	"013_fact_records_kubernetes_runtime_active_fact_kind_idx.sql":    "f83cf9f4d42b1f3517161d7bbd832592e025224cbb2bf1a07068171b5f841a2f",
	"014_fact_records_operations_active_fact_kind_idx.sql":            "990fa77d5a5500f76c7d5cf6c0fda5ee5c6c5aa4e359f13f793cc19bf354e5ff",
	"015_fact_records_reducer_derived_active_fact_kind_idx.sql":       "017c2a4ef1ee430c37878f7123aa06018a55293eef29735a5e98ac0b7557833e",
	"016_fact_records_supply_chain_active_fact_kind_idx.sql":          "c6ac473bbd5a900567c29fe5e21e0f01f05c2a1eedcd0cbc1e1b2509b71b1cd9",
	"017_fact_records_active_fact_kind_idx_attach.sql":                "8d7bbe71446203cbff9f41d994b4c45a5f7045fb5b6f0bd477b6c6dd3747c000",
	"018_fact_records_active_fact_kind_idx_drop_v1.sql":               "30e05cf3e68a624b5ab26da8355e5717d38db2b266a2d63329190920b6777f15",
	"019_fact_records_active_fact_kind_idx_v2_parent.sql":             "4a4e48978ce554afbc354ed4f2830196f0ace900b96cf1102084cfa1aeb3dd5a",
	"020_fact_records_cloud_infra_active_fact_kind_idx_v2.sql":        "dc977f08b03202ec270a8486ea4deb7ddf8d9cb054a24b5f15664288133d70bf",
	"021_fact_records_code_active_fact_kind_idx_v2.sql":               "7797f739b19277b54d12c0e7b797b2fcfeddca3ad513c82a5935743d2a287a40",
	"022_fact_records_documentation_active_fact_kind_idx_v2.sql":      "44c80fdf32652f24d1c0176636dd6daecbdd74e20acfde5a3173ec329f29a039",
	"023_fact_records_identity_secrets_active_fact_kind_idx_v2.sql":   "1c3053d38895acd13d06f9d6f4619457ee35ac1bc6d2c81b07b964255254a9a4",
	"024_fact_records_kubernetes_runtime_active_fact_kind_idx_v2.sql": "e093f5224f7a87eab6bdf5c5e4f7a2da09e845eca5393f0b66c47ea0a434aa58",
	"025_fact_records_operations_active_fact_kind_idx_v2.sql":         "f021493d5cd32bcaa5bab3d73d7edc26c00439819c470f75896889425968d8f2",
	"026_fact_records_reducer_derived_active_fact_kind_idx_v2.sql":    "d41855938468321363732dd50e84a5b3b5d523cc7a7572b386fb03653744b67a",
	"027_fact_records_supply_chain_active_fact_kind_idx_v2.sql":       "97f8557a08556f70ac644cba195be869de5138af29208846fefa80c028444da7",
	"028_fact_records_active_fact_kind_idx_v2_attach.sql":             "4414c62ea9843a1fcd267f0262a94c51bc93196cac55c97e24f820ec015eef30",
	"029_relationship_reference_salt_gitfs_nonempty.sql":              "2ed6b2064967556970917a307eebd6c9289e9aa761276b5cf4685dbca0c72510",
	"030_shared_projection_intents_projection_epoch.sql":              "e0fc8bdb6138554af4b377e58f3071617b9ed90143eae1c5a7980fcb2a6f0c24",
	"031_shared_projection_intents_repo_dep_epoch_idx.sql":            "a66bb66831eb39aaff0872016dcd2b058faa14d601f60739f622f657b01adf36",
	"032_relationship_reference_structured_iac_nonempty.sql":          "921a0ac4906c28aee5de742db00650ec3774dc89207a9d48c9654c556a097a7b",
	"033_rule_pack_registry.sql":                                      "26478ded3cae6a7868515c0f71532f9e5f877ecc67e57b39f9ded1249f35d7f6",
	"034_fact_domain_family_canonical_cloud_incident.sql":             "4aa93129b430ac8502fd037530b46841dd91f6beb835cc23068fc8e085b2c7be",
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

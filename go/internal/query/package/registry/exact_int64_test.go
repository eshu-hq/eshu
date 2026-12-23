// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import "testing"

// TestDecodePackageRegistryCorrelationRowPreservesExactInt64 proves a
// canonical_writes count above 2^53 reaches the typed factschema decoder
// exactly. Through a plain json.Unmarshal the value becomes float64, which
// the typed decoder rounds (or rejects), silently dropping or corrupting
// the row.
func TestDecodePackageRegistryCorrelationRowPreservesExactInt64(t *testing.T) {
	t.Parallel()

	const wantWrites = 9007199254740993
	raw := []byte(`{
		"package_id":"pkg:npm://registry.example/team-api",
		"relationship_kind":"ownership",
		"version_id":"pkg:npm://registry.example/team-api@1.2.0",
		"hint_kind":"repository_field",
		"source_url":"https://github.com/example/team-api",
		"repository_id":"repo-team-api",
		"repository_name":"team-api",
		"outcome":"exact",
		"reason":"source hint matches repository remote exactly",
		"provenance_only":true,
		"canonical_writes":9007199254740993,
		"evidence_fact_ids":["fact-1"]
	}`)
	row, ok, err := decodePackageRegistryCorrelationRow("fact-exact", packageOwnershipCorrelationFactKind, "1.0.0", raw)
	if err != nil {
		t.Fatalf("decodePackageRegistryCorrelationRow() error = %v", err)
	}
	if !ok {
		t.Fatal("decodePackageRegistryCorrelationRow() ok = false, want row admitted")
	}
	if row.CanonicalWrites != wantWrites {
		t.Fatalf("CanonicalWrites = %d, want %d", row.CanonicalWrites, wantWrites)
	}
}

// TestDecodeVulnerabilityHintPayloadWithExactInt64Ballast proves a hint
// payload carrying a >2^53 integer still decodes into the typed hint. The
// typed hint carries no numeric field today, so the pin is that this
// persisted-fact decode goes through the exact decoder (which hands the
// typed decoder int64, never a rounded float64) without dropping the hint.
func TestDecodeVulnerabilityHintPayloadWithExactInt64Ballast(t *testing.T) {
	t.Parallel()

	hint, err := decodeVulnerabilityHintPayload(
		"fact-1", "1.0.0",
		[]byte(`{"package_id":"pkg:a","advisory_id":"GHSA-9","advisory_source":"github","exact_metric":9007199254740993}`),
	)
	if err != nil {
		t.Fatalf("decodeVulnerabilityHintPayload() error = %v", err)
	}
	if hint.AdvisoryID != "GHSA-9" || hint.PackageID != "pkg:a" {
		t.Fatalf("hint = %+v, want advisory GHSA-9 for pkg:a", hint)
	}
}

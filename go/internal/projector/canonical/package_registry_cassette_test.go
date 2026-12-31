// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import (
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

const packageRegistryFixtureScopeID = "package_registry:go:github.com/acme/lib-common"

// TestPackageRegistryCassetteDecodesCleanlyThroughSeam is the durable,
// no-Docker guard for the package_registry typed decode seam: every fact kind
// in the acme scope (and every pinned valid payload in factschema/fixturepack)
// must decode through ExtractPackageRegistryRows without quarantine, and the
// #5458 package_artifact and registry_event facts must materialize their
// PackageRegistryArtifact/PackageRegistryEvent rows with per-artifact hash
// digests and event identity intact.
func TestPackageRegistryCassetteDecodesCleanlyThroughSeam(t *testing.T) {
	t.Parallel()

	envelopes := packageRegistryFixtureEnvelopes(t)
	if len(envelopes) == 0 {
		t.Fatal("fixture carried no package_registry facts")
	}

	mat := &CanonicalMaterialization{}
	quarantined := ExtractPackageRegistryRows(mat, envelopes)

	if len(quarantined) != 0 {
		for _, q := range quarantined {
			t.Errorf("fixture fact %s (%s) quarantined as input_invalid on field %q; payload drifted from the typed factschema seam", q.FactID, q.FactKind, q.Field)
		}
		t.FailNow()
	}

	if len(mat.PackageRegistryPackages) == 0 {
		t.Error("package fact did not materialize a PackageRegistryPackage row")
	}
	if len(mat.PackageRegistryVersions) == 0 {
		t.Error("package_version fact did not materialize a PackageRegistryVersion row")
	}
	if len(mat.PackageRegistryArtifacts) == 0 {
		t.Fatal("package_artifact fact did not materialize a PackageRegistryArtifact row")
	}

	artifact := mat.PackageRegistryArtifacts[0]
	if artifact.ArtifactKey == "" {
		t.Error("package_artifact row carries an empty ArtifactKey")
	}
	if len(artifact.Hashes) == 0 {
		t.Error("package_artifact row carries no Hashes; the #5458 per-artifact digest binding did not survive decode")
	}
	if _, ok := artifact.Hashes["sha256"]; !ok {
		t.Errorf("package_artifact row Hashes = %#v, want a sha256 entry", artifact.Hashes)
	}

	if len(mat.PackageRegistryEvents) == 0 {
		t.Fatal("registry_event fact did not materialize a PackageRegistryEvent row")
	}
	event := mat.PackageRegistryEvents[0]
	if event.EventKey == "" {
		t.Error("registry_event row carries an empty EventKey")
	}
	if event.EventType != "yank" {
		t.Errorf("registry_event row EventType = %q, want %q", event.EventType, "yank")
	}
	if event.VersionID == "" {
		t.Error("registry_event row carries an empty VersionID; the deferred HAS_REGISTRY_EVENT edge MATCH would find no PackageVersion to attach to")
	}
}

// packageRegistryFixtureEnvelopes builds the canonical package_registry scope
// facts from factschema/fixturepack plus the #5458 package_artifact and
// registry_event shapes that lock in sha256 hash preservation and yank event
// decoding.
func packageRegistryFixtureEnvelopes(t *testing.T) []facts.Envelope {
	t.Helper()

	const genID = "fixture-pkgreg-go-acme-gen1"
	fixtureKinds := []string{
		"package_registry.package",
		"package_registry.package_version",
		"package_registry.package_dependency",
		"package_registry.source_hint",
		"package_registry.package_artifact",
		"package_registry.registry_event",
	}
	envelopes := make([]facts.Envelope, 0, len(fixtureKinds)+2)
	for i, kind := range fixtureKinds {
		payload, ok := fixturepack.ValidPayload(kind)
		if !ok {
			t.Fatalf("fixturepack missing valid payload for %q", kind)
		}
		envelopes = append(envelopes, facts.Envelope{
			FactID:        packageRegistryCassetteFactID(kind, i),
			ScopeID:       packageRegistryFixtureScopeID,
			GenerationID:  genID,
			FactKind:      kind,
			SchemaVersion: "1.0.0",
			StableFactKey: "fixturepack:" + kind,
			Payload:       payload,
		})
	}

	// Prepend the explicit acme/lib-common artifact + yank event so index 0
	// exercises the exact #5458 hash-digest and yank-event assertions.
	acmeExtra := []facts.Envelope{
		{
			FactID:        "fixture:package_registry.package_artifact:acme",
			ScopeID:       packageRegistryFixtureScopeID,
			GenerationID:  genID,
			FactKind:      "package_registry.package_artifact",
			SchemaVersion: "1.0.0",
			StableFactKey: "package_registry:go:github.com/acme/lib-common:artifact:lib-common-1.0.0.tar.gz",
			Payload: map[string]any{
				"collector_instance_id": "fixture-pkgreg-go-acme-inst1",
				"ecosystem":             "gomod",
				"registry":              "https://proxy.golang.org",
				"package_id":            "github.com/acme/lib-common",
				"version_id":            "github.com/acme/lib-common@1.0.0",
				"version":               "1.0.0",
				"artifact_key":          "lib-common-1.0.0.tar.gz",
				"artifact_type":         "module",
				"artifact_url":          "https://proxy.golang.org/github.com/acme/lib-common/@v/v1.0.0.zip",
				"size_bytes":            4096,
				"hashes": map[string]any{
					"sha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
					"sha512": "cf83e1357eefb8bdf1542850d66d8007d620e4050b5715dc83f4a921d36ce9ce47d0d13c5d85f2b0ff8318d2877eec2f63b931bd47417a81a538327af927da3e",
				},
				"correlation_anchors": []any{
					"github.com/acme/lib-common",
					"github.com/acme/lib-common@1.0.0",
					"lib-common-1.0.0.tar.gz",
				},
			},
		},
		{
			FactID:        "fixture:package_registry.registry_event:acme",
			ScopeID:       packageRegistryFixtureScopeID,
			GenerationID:  genID,
			FactKind:      "package_registry.registry_event",
			SchemaVersion: "1.0.0",
			StableFactKey: "package_registry:go:github.com/acme/lib-common:event:serial:9988",
			Payload: map[string]any{
				"collector_instance_id": "fixture-pkgreg-go-acme-inst1",
				"ecosystem":             "gomod",
				"registry":              "https://proxy.golang.org",
				"package_id":            "github.com/acme/lib-common",
				"version_id":            "github.com/acme/lib-common@1.0.0",
				"version":               "1.0.0",
				"event_key":             "serial:9988",
				"event_type":            "yank",
				"artifact_key":          "lib-common-1.0.0.tar.gz",
				"actor":                 "registry-admin",
				"message":               "yanked for CVE-2026-1234",
				"occurred_at":           "2026-06-01T09:30:00Z",
				"correlation_anchors": []any{
					"github.com/acme/lib-common",
					"github.com/acme/lib-common@1.0.0",
					"serial:9988",
				},
			},
		},
	}
	return append(acmeExtra, envelopes...)
}

// packageRegistryCassetteFactID synthesizes a stable, unique fact id for a
// fixture fact so a quarantine message can name the offending fact
// deterministically.
func packageRegistryCassetteFactID(factKind string, index int) string {
	return "fixture:" + factKind + ":" + string(rune('0'+index)) // #nosec G115 -- index is the fact position within the 6-item fixture slice, so '0'+index stays an ASCII digit
}

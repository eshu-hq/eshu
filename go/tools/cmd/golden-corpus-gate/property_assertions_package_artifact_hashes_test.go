// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
)

// packageArtifactHashesSnapshot mirrors the rn-package-artifact-hashes entry
// committed in testdata/golden/e2e-20repo-snapshot.json (#5820 P2 review
// finding): the exact digest value pinned for the package_registry
// supply-chain-demo cassette's github.com/acme/lib-common@1.0.0
// package_artifact fact. rc-168 (required_correlations) already asserts the
// PackageVersion-[:HAS_ARTIFACT]->PackageArtifact edge exists, but a live
// projection that creates the node and edge while omitting or corrupting
// `hashes` would still satisfy rc-168 -- this is the value-level counterpart
// that a #5458 feature whose entire purpose is preserving per-artifact
// digests needs.
func packageArtifactHashesSnapshot() Snapshot {
	return Snapshot{
		SchemaVersion: "1",
		Graph: GraphSnapshot{
			RequiredNodes: []RequiredNode{{
				ID:                     "rn-package-artifact-hashes",
				Label:                  "PackageArtifact",
				MinimumCount:           1,
				RequiredNodeProperties: []string{"hashes"},
				AllowedNodePropertyValues: map[string][]string{
					"hashes": {
						"sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855|sha512:cf83e1357eefb8bdf1542850d66d8007d620e4050b5715dc83f4a921d36ce9ce47d0d13c5d85f2b0ff8318d2877eec2f63b931bd47417a81a538327af927da3e",
					},
				},
			}},
		},
	}
}

// TestCheckGraphPackageArtifactHashesCorrectValuePasses is the non-vacuity
// positive proof for rn-package-artifact-hashes: the PackageArtifact node
// exists and its hashes property -- already "|"-joined the way
// ListNodeProperty/boltPropertyString join a live Bolt list property -- matches
// the pinned exact digest value.
func TestCheckGraphPackageArtifactHashesCorrectValuePasses(t *testing.T) {
	c := fakeCounter{
		nodes: map[string]int64{"PackageArtifact": 1},
		nodeProp: map[string][]string{
			"PackageArtifact|hashes": {
				"sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855|sha512:cf83e1357eefb8bdf1542850d66d8007d620e4050b5715dc83f4a921d36ce9ce47d0d13c5d85f2b0ff8318d2877eec2f63b931bd47417a81a538327af927da3e",
			},
		},
	}
	var r Report
	if err := checkGraph(context.Background(), c, packageArtifactHashesSnapshot(), true, nil, nil, &r); err != nil {
		t.Fatalf("checkGraph err = %v", err)
	}
	if r.Failed() {
		t.Fatalf("expected pass when hashes carries the exact pinned digest value; findings: %+v", r.Findings)
	}
}

// TestCheckGraphPackageArtifactHashesMissingFails proves the assertion is
// non-vacuous the way the #5820 P2 finding demanded: a live projection that
// creates the PackageArtifact node (and, via rc-168, the HAS_ARTIFACT edge)
// but OMITS hashes -- the exact defect class rc-168 alone could not catch --
// must fail the gate.
func TestCheckGraphPackageArtifactHashesMissingFails(t *testing.T) {
	c := fakeCounter{
		nodes:    map[string]int64{"PackageArtifact": 1},
		nodeProp: map[string][]string{"PackageArtifact|hashes": {""}},
	}
	var r Report
	if err := checkGraph(context.Background(), c, packageArtifactHashesSnapshot(), true, nil, nil, &r); err != nil {
		t.Fatalf("checkGraph err = %v", err)
	}
	if !r.Failed() {
		t.Fatal("a PackageArtifact node missing hashes must fail the gate")
	}
}

// TestCheckGraphPackageArtifactHashesWrongDigestFails proves the assertion
// checks the VALUE, not just presence: a writer that writes hashes but with a
// corrupted or incomplete digest must fail even though the property is
// non-empty.
func TestCheckGraphPackageArtifactHashesWrongDigestFails(t *testing.T) {
	c := fakeCounter{
		nodes: map[string]int64{"PackageArtifact": 1},
		nodeProp: map[string][]string{
			"PackageArtifact|hashes": {"sha256:0000000000000000000000000000000000000000000000000000000000000000"},
		},
	}
	var r Report
	if err := checkGraph(context.Background(), c, packageArtifactHashesSnapshot(), true, nil, nil, &r); err != nil {
		t.Fatalf("checkGraph err = %v", err)
	}
	if !r.Failed() {
		t.Fatal("a PackageArtifact node carrying a corrupted/incomplete hashes value must fail the gate")
	}
}

// packageArtifactHashesCassetteStableKey identifies the package_artifact
// fact packageArtifactHashesFromCassette reads: the lib-common module the
// pinned rn-package-artifact-hashes snapshot entry describes.
const packageArtifactHashesCassetteStableKey = "package_registry:go:github.com/acme/lib-common:artifact:lib-common-1.0.0.tar.gz"

// packageArtifactHashSegmentEscape mirrors packageRegistryEscapeHashSegment
// (go/internal/storage/cypher/package/registry/artifact_writer.go)
// byte-for-byte: it backslash-escapes every literal '\' and ':' in raw so the
// segment can sit on either side of the ':' separator without being mistaken
// for it. Duplicated rather than imported because packageRegistryEscapeHashSegment
// is unexported; a segment containing neither character is returned
// unchanged, matching the production function's fast path for the common
// case of hex digests and conventional algorithm names.
func packageArtifactHashSegmentEscape(raw string) string {
	if !strings.ContainsAny(raw, `\:`) {
		return raw
	}
	var b strings.Builder
	// The worst case is every byte needing an escape, doubling the output --
	// len(raw)+4 undersizes that case and forces strings.Builder to
	// reallocate mid-write (measured: 2 mallocs instead of 1 for a
	// fully-escaped input via testing.AllocsPerRun, see
	// TestPackageArtifactHashSegmentEscapeAllocatesOnce).
	b.Grow(2 * len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' || raw[i] == ':' {
			b.WriteByte('\\')
		}
		b.WriteByte(raw[i])
	}
	return b.String()
}

// TestPackageArtifactHashSegmentEscapeAllocatesOnce pins the Grow sizing
// fix: a worst-case input where every byte needs escaping must allocate
// exactly once (the Grow(2*len(raw)) pre-allocation), not twice (an
// undersized Grow followed by strings.Builder's own reallocation).
func TestPackageArtifactHashSegmentEscapeAllocatesOnce(t *testing.T) {
	// Not t.Parallel(): testing.AllocsPerRun panics if called from a
	// parallel subtest.
	worstCase := strings.Repeat(":", 64)
	allocs := testing.AllocsPerRun(100, func() {
		_ = packageArtifactHashSegmentEscape(worstCase)
	})
	if allocs > 1 {
		t.Errorf("packageArtifactHashSegmentEscape(%d-byte fully-escaped input) allocated %v times, want at most 1 (Grow is undersized)", len(worstCase), allocs)
	}
}

// packageArtifactHashesFromFixture derives the expected PackageArtifact
// hashes property value from a decoded package_registry.package_artifact
// payload (verified through factschema.DecodePackageRegistryPackageArtifact
// and fixturepack), joining its "hashes" map as sorted "algorithm:digest"
// pairs with "|" — mirroring packageRegistryHashPairs and boltPropertyString.
func packageArtifactHashesFromFixture(t *testing.T) string {
	t.Helper()

	payload, ok := fixturepack.ValidPayload("package_registry.package_artifact")
	if !ok {
		t.Fatal("fixturepack missing valid payload for package_registry.package_artifact")
	}
	payload["package_id"] = "github.com/acme/lib-common"
	payload["version_id"] = "github.com/acme/lib-common@1.0.0"
	payload["version"] = "1.0.0"
	payload["artifact_key"] = "lib-common-1.0.0.tar.gz"
	payload["hashes"] = map[string]any{
		"sha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		"sha512": "cf83e1357eefb8bdf1542850d66d8007d620e4050b5715dc83f4a921d36ce9ce47d0d13c5d85f2b0ff8318d2877eec2f63b931bd47417a81a538327af927da3e",
	}
	decoded, err := factschema.DecodePackageRegistryPackageArtifact(factschema.Envelope{
		FactKind:      "package_registry.package_artifact",
		SchemaVersion: "1.0.0",
		StableFactKey: packageArtifactHashesCassetteStableKey,
		ScopeID:       "package_registry:go:github.com/acme/lib-common",
		GenerationID:  "fixture-pkgreg-go-acme-gen1",
		Payload:       payload,
	})
	if err != nil {
		t.Fatalf("DecodePackageRegistryPackageArtifact: %v", err)
	}
	pairs := make([]string, 0, len(decoded.Hashes))
	for algorithm, digest := range decoded.Hashes {
		pairs = append(pairs, packageArtifactHashSegmentEscape(algorithm)+":"+
			packageArtifactHashSegmentEscape(strings.TrimSpace(digest)))
	}
	sort.Strings(pairs)
	return strings.Join(pairs, "|")
}

// TestLoadSnapshotPackageArtifactHashesEntryMatchesCassette proves the
// COMMITTED rn-package-artifact-hashes entry in
// testdata/golden/e2e-20repo-snapshot.json parses with the expected
// label/property shape and pins the SAME value derived through the typed
// package_artifact decode + hash-escaping seam.
func TestLoadSnapshotPackageArtifactHashesEntryMatchesCassette(t *testing.T) {
	snap, err := LoadSnapshot(goldenSnapshotPath())
	if err != nil {
		t.Fatalf("LoadSnapshot: %v", err)
	}
	var found *RequiredNode
	for i := range snap.Graph.RequiredNodes {
		if snap.Graph.RequiredNodes[i].ID == "rn-package-artifact-hashes" {
			found = &snap.Graph.RequiredNodes[i]
			break
		}
	}
	if found == nil {
		t.Fatal("testdata/golden/e2e-20repo-snapshot.json required_nodes is missing rn-package-artifact-hashes")
	}
	if found.Label != "PackageArtifact" {
		t.Fatalf("Label = %q, want %q", found.Label, "PackageArtifact")
	}
	if len(found.RequiredNodeProperties) != 1 || found.RequiredNodeProperties[0] != "hashes" {
		t.Fatalf("RequiredNodeProperties = %v, want [hashes]", found.RequiredNodeProperties)
	}

	want := packageArtifactHashesFromFixture(t)
	allowed := found.AllowedNodePropertyValues["hashes"]
	if len(allowed) != 1 || allowed[0] != want {
		t.Fatalf("AllowedNodePropertyValues[hashes] = %v, want [%s]", allowed, want)
	}
}

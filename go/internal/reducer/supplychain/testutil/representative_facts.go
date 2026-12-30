// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
)

// MixedDigestA is the first distinct subject digest of the mixed-version fixtures.
var MixedDigestA = MixedHexDigest('a')

// MixedDigestB is the second distinct subject digest of the mixed-version fixtures.
var MixedDigestB = MixedHexDigest('b')

// MixedDigestC is the third distinct subject digest of the mixed-version fixtures.
var MixedDigestC = MixedHexDigest('c')

// MixedEnvs returns the installed-row facts of rows and one scanner analysis per
// digest-bearing scope.
func MixedEnvs(rows []MixedRow) (out []facts.Envelope, analyses []facts.Envelope) {
	seen := map[string]bool{}
	for _, r := range rows {
		e := UbuntuCurl("22.04", r.Ver).Envelope()
		e.FactID, e.ScopeID, e.GenerationID = r.ID, "image://"+r.Scope, "g-"+r.Scope
		out = append(out, e)
		if r.Digest != "" && !seen[r.Scope] {
			seen[r.Scope] = true
			analyses = append(analyses, ScannerWorkerAnalysisFact("image://"+r.Scope, "g-"+r.Scope, r.Digest, "registry.example/"+r.Scope+"@"+r.Digest))
		}
	}
	return out, analyses
}

// MixedHexDigest returns a 64-character image digest made of one repeated byte.
func MixedHexDigest(c byte) string {
	b := make([]byte, 64)
	for i := range b {
		b[i] = c
	}
	return "sha256:" + string(b)
}

// MixedRow is one installed row: its fact id, installed version, scope and image digest.
type MixedRow struct{ ID, Ver, Scope, Digest string }

// MixedTopologies enumerates the mixed-version representative topologies under test.
var MixedTopologies = []MixedTopology{
	{"two digests", []MixedRow{{"row-v", RepJoinVersion, "a", MixedDigestA}, {"row-n", "", "b", MixedDigestB}}},
	{"digest and digest-less", []MixedRow{{"row-v", RepJoinVersion, "a", MixedDigestA}, {"row-n", "", "b", ""}}},
	{"digest-less and digest", []MixedRow{{"row-v", RepJoinVersion, "a", ""}, {"row-n", "", "b", MixedDigestB}}},
	{"two digest-less", []MixedRow{{"row-v", RepJoinVersion, "a", ""}, {"row-n", "", "b", ""}}},
	{"one digest holds both", []MixedRow{{"row-v", RepJoinVersion, "a", MixedDigestA}, {"row-n", "", "a", MixedDigestA}}},
	{"whitespace version", []MixedRow{{"row-v", RepJoinVersion, "a", MixedDigestA}, {"row-n", "  ", "b", MixedDigestB}}},
	{"three digests", []MixedRow{{"row-v", RepJoinVersion, "a", MixedDigestA}, {"row-w", RepJoinVersion, "b", MixedDigestB}, {"row-n", "", "c", MixedDigestC}}},
}

// MixedTopology is a set of installed rows for the ruling 9990-f6 tests: one or more
// rows with an installed version and one or more without, placed in scopes with or
// without an image digest.
type MixedTopology struct {
	Name string
	Rows []MixedRow
}

// RepDirectOrderLabel labels an envelope ordering for representative-direct failure messages.
func RepDirectOrderLabel(envelopes []facts.Envelope) string {
	ids := make([]string, 0, len(envelopes))
	for _, e := range envelopes {
		ids = append(ids, e.FactID)
	}
	return strings.Join(ids, ",")
}

// RepDirectOtherID is the fact id of the fact that cannot join the host's row in
// every scenario below, so a control can be built by dropping it by id.
const RepDirectOtherID = "affected-other"

// RepJoinNoPURLFact is the host vendor's fact for the installed version, with a
// blank ecosystem and no purl to name a version family.
func RepJoinNoPURLFact(packageID string) facts.Envelope {
	return facts.Envelope{FactID: "affected-no-purl", FactKind: chain.VulnerabilityAffectedPackageFactKind, Payload: map[string]any{
		"cve_id": VendorLineCVE, "advisory_id": "USN-9990-1", "source": "ubuntu",
		"package_id": packageID, "package_name": "curl", "affected_versions": []any{RepJoinVersion},
	}}
}

// RepJoinOtherFact is a fact from a source that is not the host's vendor. It
// carries a fix below the host so a leak of that fix shows on the finding. A
// source of osv with the ecosystem os reads the vendor from the purl, so such a
// fact is given no purl: it stays a fact that cannot join.
func RepJoinOtherFact(factID, source, ecosystem string) facts.Envelope {
	payload := map[string]any{
		"cve_id": VendorLineCVE, "advisory_id": "EXT-" + factID, "package_id": RepJoinPackageID,
		"package_name": "curl", "fixed_versions": []any{"1.0-2"},
	}
	if source != "" {
		payload["source"] = source
	}
	if ecosystem != "" {
		payload["ecosystem"] = ecosystem
	}
	return facts.Envelope{FactID: factID, FactKind: chain.VulnerabilityAffectedPackageFactKind, Payload: payload}
}

// RepJoinOwnFact is the fact of the host's own vendor. Its purl names the host's
// release line and its exact-version list names the installed version.
func RepJoinOwnFact(ecosystem string) facts.Envelope {
	payload := map[string]any{
		"cve_id": VendorLineCVE, "advisory_id": "USN-9990-1", "source": "ubuntu",
		"package_id": RepJoinPackageID, "package_name": "curl", "purl": RepJoinPURL,
		"affected_versions": []any{RepJoinVersion},
	}
	if ecosystem != "" {
		payload["ecosystem"] = ecosystem
	}
	return facts.Envelope{FactID: "affected-own", FactKind: chain.VulnerabilityAffectedPackageFactKind, Payload: payload}
}

// RepJoinPURL is the canonical package URL for representative-join fixtures.
const RepJoinPURL = "pkg:deb/ubuntu/curl?arch=amd64&distro=ubuntu-22.04"

// RepJoinPackageID is the canonical package id for representative-join fixtures.
const RepJoinPackageID = "pkg:deb/ubuntu/curl"

// RepJoinPermutations returns every ordering of envelopes.
func RepJoinPermutations(envelopes []facts.Envelope) [][]facts.Envelope {
	if len(envelopes) < 2 {
		return [][]facts.Envelope{slices.Clone(envelopes)}
	}
	var out [][]facts.Envelope
	for i := range envelopes {
		rest := slices.Delete(slices.Clone(envelopes), i, i+1)
		for _, tail := range RepJoinPermutations(rest) {
			out = append(out, append([]facts.Envelope{envelopes[i]}, tail...))
		}
	}
	return out
}

// RepJoinVendorFixFact is the host vendor's fact with a fix above the installed
// version, spelled with the given ecosystem.
func RepJoinVendorFixFact(ecosystem string) facts.Envelope {
	payload := map[string]any{
		"cve_id": VendorLineCVE, "advisory_id": "USN-9990-1", "source": "ubuntu",
		"package_id": RepJoinPackageID, "package_name": "curl", "purl": RepJoinPURL,
		"fixed_versions": []any{"1.0-5"},
	}
	if ecosystem != "" {
		payload["ecosystem"] = ecosystem
	}
	return facts.Envelope{FactID: "affected-own", FactKind: chain.VulnerabilityAffectedPackageFactKind, Payload: payload}
}

// RepJoinVersion is the canonical package version for representative-join fixtures.
const RepJoinVersion = "1.0-3"

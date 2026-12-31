// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/model"
)

func TestOSFactBuilders(t *testing.T) {
	t.Parallel()

	payload := map[string]any{
		"distro": "debian", "distro_version": "12", "package_manager": "dpkg",
		"name": "curl", "version": "7.88.1-10+deb12u2", "arch": "amd64",
	}
	mustEnvelope(t, "OSPackageFact", OSPackageFact("os-1", "scope-1", payload), "os-1")
	mustEnvelope(t, "RPMOSPackageFact", RPMOSPackageFact("os-2", payload), "os-2")
	mustEnvelope(t, "NVDCVEFact", NVDCVEFact("CVE-2026-0001"), "nvd-CVE-2026-0001")
	mustEnvelope(t, "AliasCVEFact",
		AliasCVEFact("alias-1", "CVE-2026-0001", "osv", "GHSA-1", "CVE-2026-0001"), "alias-1")
	mustEnvelope(t, "AliasAffectedPackageFact",
		AliasAffectedPackageFact("alias-2", "CVE-2026-0001", "osv", "GHSA-1"), "alias-2")
	mustEnvelope(t, "DigestVersionRow",
		DigestVersionRow("1.2.3", "row-1", "scope-1", "gen-1"), "row-1")

	for name, row := range map[string]InstalledOSRow{
		"DebianCurl": DebianCurl("12", "7.88.1-10+deb12u2"),
		"UbuntuCurl": UbuntuCurl("22.04", "7.81.0-1ubuntu1"),
		"AlpineCurl": AlpineCurl("3.18", "8.5.0-r0"),
		"AlmaCurl":   AlmaCurl("9", "7.76.1-26.el9"),
		"RockyCurl":  RockyCurl("9", "7.76.1-26.el9"),
		"LibsslRow":  LibsslRow("debian", "12", "3.0.11-1~deb12u2", "openssl"),
	} {
		env := row.Envelope()
		if env.FactKind == "" || len(env.Payload) == 0 {
			t.Fatalf("%s: envelope incomplete: %+v", name, env)
		}
		if row.Name == "" {
			t.Fatalf("%s: row name empty", name)
		}
	}

	if BookwormRow.Distro != "debian" || BookwormRow.DistroVersion != "12" {
		t.Fatalf("BookwormRow = %+v, want the debian 12 row", BookwormRow)
	}

	rng := OSIntroducedFixedRange("1.0", "1.3.0")
	if len(rng.Events) == 0 {
		t.Fatalf("OSIntroducedFixedRange has no events: %+v", rng)
	}
	vendor := VendorLineFact("debian", "pkg:deb/debian/curl", "1.0-1")
	if vendor.CVEID != VendorLineCVE || vendor.Name != "curl" {
		t.Fatalf("VendorLineFact = %+v", vendor)
	}

	// Vendor-line facts carry a purl payload key; seed it through the builder shape.
	vendorEnv := AliasAffectedPackageFact("alias-3", "CVE-2026-0001", "osv", "GHSA-1")
	stamped := WithDistroLine(vendorEnv, "debian-12")
	if got, _ := stamped.Payload["purl"].(string); got == "" {
		t.Fatalf("WithDistroLine did not stamp a purl: %+v", stamped.Payload)
	}
	withPURL := WithVendorLinePURL(AliasAffectedPackageFact("alias-4", "CVE-2026-0001", "osv", "GHSA-1"), "pkg:deb/debian/curl?distro=debian-12")
	if got := withPURL.Payload["purl"]; got != "pkg:deb/debian/curl?distro=debian-12" {
		t.Fatalf("WithVendorLinePURL purl = %v", got)
	}

	ids := PackageFactIDs([]model.AffectedPackage{{}, {}})
	if len(ids) != 2 {
		t.Fatalf("PackageFactIDs = %v, want 2 entries", ids)
	}

	fleet := FleetOSRow(DebianCurl("12", "7.88.1-10+deb12u2"), "scope-1", "gen-1", ImpactSubjectDigest)
	if len(fleet) == 0 {
		t.Fatal("FleetOSRow returned no envelopes")
	}
}

func TestOSFixtureLoaders(t *testing.T) {
	t.Parallel()

	converted := ConvertedOSVFixture(t, FrozenDebianCVE, false)
	if len(converted) == 0 {
		t.Fatalf("ConvertedOSVFixture(%q) returned no envelopes", FrozenDebianCVE)
	}
	reversed := ConvertedOSVFixture(t, "built-merge-mixed", true)
	forward := ConvertedOSVFixture(t, "built-merge-mixed", false)
	if len(reversed) != len(forward) {
		t.Fatalf("reversed fixture has %d envelopes, want %d", len(reversed), len(forward))
	}
	if purl := OSVFixtureFirstEntryPURL(t, "file-ubuntu-cve-2016-5419"); purl == "" {
		t.Fatal("OSVFixtureFirstEntryPURL returned empty")
	}
	if upstream := OSVFixtureUpstream(t, "file-alsa-2021-4511"); len(upstream) == 0 {
		t.Fatal("OSVFixtureUpstream returned no ids")
	}
	dla, _ := RetractedDLA(t, "")
	if len(dla) == 0 {
		t.Fatal("RetractedDLA returned no envelopes")
	}
	upstream := UpstreamEnvelopes(t, nil, "built-cycle-a", "built-cycle-b")
	if len(upstream) == 0 {
		t.Fatal("UpstreamEnvelopes returned no envelopes")
	}
	cassette := LoadGoldenCassetteScopeEnvelopes(t, "vulnerability_intelligence:supply-chain-demo:debian-image")
	if len(cassette) == 0 {
		t.Fatal("LoadGoldenCassetteScopeEnvelopes returned no envelopes")
	}
	if _, ok := goldenFixtureScopeByID("vulnerability_intelligence:unknown:scope"); ok {
		t.Fatal("goldenFixtureScopeByID accepted unknown scope")
	}

	orders := EveryOrder(converted[:1])
	if len(orders) != 1 {
		t.Fatalf("EveryOrder(single) = %d orders, want 1", len(orders))
	}
	named := Orderings(converted[:2])
	if len(named) == 0 {
		t.Fatal("Orderings returned no orderings")
	}
}

func TestFixturePathResolvesCoreTestdata(t *testing.T) {
	t.Parallel()

	path := coreTestdataPath("osv-converted", "_upstream.json")
	if len(path) == 0 {
		t.Fatal("coreTestdataPath returned empty")
	}
	// The frozen corpus must exist at the resolved location regardless of
	// the calling package's working directory.
	converted := ConvertedOSVFixture(t, FrozenDebianCVE, false)
	if len(converted) == 0 {
		t.Fatal("fixture load through coreTestdataPath returned nothing")
	}
}

func TestGoldenCassetteScopeIDsLoadNonEmptyEnvelopes(t *testing.T) {
	t.Parallel()

	scopeIDs := GoldenCassetteScopeIDs()
	if len(scopeIDs) == 0 {
		t.Fatal("GoldenCassetteScopeIDs returned empty slice")
	}
	for _, scopeID := range scopeIDs {
		envs := LoadGoldenCassetteScopeEnvelopes(t, scopeID)
		if len(envs) == 0 {
			t.Fatalf("LoadGoldenCassetteScopeEnvelopes(%q) returned no envelopes", scopeID)
		}
	}
}

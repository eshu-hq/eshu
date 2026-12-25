// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannercomponent

import (
	"strings"
	"testing"
)

// TestDocumentImportSeedPinsMatchRepublishedDigests pins the #12320
// republished document-import seed digests: the host-side registry must
// carry the OCR-current images on both platforms, and admission must
// reject a seeded manifest still carrying either retired pre-repin
// digest on the executing platform.
func TestDocumentImportSeedPinsMatchRepublishedDigests(t *testing.T) {
	t.Parallel()

	const repo = "ghcr.io/eshu-hq/eshu-collector-document-import"
	want := map[string]string{
		"linux/amd64": repo + "@sha256:1f5c4b85319aad295045b5fefe7a22f996716a07bbf387d1160b22d24e00e1d6",
		"linux/arm64": repo + "@sha256:027266a23356c9d446ec54a304660326062ee240034e4725113af18a44e21617",
	}
	retired := map[string]string{
		"linux/amd64": repo + "@sha256:2e813571b2e23367cbf09e4fb8c1bff6028a81567c8d55001511a8e8f8a40ca5",
		"linux/arm64": repo + "@sha256:e15c3b8f1597537ca2661e6fbf5a26c2515a3c818be77e2f9e0e8770ae0e9d5d",
	}

	pins, ok := satelliteSeedPins[SatelliteDocumentImportID]
	if !ok {
		t.Fatalf("satelliteSeedPins has no %q entry", SatelliteDocumentImportID)
	}
	for platform, image := range want {
		if got := pins[platform]; got != image {
			t.Errorf("satelliteSeedPins[%q][%q] = %q, want republished %q", SatelliteDocumentImportID, platform, got, image)
		}
		if got := SatelliteSeedPins()[SatelliteDocumentImportID][platform]; got != image {
			t.Errorf("SatelliteSeedPins()[%q][%q] = %q, want republished %q", SatelliteDocumentImportID, platform, got, image)
		}
	}
	for platform, stale := range retired {
		if got := pins[platform]; got == stale {
			t.Errorf("satelliteSeedPins[%q][%q] still carries the retired pre-repin digest", SatelliteDocumentImportID, platform)
		}
		for other, got := range pins {
			if got == stale {
				t.Errorf("satelliteSeedPins[%q][%q] carries retired digest from %q slot", SatelliteDocumentImportID, other, platform)
			}
		}
	}

	for platform, stale := range retired {
		manifest := pinnedSatelliteManifest(t, SatelliteDocumentImportID)
		setSatelliteArtifactImage(t, &manifest, platform, stale)
		err := VerifySatelliteSeededArtifact(manifest, platform)
		if err == nil {
			t.Errorf("VerifySatelliteSeededArtifact(retired %q) error = nil, want denial", platform)
			continue
		}
		if !strings.Contains(err.Error(), "pinned") {
			t.Errorf("VerifySatelliteSeededArtifact(retired %q) error = %v, want pinned-image denial", platform, err)
		}
		if strings.Contains(err.Error(), stale) || strings.Contains(err.Error(), want[platform]) {
			t.Errorf("VerifySatelliteSeededArtifact(retired %q) error = %v, must not echo an image value", platform, err)
		}
	}

	for platform := range want {
		if err := VerifySatelliteSeededArtifact(pinnedSatelliteManifest(t, SatelliteDocumentImportID), platform); err != nil {
			t.Errorf("VerifySatelliteSeededArtifact(republished %q) error = %v, want nil", platform, err)
		}
	}
}

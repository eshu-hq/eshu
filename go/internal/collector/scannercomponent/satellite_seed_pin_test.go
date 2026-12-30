// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannercomponent

import (
	"strings"
	"testing"
)

// publishedSatellitePins records, per satellite, the pure-Go seed digests
// published by the extracted satellite repositories and every digest a
// previous pin retired. The want digests are the artifacts[] entries of the
// manifests in eshu-hq/eshu-collector-document-import and
// eshu-hq/eshu-collector-media-import.
var publishedSatellitePins = map[string]struct {
	repo    string
	want    map[string]string
	retired map[string][]string
}{
	SatelliteDocumentImportID: {
		repo: "ghcr.io/eshu-hq/eshu-collector-document-import",
		want: map[string]string{
			"linux/amd64": "ghcr.io/eshu-hq/eshu-collector-document-import@sha256:45390c82a13a20f721d9dad77b2fbb2936f8d7cfd1b3e88e94c5ef4800d7128f",
			"linux/arm64": "ghcr.io/eshu-hq/eshu-collector-document-import@sha256:a9faa106dd41399919d750ae8f465649041262896ea474431d87e8621e0234e8",
		},
		retired: map[string][]string{
			"linux/amd64": {
				"ghcr.io/eshu-hq/eshu-collector-document-import@sha256:1f5c4b85319aad295045b5fefe7a22f996716a07bbf387d1160b22d24e00e1d6",
				"ghcr.io/eshu-hq/eshu-collector-document-import@sha256:2e813571b2e23367cbf09e4fb8c1bff6028a81567c8d55001511a8e8f8a40ca5",
				"ghcr.io/eshu-hq/eshu-collector-document-import@sha256:fe089d1ea4764afc827e617abc2a200e7a8c834ee5df55f90bd1dc9647436623",
				"ghcr.io/eshu-hq/eshu-collector-document-import@sha256:89fe3ffe17cf1bba8797a9eaef7a0133495c035b2980b9f1d97da5f14b44bd22",
			},
			"linux/arm64": {
				"ghcr.io/eshu-hq/eshu-collector-document-import@sha256:027266a23356c9d446ec54a304660326062ee240034e4725113af18a44e21617",
				"ghcr.io/eshu-hq/eshu-collector-document-import@sha256:e15c3b8f1597537ca2661e6fbf5a26c2515a3c818be77e2f9e0e8770ae0e9d5d",
				"ghcr.io/eshu-hq/eshu-collector-document-import@sha256:0be0d5908b08007300ba9bb29990434fccbd1029792b2c226aa1ca3b5e6393d6",
				"ghcr.io/eshu-hq/eshu-collector-document-import@sha256:a416bb8c6aa1d079a90d97952e3f544d8553c051ef56790fb9ebb7a14d03a46f",
			},
		},
	},
	SatelliteMediaImportID: {
		repo: "ghcr.io/eshu-hq/eshu-collector-media-import",
		want: map[string]string{
			"linux/amd64": "ghcr.io/eshu-hq/eshu-collector-media-import@sha256:a276a075176a7b086edd7752edf3ef353caed41f1ad42be1798fe9e1251732a5",
			"linux/arm64": "ghcr.io/eshu-hq/eshu-collector-media-import@sha256:e5dca2168e89dac225774e8fca1562e487479549542bff0ba0529a952c5ec22d",
		},
		retired: map[string][]string{
			"linux/amd64": {
				"ghcr.io/eshu-hq/eshu-collector-media-import@sha256:bae515ec1b7543696a1641eccbfa7c5e6c73220702573c54690f771eee455ce4",
				"ghcr.io/eshu-hq/eshu-collector-media-import@sha256:142e7b35e86a9d2e9148fa628f242fcdd1dd6093635e28c9634b56a4c2148f0d",
			},
			"linux/arm64": {
				"ghcr.io/eshu-hq/eshu-collector-media-import@sha256:348d7ae76d875e52eb95ebfc25ede0599dc959e7d4fd74a0a2c3efdba98bfb22",
				"ghcr.io/eshu-hq/eshu-collector-media-import@sha256:2666551b9e41013e06416c22dfa06a82dd7df50f35009462fca5787509409901",
			},
		},
	},
}

// TestSatelliteSeedPinsMatchPublishedDigests pins the published pure-Go
// satellite seed digests: the host-side registry must carry the published
// images on both platforms for both satellites, and admission must reject
// a seeded manifest still carrying any retired pre-repin digest on the
// executing platform.
func TestSatelliteSeedPinsMatchPublishedDigests(t *testing.T) {
	t.Parallel()

	for id, published := range publishedSatellitePins {
		t.Run(id, func(t *testing.T) {
			t.Parallel()

			pins, ok := satelliteSeedPins[id]
			if !ok {
				t.Fatalf("satelliteSeedPins has no %q entry", id)
			}
			for platform, image := range published.want {
				if !strings.HasPrefix(image, published.repo+"@sha256:") {
					t.Fatalf("want image %q is not a digest of %q", image, published.repo)
				}
				if got := pins[platform]; got != image {
					t.Errorf("satelliteSeedPins[%q][%q] = %q, want published %q", id, platform, got, image)
				}
				if got := SatelliteSeedPins()[id][platform]; got != image {
					t.Errorf("SatelliteSeedPins()[%q][%q] = %q, want published %q", id, platform, got, image)
				}
			}
			for platform, staleImages := range published.retired {
				for _, stale := range staleImages {
					for other, got := range pins {
						if got == stale {
							t.Errorf("satelliteSeedPins[%q][%q] carries retired digest from %q slot", id, other, platform)
						}
					}
					manifest := pinnedSatelliteManifest(t, id)
					setSatelliteArtifactImage(t, &manifest, platform, stale)
					err := VerifySatelliteSeededArtifact(manifest, platform)
					if err == nil {
						t.Errorf("VerifySatelliteSeededArtifact(retired %q) error = nil, want denial", platform)
						continue
					}
					if !strings.Contains(err.Error(), "pinned") {
						t.Errorf("VerifySatelliteSeededArtifact(retired %q) error = %v, want pinned-image denial", platform, err)
					}
					if strings.Contains(err.Error(), stale) || strings.Contains(err.Error(), published.want[platform]) {
						t.Errorf("VerifySatelliteSeededArtifact(retired %q) error = %v, must not echo an image value", platform, err)
					}
				}
			}
			for platform := range published.want {
				if err := VerifySatelliteSeededArtifact(pinnedSatelliteManifest(t, id), platform); err != nil {
					t.Errorf("VerifySatelliteSeededArtifact(published %q) error = %v, want nil", platform, err)
				}
			}
		})
	}
}

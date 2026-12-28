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
			"linux/amd64": "ghcr.io/eshu-hq/eshu-collector-document-import@sha256:b743cabe8864e4e683fad55521563a65fb19a805fb40706604d95d86d7b6582e",
			"linux/arm64": "ghcr.io/eshu-hq/eshu-collector-document-import@sha256:eef02a3c4feed23239be0177e9e5d700091ec1f4c307b6012dbd4640e520586d",
		},
		retired: map[string][]string{
			"linux/amd64": {
				"ghcr.io/eshu-hq/eshu-collector-document-import@sha256:1f5c4b85319aad295045b5fefe7a22f996716a07bbf387d1160b22d24e00e1d6",
				"ghcr.io/eshu-hq/eshu-collector-document-import@sha256:2e813571b2e23367cbf09e4fb8c1bff6028a81567c8d55001511a8e8f8a40ca5",
			},
			"linux/arm64": {
				"ghcr.io/eshu-hq/eshu-collector-document-import@sha256:027266a23356c9d446ec54a304660326062ee240034e4725113af18a44e21617",
				"ghcr.io/eshu-hq/eshu-collector-document-import@sha256:e15c3b8f1597537ca2661e6fbf5a26c2515a3c818be77e2f9e0e8770ae0e9d5d",
			},
		},
	},
	SatelliteMediaImportID: {
		repo: "ghcr.io/eshu-hq/eshu-collector-media-import",
		want: map[string]string{
			"linux/amd64": "ghcr.io/eshu-hq/eshu-collector-media-import@sha256:0bcca1022f465b8985c346ff5072993127da22753065712466bbffab1f8e616f",
			"linux/arm64": "ghcr.io/eshu-hq/eshu-collector-media-import@sha256:9e9dd9256dde6fadaba56f4aeac20b3e8475aeb02a3e591a3453aa90cfc0df92",
		},
		retired: map[string][]string{
			"linux/amd64": {
				"ghcr.io/eshu-hq/eshu-collector-media-import@sha256:bae515ec1b7543696a1641eccbfa7c5e6c73220702573c54690f771eee455ce4",
			},
			"linux/arm64": {
				"ghcr.io/eshu-hq/eshu-collector-media-import@sha256:348d7ae76d875e52eb95ebfc25ede0599dc959e7d4fd74a0a2c3efdba98bfb22",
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

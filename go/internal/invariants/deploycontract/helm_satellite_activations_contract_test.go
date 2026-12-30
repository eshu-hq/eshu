// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deploycontract

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
	"gopkg.in/yaml.v3"
)

// satelliteActivationValues carries the reviewed eshu-side activation
// contract for the two Event-B seed-capable satellite images (Refs #8879).
// Each entry mirrors one `componentExtensionCollector.activations` item for
// the eshu-deploy chart: identity, digest-only seed image (linux/amd64, the
// QA node arch), and the exact emitted fact kinds the component needs. The
// chart-side copy is applied in the deploy step; these entries are what it
// must match. Digests are the published pure-Go satellite digests from
// eshu-hq/eshu-collector-document-import and
// eshu-hq/eshu-collector-media-import, bound to the host-side
// scannercomponent.SatelliteSeedPins registry below.
const satelliteActivationValues = `
- instanceId: ocr-cx-qa
  componentId: dev.eshu.collector.document_import
  componentVersion: 0.1.0
  mode: scheduled
  seed:
    image: ghcr.io/eshu-hq/eshu-collector-document-import@sha256:45390c82a13a20f721d9dad77b2fbb2936f8d7cfd1b3e88e94c5ef4800d7128f
    command: ["/usr/local/bin/collector", "seed"]
    pullPolicy: IfNotPresent
  grants:
    - kind: documentation_document
      schemaVersions: ["1.0.0"]
      scope: documentation
    - kind: documentation_section
      schemaVersions: ["1.1.0"]
      scope: documentation
- instanceId: transcription-cx-qa
  componentId: dev.eshu.collector.media_import
  componentVersion: 0.1.0
  mode: scheduled
  seed:
    image: ghcr.io/eshu-hq/eshu-collector-media-import@sha256:a276a075176a7b086edd7752edf3ef353caed41f1ad42be1798fe9e1251732a5
    command: ["/usr/local/bin/collector", "seed"]
    pullPolicy: IfNotPresent
  grants:
    - kind: documentation_document
      schemaVersions: ["1.0.0"]
      scope: documentation
    - kind: documentation_section
      schemaVersions: ["1.1.0"]
      scope: documentation
`

type satelliteActivationSeed struct {
	Image      string   `yaml:"image"`
	Command    []string `yaml:"command"`
	PullPolicy string   `yaml:"pullPolicy"`
}

type satelliteActivationGrant struct {
	Kind           string   `yaml:"kind"`
	SchemaVersions []string `yaml:"schemaVersions"`
	Scope          string   `yaml:"scope"`
}

type satelliteActivation struct {
	InstanceID       string                     `yaml:"instanceId"`
	ComponentID      string                     `yaml:"componentId"`
	ComponentVersion string                     `yaml:"componentVersion"`
	Mode             string                     `yaml:"mode"`
	Seed             satelliteActivationSeed    `yaml:"seed"`
	Grants           []satelliteActivationGrant `yaml:"grants"`
}

var (
	satelliteSeedImagePattern  = regexp.MustCompile(`^ghcr\.io/eshu-hq/eshu-collector-(document-import|media-import)@sha256:[0-9a-f]{64}$`)
	satelliteInstanceIDPattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	satelliteModePattern       = regexp.MustCompile(`^[a-z0-9_-]+$`)
)

// satelliteManifestFixtures mirrors the caller manifests the extracted
// satellite repositories publish (eshu-hq/eshu-collector-document-import
// and eshu-hq/eshu-collector-media-import), pinned to the published
// pure-Go seed digests: the arbiter-ruled source of truth, now carried as
// a contract fixture because no caller manifest.yaml lives in this tree
// (Refs #8879).
var satelliteManifestFixtures = map[string]string{
	"dev.eshu.collector.document_import": `
apiVersion: eshu.dev/v1alpha1
kind: ComponentPackage
metadata:
  id: dev.eshu.collector.document_import
  name: Document import collector (OCR satellite caller)
  publisher: eshu-hq
  version: 0.1.0
spec:
  compatibleCore: ">=0.0.5 <0.2.0"
  componentType: collector
  collectorKinds:
    - documentation
  runtime:
    sdkProtocol: collector-sdk/v1alpha1
    adapter: process
  artifacts:
    - platform: linux/amd64
      image: ghcr.io/eshu-hq/eshu-collector-document-import@sha256:45390c82a13a20f721d9dad77b2fbb2936f8d7cfd1b3e88e94c5ef4800d7128f
    - platform: linux/arm64
      image: ghcr.io/eshu-hq/eshu-collector-document-import@sha256:a9faa106dd41399919d750ae8f465649041262896ea474431d87e8621e0234e8
  emittedFacts:
    - kind: documentation_document
      payloadSchemaRef: documentation_document
      schemaVersions:
        - 1.0.0
      sourceConfidence:
        - observed
    - kind: documentation_section
      payloadSchemaRef: documentation_section
      schemaVersions:
        - 1.1.0
      sourceConfidence:
        - observed
  consumerContracts:
    reducer:
      phases:
        - documentation_materialization
  telemetry:
    metricsPrefix: eshu_dp_collector_document_import_
`,
	"dev.eshu.collector.media_import": `
apiVersion: eshu.dev/v1alpha1
kind: ComponentPackage
metadata:
  id: dev.eshu.collector.media_import
  name: Media-import transcription satellite (8879 seed)
  publisher: eshu-hq
  version: 0.1.0
spec:
  compatibleCore: ">=0.0.5 <0.2.0"
  componentType: collector
  collectorKinds:
    - documentation
  runtime:
    sdkProtocol: collector-sdk/v1alpha1
    adapter: process
  artifacts:
    - platform: linux/amd64
      image: ghcr.io/eshu-hq/eshu-collector-media-import@sha256:a276a075176a7b086edd7752edf3ef353caed41f1ad42be1798fe9e1251732a5
    - platform: linux/arm64
      image: ghcr.io/eshu-hq/eshu-collector-media-import@sha256:e5dca2168e89dac225774e8fca1562e487479549542bff0ba0529a952c5ec22d
  emittedFacts:
    - kind: documentation_document
      schemaVersions:
        - 1.0.0
      sourceConfidence:
        - observed
    - kind: documentation_section
      schemaVersions:
        - 1.1.0
      sourceConfidence:
        - observed
  consumerContracts:
    reducer:
      phases:
        - documentation_materialization
  telemetry:
    metricsPrefix: eshu_dp_media_transcript_
`,
}

func parseSatelliteActivations(t *testing.T) []satelliteActivation {
	t.Helper()

	var activations []satelliteActivation
	if err := yaml.Unmarshal([]byte(satelliteActivationValues), &activations); err != nil {
		t.Fatalf("parse satellite activation values: %v", err)
	}
	return activations
}

func loadSatelliteManifest(t *testing.T, componentID string) component.Manifest {
	t.Helper()

	fixture, ok := satelliteManifestFixtures[componentID]
	if !ok {
		t.Fatalf("no manifest fixture for componentId %q", componentID)
	}
	var manifest component.Manifest
	if err := yaml.Unmarshal([]byte(fixture), &manifest); err != nil {
		t.Fatalf("decode manifest fixture for %q: %v", componentID, err)
	}
	// The fixture must stay identical to the host-side admission registry:
	// every artifact equals the scannercomponent pin for its platform, or
	// the activation contract would bless an image admission refuses.
	pins, ok := scannercomponent.SatelliteSeedPins()[componentID]
	if !ok {
		t.Fatalf("no satellite seed pins for componentId %q", componentID)
	}
	if len(manifest.Spec.Artifacts) != len(pins) {
		t.Fatalf("manifest fixture for %q artifacts = %d, registry pins = %d, want equality", componentID, len(manifest.Spec.Artifacts), len(pins))
	}
	for _, artifact := range manifest.Spec.Artifacts {
		if want, ok := pins[artifact.Platform]; !ok || artifact.Image != want {
			t.Fatalf("manifest fixture artifact for %q/%s differs from the registry pin", componentID, artifact.Platform)
		}
	}
	return manifest
}

// TestSatelliteActivationSeedImagesMatchPinnedManifests keeps the reviewed
// activation entries pointed at the exact seed images: every seed image must
// equal the digest-pinned linux/amd64 manifest artifact. A republish that
// moves the image without updating the entry (or vice versa) fails here
// instead of seeding stale bytes in QA.
func TestSatelliteActivationSeedImagesMatchPinnedManifests(t *testing.T) {
	t.Parallel()

	activations := parseSatelliteActivations(t)
	for _, activation := range activations {
		t.Run(activation.ComponentID, func(t *testing.T) {
			t.Parallel()

			if !satelliteSeedImagePattern.MatchString(activation.Seed.Image) {
				t.Fatalf("seed image %q is not a digest-only satellite image ref", activation.Seed.Image)
			}
			manifest := loadSatelliteManifest(t, activation.ComponentID)
			var want string
			for _, artifact := range manifest.Spec.Artifacts {
				if artifact.Platform == "linux/amd64" {
					want = strings.TrimSpace(artifact.Image)
				}
			}
			if want == "" {
				t.Fatalf("manifest for %q declares no linux/amd64 artifact", activation.ComponentID)
			}
			if activation.Seed.Image != want {
				t.Fatalf("seed image = %q, want pinned manifest artifact %q", activation.Seed.Image, want)
			}
		})
	}
}

// TestSatelliteActivationSeedCommandsMatchImageBinaries pins the seed init
// container command each activation runs: the canonical in-image collector
// path plus the `seed` subcommand. The chart appends --dest and --image-ref;
// an entry pointing at a relocated binary would seed nothing.
func TestSatelliteActivationSeedCommandsMatchImageBinaries(t *testing.T) {
	t.Parallel()

	activations := parseSatelliteActivations(t)
	for _, activation := range activations {
		t.Run(activation.ComponentID, func(t *testing.T) {
			t.Parallel()

			want := []string{"/usr/local/bin/collector", "seed"}
			if len(activation.Seed.Command) != len(want) {
				t.Fatalf("seed command = %q, want %q", activation.Seed.Command, want)
			}
			for i := range want {
				if activation.Seed.Command[i] != want[i] {
					t.Fatalf("seed command = %q, want %q", activation.Seed.Command, want)
				}
			}
		})
	}
}

// TestSatelliteActivationGrantsMatchManifestEmittedFacts keeps every grant
// honest: the kinds and schema versions must equal the manifest's declared
// emitted facts, every scope must be a member of the manifest's declared
// collector kinds, and the activation-built grants must pass host admission
// (Manifest.ValidateWithGrants). Grant lifetimes ride the chart default (the
// draft carries no expiresIn); the `eshu component grant` refusal on unknown
// kinds is the host-side gate.
func TestSatelliteActivationGrantsMatchManifestEmittedFacts(t *testing.T) {
	t.Parallel()

	activations := parseSatelliteActivations(t)
	for _, activation := range activations {
		t.Run(activation.ComponentID, func(t *testing.T) {
			t.Parallel()

			manifest := loadSatelliteManifest(t, activation.ComponentID)
			want := map[string]string{}
			for _, family := range manifest.Spec.EmittedFacts {
				want[family.Kind] = strings.Join(family.SchemaVersions, ",")
			}
			if len(activation.Grants) == 0 {
				t.Fatalf("activation %q declares no grants", activation.ComponentID)
			}
			declared := map[string]bool{}
			for _, scope := range manifest.Spec.CollectorKinds {
				if strings.TrimSpace(scope) != "" {
					declared[scope] = true
				}
			}
			seen := map[string]bool{}
			grants := make([]component.ProducerGrant, 0, len(activation.Grants))
			for _, grant := range activation.Grants {
				if seen[grant.Kind] {
					t.Errorf("duplicate grant %q in activation %q", grant.Kind, activation.ComponentID)
				}
				got := strings.Join(grant.SchemaVersions, ",")
				if want[grant.Kind] != got {
					t.Errorf("grant %q versions = %q, want manifest %q", grant.Kind, got, want[grant.Kind])
				}
				if strings.TrimSpace(grant.Scope) == "" {
					t.Errorf("grant %q has no scope", grant.Kind)
				} else if !declared[grant.Scope] {
					t.Errorf("grant %q scope = %q, want a member of manifest collectorKinds %q", grant.Kind, grant.Scope, manifest.Spec.CollectorKinds)
				}
				grants = append(grants, component.ProducerGrant{
					ProducerID:     activation.ComponentID,
					Version:        activation.ComponentVersion,
					Kind:           grant.Kind,
					SchemaVersions: grant.SchemaVersions,
					Scope:          grant.Scope,
					ExpiresAt:      time.Now().UTC().Add(24 * time.Hour),
				})
				seen[grant.Kind] = true
			}
			for kind := range want {
				if !seen[kind] {
					t.Errorf("manifest emitted kind %q has no activation grant entry", kind)
				}
			}
			if err := manifest.ValidateWithGrants(grants); err != nil {
				t.Errorf("activation %q grants refused at host admission: %v", activation.ComponentID, err)
			}
		})
	}
}

// TestSatelliteActivationsValuesShape pins the chart-consumable shape: two
// entries, unique DNS-safe instance IDs, the two satellite identities at
// the current manifest version, and a well-formed mode on each.
func TestSatelliteActivationsValuesShape(t *testing.T) {
	t.Parallel()

	activations := parseSatelliteActivations(t)
	if len(activations) != 2 {
		t.Fatalf("got %d satellite activations, want 2", len(activations))
	}
	wantIDs := map[string]bool{
		"dev.eshu.collector.document_import": false,
		"dev.eshu.collector.media_import":    false,
	}
	seenInstances := map[string]bool{}
	for _, activation := range activations {
		if _, ok := wantIDs[activation.ComponentID]; !ok {
			t.Errorf("unexpected componentId %q", activation.ComponentID)
			continue
		}
		wantIDs[activation.ComponentID] = true
		if len(activation.InstanceID) > 30 || !satelliteInstanceIDPattern.MatchString(activation.InstanceID) {
			t.Errorf("instanceId %q is not a DNS label of at most 30 chars", activation.InstanceID)
		}
		if seenInstances[activation.InstanceID] {
			t.Errorf("duplicate instanceId %q", activation.InstanceID)
		}
		seenInstances[activation.InstanceID] = true
		manifest := loadSatelliteManifest(t, activation.ComponentID)
		if activation.ComponentVersion != manifest.Metadata.Version {
			t.Errorf("componentVersion = %q, want manifest version %q", activation.ComponentVersion, manifest.Metadata.Version)
		}
		if !satelliteModePattern.MatchString(activation.Mode) {
			t.Errorf("mode = %q, want a chart-schema mode string", activation.Mode)
		}
	}
	for id, seen := range wantIDs {
		if !seen {
			t.Errorf("componentId %q has no activation entry", id)
		}
	}
}

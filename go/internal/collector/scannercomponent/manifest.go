// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannercomponent

import (
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
)

const (
	// IDImage identifies the image-unpacking stdio component.
	IDImage = "eshu.scanner.image"
	// IDSBOM identifies the SBOM-generation stdio component.
	IDSBOM = "eshu.scanner.sbom"
	// IDOSRuntime identifies the OS-package-extraction stdio component.
	IDOSRuntime = "eshu.scanner.osruntime"
	// IDGoReachability identifies the Go reachability stdio component. Its
	// pin below is the v0.1.0 release digest (multi-arch index); the
	// anchor above still trails at the previous publish because the full
	// re-anchor (all four pins against immutable sha-<publish-sha>
	// tags) waits on a scanner-worker main-push publish.
	IDGoReachability = "eshu.scanner.go-reachability"
	// Version is the first per-analyzer component manifest version.
	Version = "0.1.0"
	// CollectorSDKProtocolV1Alpha3 is the paged collector wire contract
	// these components speak. It mirrors collector.ProtocolVersionV1Alpha3
	// in sdk/go/collector: the value must stay identical because the host
	// admits the protocol by string and the pinned eshu-sdk/collector
	// module predates the constant.
	CollectorSDKProtocolV1Alpha3 = "collector-sdk/v1alpha3"
)

// Scanner-Publish-SHA anchors the pins below to the satellite publish that
// produced them (eshu-hq/eshu-scanner-worker release run 41401606694, main
// b18339cc43; each digest's build attestation verified against that
// repository before pinning). The verify-scanner-digest-pins gate
// (scripts/verify-scanner-digest-pins.sh, blocking tier pre-pr row
// scanner-digest-pins) resolves each pin against the immutable
// sha-<publish-sha> tag, re-verifies the attestation against the
// Scanner-Publish-Repo repository, and fails when the anchor is not a commit
// there. A republish therefore lands in two changes: the publish itself, then
// a reviewed follow-up PR bumping this SHA and the pins together (the pattern
// #9494 uses) — the publish workflow never auto-updates this file.
// Scanner-Publish-SHA: b18339cc438e39d6f387f724f94f6896070fadbd
// Scanner-Publish-Repo: eshu-hq/eshu-scanner-worker
//
// Pin semantics (#8878): these pins are platform-side admission truth, not
// seed-time comparisons. Seed checks only that --image-ref has the
// ghcr.io/eshu-hq/scanner-<name>@sha256:<64 hex> shape for its own
// component and stamps the value into the seeded manifest, because the pin
// changes the image digest and a binary can never satisfy equality against
// its own image (fixed-point impossibility). Equality is enforced later by
// VerifySeededArtifact, which the extension worker loader and the
// coordinator activation planner run over the installed manifest before any
// claim or execution: a drifted seed image is denied there. The re-pin PR
// therefore bumps this SHA, the pins, and the chart seed.image entries
// together (the activation contract test pins the mirrored in-repo chart
// values; live-chart sync rides the re-pin PR process with admission as the
// fail-closed backstop).
var artifactDigests = map[string]string{
	IDImage:          "45e1b68b21caf5edf45135eda43192ea70a6e9aab67a344a391954f78abb6dbe",
	IDSBOM:           "8b3f10c0b6b196d7bdde439b0f274c05081cf31147635f23f50ba4f80d9ab541",
	IDOSRuntime:      "88392f81687cd1dc26a64495aed85520a12d14c632447b379b63c844ce089676",
	IDGoReachability: "8e4059a2acbd020a761862a8196e25567b7119bb97ef42a228432c59f5e39284",
}

// AnalyzerFor resolves a component ID back to its analyzer. Unknown IDs fail
// closed so a binary never executes another analyzer's profile.
func AnalyzerFor(id string) (AnalyzerKind, error) {
	switch id {
	case IDImage:
		return AnalyzerImageUnpacking, nil
	case IDSBOM:
		return AnalyzerSBOMGeneration, nil
	case IDOSRuntime:
		return AnalyzerOSPackageExtraction, nil
	case IDGoReachability:
		return AnalyzerGoReachability, nil
	default:
		return "", fmt.Errorf("unknown scanner component %q", id)
	}
}

// family declares one emitted fact kind with its schema version.
type family struct {
	kind    string
	version string
}

// emittedKinds lists every fact kind one analyzer can emit, including
// degraded-path warnings (unsupported targets, malformed lockfiles, partial
// snapshots). The host rejects undeclared kinds at admission, so this list
// must cover every envelope constructor the analyzer reaches, not only the
// clean-path kinds a representative probe observes.
func emittedKinds(kind AnalyzerKind) ([]family, error) {
	switch kind {
	case AnalyzerImageUnpacking:
		return []family{
			{kind: facts.ScannerWorkerAnalysisFactKind, version: facts.ScannerWorkerSchemaVersionV1},
			{kind: facts.ScannerWorkerWarningFactKind, version: facts.ScannerWorkerSchemaVersionV1},
			{kind: chain.VulnerabilityOSPackageFactKind, version: chain.VulnerabilityIntelligenceSchemaVersionV1},
			{kind: chain.VulnerabilityWarningFactKind, version: chain.VulnerabilityIntelligenceSchemaVersionV1},
		}, nil
	case AnalyzerSBOMGeneration:
		return []family{
			{kind: chain.SBOMDocumentFactKind, version: chain.SBOMAttestationSchemaVersionV1},
			{kind: chain.SBOMComponentFactKind, version: chain.SBOMAttestationSchemaVersionV1},
			{kind: chain.SBOMWarningFactKind, version: chain.SBOMAttestationSchemaVersionV1},
		}, nil
	case AnalyzerOSPackageExtraction:
		return []family{
			{kind: chain.VulnerabilityOSPackageFactKind, version: chain.VulnerabilityIntelligenceSchemaVersionV1},
			{kind: chain.VulnerabilityWarningFactKind, version: chain.VulnerabilityIntelligenceSchemaVersionV1},
		}, nil
	case AnalyzerGoReachability:
		return []family{
			{kind: chain.VulnerabilityGoModuleEvidenceFactKind, version: chain.VulnerabilityIntelligenceSchemaVersionV1},
			{kind: chain.VulnerabilityGoCallReachabilityFactKind, version: chain.VulnerabilityIntelligenceSchemaVersionV1},
			{kind: chain.VulnerabilityWarningFactKind, version: chain.VulnerabilityIntelligenceSchemaVersionV1},
			{kind: facts.ScannerWorkerWarningFactKind, version: facts.ScannerWorkerSchemaVersionV1},
		}, nil
	default:
		return nil, fmt.Errorf("no component manifest for analyzer %q", kind)
	}
}

// componentID returns the component identity for one analyzer.
func componentID(kind AnalyzerKind) (string, error) {
	switch kind {
	case AnalyzerImageUnpacking:
		return IDImage, nil
	case AnalyzerSBOMGeneration:
		return IDSBOM, nil
	case AnalyzerOSPackageExtraction:
		return IDOSRuntime, nil
	case AnalyzerGoReachability:
		return IDGoReachability, nil
	default:
		return "", fmt.Errorf("no component identity for analyzer %q", kind)
	}
}

// ManifestFor returns the v1alpha3 process-adapter manifest for one scanner
// analyzer. Reducer-lane analyzers are rejected: the binaries only execute
// the scanner lane. An analyzer whose image has no published digest pin fails
// closed, so an unpinned artifact is never minted.
func ManifestFor(kind AnalyzerKind) (component.Manifest, error) {
	manifest, err := unpinnedManifest(kind)
	if err != nil {
		return component.Manifest{}, err
	}
	id := manifest.Metadata.ID
	digest, ok := artifactDigests[id]
	if !ok {
		return component.Manifest{}, fmt.Errorf("no published image digest pinned for scanner component %q", id)
	}
	manifest.Spec.Artifacts = []component.Artifact{{
		Platform: "linux/arm64",
		// Pinned to the published image digest from artifactDigests; unknown
		// ids fail closed above.
		Image: "ghcr.io/eshu-hq/scanner-" + strings.TrimPrefix(id, "eshu.scanner.") + "@sha256:" + digest,
	}}
	return manifest, nil
}

// unpinnedManifest builds everything in a scanner manifest except its pinned
// artifact. Only ManifestFor and RequiredGrantsFor may use it: the grant set
// does not depend on the image, but an admitted manifest always does.
func unpinnedManifest(kind AnalyzerKind) (component.Manifest, error) {
	lane, ok := AnalyzerLane(kind)
	if !ok {
		return component.Manifest{}, fmt.Errorf("unknown analyzer %q", kind)
	}
	if lane != LaneScannerWorker {
		return component.Manifest{}, fmt.Errorf("analyzer %q belongs to %q, not a component lane", kind, lane)
	}
	id, err := componentID(kind)
	if err != nil {
		return component.Manifest{}, err
	}
	kinds, err := emittedKinds(kind)
	if err != nil {
		return component.Manifest{}, err
	}
	families := make([]component.FactFamily, 0, len(kinds))
	for _, family := range kinds {
		families = append(families, component.FactFamily{
			Kind:             family.kind,
			SchemaVersions:   []string{family.version},
			SourceConfidence: []string{"reported"},
		})
	}
	return component.Manifest{
		APIVersion: "eshu.dev/v1alpha1",
		Kind:       "ComponentPackage",
		Metadata: component.Metadata{
			ID:        id,
			Name:      fmt.Sprintf("Scanner %s component", kind),
			Publisher: "eshu-hq",
			Version:   Version,
		},
		Spec: component.Spec{
			CompatibleCore: ">=0.0.5 <0.2.0",
			ComponentType:  component.ComponentTypeCollector,
			CollectorKinds: []string{"scanner_worker"},
			Runtime: component.RuntimeContract{
				SDKProtocol: CollectorSDKProtocolV1Alpha3,
				Adapter:     component.RuntimeAdapterProcess,
			},
			EmittedFacts: families,
			ConsumerContracts: component.ConsumerContracts{
				Reducer: component.ReducerContract{Phases: []string{"source_evidence_only:no_graph_truth"}},
			},
			Telemetry: component.Telemetry{MetricsPrefix: "eshu_component_scanner_" +
				strings.ReplaceAll(strings.TrimPrefix(id, "eshu.scanner."), "-", "_")},
		},
	}, nil
}

// RequiredGrantsFor returns the producer grants one scanner analyzer needs,
// from its declared fact families alone. It works before the analyzer's image
// is published, so `eshu component grant` and fixtures can name the set; the
// component stays unadmitted until ManifestFor has a pin for it.
func RequiredGrantsFor(kind AnalyzerKind) ([]component.ProducerGrant, error) {
	manifest, err := unpinnedManifest(kind)
	if err != nil {
		return nil, err
	}
	return RequiredGrants(manifest), nil
}

// RequiredGrants returns the live producer grants one manifest needs: one
// grant per declared fact family, pinned to the manifest id and version.
// Production activations issue these through `eshu component grant`, which
// assigns the bounded lifetime activation policy chooses (there are no
// non-expiring grants, and expired grants deny admission fail-closed); the
// constructor defines the required SET the host admission enforces, with a
// far-future expiry so fixtures stay live. Never mint production grants
// from this constructor output: set lifetimes and renew through the
// activation grant flow.
func RequiredGrants(manifest component.Manifest) []component.ProducerGrant {
	grants := make([]component.ProducerGrant, 0, len(manifest.Spec.EmittedFacts))
	for _, family := range manifest.Spec.EmittedFacts {
		grants = append(grants, component.ProducerGrant{
			ProducerID:     manifest.Metadata.ID,
			Version:        manifest.Metadata.Version,
			Kind:           family.Kind,
			SchemaVersions: append([]string(nil), family.SchemaVersions...),
			Scope:          "scanner_worker",
			ExpiresAt:      time.Date(2030, time.January, 1, 0, 0, 0, 0, time.UTC),
		})
	}
	return grants
}

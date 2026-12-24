// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"strings"
	"testing"
)

// TestScannerWorkerRunsFromSatelliteNotInTreeBinaries proves the scanner
// worker no longer ships as an in-tree binary: its execution sources were
// removed from eshu in #9741 (the port into eshu-hq/eshu-scanner-worker is in
// progress, #8878 box 10), so no in-tree Dockerfile build, installer line, cmd entry, or core runtime row
// may remain. The coordinator still plans scanner_worker claims and the
// component-extension worker still hosts the satellite-seeded components.
func TestScannerWorkerRunsFromSatelliteNotInTreeBinaries(t *testing.T) {
	t.Parallel()

	for file, forbidden := range map[string]string{
		"Dockerfile":                        "./cmd/scanner-worker",
		"scripts/install-local-binaries.sh": "./cmd/scanner-worker",
		"go/cmd/README.md":                  "`eshu-scanner-worker`",
	} {
		content := readRepositoryFile(t, "../../..", file)
		if strings.Contains(content, forbidden) {
			t.Fatalf("%s still references in-tree %q, want satellite-only execution", file, forbidden)
		}
	}
	for _, binary := range []string{
		"eshu-scanner-component-image",
		"eshu-scanner-component-sbom",
		"eshu-scanner-component-osruntime",
	} {
		for _, file := range []string{"Dockerfile", "scripts/install-local-binaries.sh"} {
			content := readRepositoryFile(t, "../../..", file)
			if strings.Contains(content, binary) {
				t.Fatalf("%s still builds in-tree %q, want satellite-only execution", file, binary)
			}
		}
	}
	// The service-runtimes lockstep entry stays read: the runtime table
	// still carries the scanner worker as a satellite runtime.
	runtimes := readRepositoryFile(t, "../../..", "docs/public/deployment/service-runtimes.md")
	if !strings.Contains(runtimes, "Scanner Worker (satellite)") {
		t.Fatal("service-runtimes.md lost the Scanner Worker (satellite) row")
	}
}

func TestDockerfileCopiesCollectorSDKBeforeModuleDownload(t *testing.T) {
	t.Parallel()

	content := readRepositoryFile(t, "../../..", "Dockerfile")
	sdkCopy := strings.Index(content, "COPY sdk/go/collector/go.mod ./sdk/go/collector/")
	sdkSourceCopy := strings.Index(content, "COPY sdk/go/collector/ ./sdk/go/collector/")
	download := strings.Index(content, "go mod download")
	build := strings.Index(content, "xx-go build")
	if sdkCopy < 0 {
		t.Fatal("Dockerfile does not copy sdk/go/collector/go.mod before module download")
	}
	if sdkSourceCopy < 0 {
		t.Fatal("Dockerfile does not copy sdk/go/collector source before building binaries")
	}
	if download < 0 {
		t.Fatal("Dockerfile does not run go mod download")
	}
	if build < 0 {
		t.Fatal("Dockerfile does not build Go binaries")
	}
	if sdkCopy > download {
		t.Fatalf("Dockerfile copies sdk/go/collector/go.mod after go mod download; sdk copy index=%d download index=%d", sdkCopy, download)
	}
	if sdkSourceCopy > build {
		t.Fatalf("Dockerfile copies sdk/go/collector source after building binaries; sdk copy index=%d build index=%d", sdkSourceCopy, build)
	}
}

// TestSBOMAttestationCollectorRunsFromSatelliteNotInTreeBinaries proves the
// SBOM attestation collector no longer ships as an in-tree binary: its
// emission path was removed in #10450 (the fleet scope is served by
// eshu-hq/eshu-collector-sbom-attestation), so no in-tree Dockerfile build,
// installer line, cmd entry, or framework env-var registration may remain.
// The coordinator still plans sbom attestation claims and the
// reducer/query surfaces still serve the fact kinds. The deploy-side chart
// template cleanup lives in the deploy repo and is not asserted here.
func TestSBOMAttestationCollectorRunsFromSatelliteNotInTreeBinaries(t *testing.T) {
	t.Parallel()

	for file, forbidden := range map[string]string{
		"Dockerfile":                                                   "./cmd/collector-sbom-attestation",
		"scripts/install-local-binaries.sh":                            "./cmd/collector-sbom-attestation",
		"go/cmd/README.md":                                             "`eshu-collector-sbom-attestation`",
		"go/internal/envregistry/entries_collectors.go":                `"collector-sbom-attestation"`,
		"go/internal/envregistry/pages.go":                             `"collector-sbom-attestation"`,
		"docs/public/reference/environment-collectors-supply-chain.md": "ESHU_SBOM_ATTESTATION_COLLECTOR_INSTANCE_ID",
	} {
		content := readRepositoryFile(t, "../../..", file)
		if strings.Contains(content, forbidden) {
			t.Fatalf("%s still references in-tree %q, want satellite-only execution", file, forbidden)
		}
	}
	for _, binary := range []string{
		"eshu-collector-sbom-shadow",
	} {
		for _, file := range []string{"Dockerfile", "scripts/install-local-binaries.sh"} {
			content := readRepositoryFile(t, "../../..", file)
			if strings.Contains(content, binary) {
				t.Fatalf("%s still builds in-tree %q, want satellite-only execution", file, binary)
			}
		}
	}
	// The service-runtimes lockstep entry stays read: the runtime table
	// still carries SBOM attestation as a satellite runtime.
	runtimes := readRepositoryFile(t, "../../..", "docs/public/deployment/service-runtimes-collectors.md")
	if !strings.Contains(runtimes, "SBOM Attestation Collector (satellite)") {
		t.Fatal("service-runtimes-collectors.md lost the SBOM Attestation Collector (satellite) row")
	}
}

func TestPagerDutyCollectorIsSatelliteOwned(t *testing.T) {
	t.Parallel()

	// #10619: the in-tree command, source package, and image build are gone
	// after the satellite cutover (#8863). Nothing in-tree may build, name,
	// or document the monolith binary. The deploy-chart half is pinned
	// through the satellite activation fixture: the grant-kinds boundary
	// test carries the pagerduty satellite activation, and it must keep
	// naming the satellite component (never the monolith binary). The base
	// chart template still names the retired monolith command, so no
	// absence assertion runs against the pinned deploy checkout here.
	for _, binary := range []string{
		"eshu-collector-pagerduty",
	} {
		for _, file := range []string{"Dockerfile", "scripts/install-local-binaries.sh", "go/cmd/README.md"} {
			content := readRepositoryFile(t, "../../..", file)
			if strings.Contains(content, binary) {
				t.Fatalf("%s still references in-tree %q, want satellite-only execution", file, binary)
			}
		}
	}
	if !strings.Contains(pagerDutyActivationValues, "componentId: dev.example.collector.pagerduty") {
		t.Fatal("satellite activation fixture lost the pagerduty satellite component")
	}
	if !strings.Contains(pagerDutyActivationValues, activationPagerDutyDigest) {
		t.Fatal("satellite activation fixture lost the pagerduty satellite digest pin")
	}
	if strings.Contains(pagerDutyActivationValues, "eshu-collector-pagerduty") {
		t.Fatal("satellite activation fixture names the retired monolith binary, want satellite-only execution")
	}
	// The service-runtimes lockstep entry stays read: the runtime table
	// still carries PagerDuty as a satellite runtime.
	runtimes := readRepositoryFile(t, "../../..", "docs/public/deployment/service-runtimes-collectors.md")
	if !strings.Contains(runtimes, "PagerDuty Collector (satellite)") {
		t.Fatal("service-runtimes-collectors.md lost the PagerDuty Collector (satellite) row")
	}
}

func TestObservabilityCollectorsAreSatelliteOwned(t *testing.T) {
	t.Parallel()

	// #10619: the in-tree Grafana and Prometheus-Mimir commands, source
	// packages, and image builds are gone after the satellite cutovers (#8857
	// grafana, #8864 prometheus-mimir). Nothing in-tree may build, name, or
	// document the monolith binaries. The deploy-chart half is pinned through
	// the satellite activations owned by the cutover lanes, so no absence
	// assertion runs against the pinned deploy checkout here (same posture as
	// the PagerDuty satellite-owned test above).
	for _, binary := range []string{
		"eshu-collector-grafana",
		"eshu-collector-prometheus-mimir",
	} {
		for _, file := range []string{"Dockerfile", "scripts/install-local-binaries.sh", "go/cmd/README.md"} {
			content := readRepositoryFile(t, "../../..", file)
			if strings.Contains(content, binary) {
				t.Fatalf("%s still references in-tree %q, want satellite-only execution", file, binary)
			}
		}
	}
	// The service-runtimes lockstep entries stay read: the runtime table
	// still carries both collectors as satellite runtimes.
	runtimes := readRepositoryFile(t, "../../..", "docs/public/deployment/service-runtimes-collectors.md")
	for _, row := range []string{"Grafana Collector (satellite)", "Prometheus/Mimir Collector (satellite)"} {
		if !strings.Contains(runtimes, row) {
			t.Fatalf("service-runtimes-collectors.md lost the %q row", row)
		}
	}
	// The environment reference still documents both collectors' target
	// shapes as satellite-operated.
	envCollectors := readRepositoryFile(t, "../../..", "docs/public/reference/environment-collectors.md")
	const wantSatelliteNote = "Grafana and Prometheus/Mimir now collect from their extracted satellites"
	if !strings.Contains(envCollectors, wantSatelliteNote) {
		t.Fatalf("environment-collectors.md lost the %q satellite note", wantSatelliteNote)
	}
}

func TestCICDRunCollectorIsSatelliteOwned(t *testing.T) {
	t.Parallel()

	// #13257: the in-tree CI/CD run command, source package, and image build
	// are gone after completing satellite extraction to
	// eshu-hq/eshu-collector-cicd-run (hosted through
	// eshu-collector-component-extension). Nothing in-tree may build, name, or
	// register the retired monolith binary.
	for file, forbidden := range map[string]string{
		"Dockerfile":                                    "./cmd/collector-cicd-run",
		"scripts/install-local-binaries.sh":             "./cmd/collector-cicd-run",
		"go/cmd/README.md":                              "`eshu-collector-cicd-run`",
		"go/internal/envregistry/entries_collectors.go": `"collector-cicd-run"`,
		"go/internal/envregistry/pages.go":              `"collector-cicd-run"`,
	} {
		content := readRepositoryFile(t, "../../..", file)
		if strings.Contains(content, forbidden) {
			t.Fatalf("%s still references in-tree %q, want satellite-only execution", file, forbidden)
		}
	}
	runtimes := readRepositoryFile(t, "../../..", "docs/public/deployment/service-runtimes-collectors.md")
	if !strings.Contains(runtimes, "CI/CD Run Collector (satellite)") {
		t.Fatal("service-runtimes-collectors.md lost the CI/CD Run Collector (satellite) row")
	}
	envCollectors := readRepositoryFile(t, "../../..", "docs/public/reference/environment-collectors-supply-chain.md")
	const wantSatelliteNote = "eshu-hq/eshu-collector-cicd-run"
	if !strings.Contains(envCollectors, wantSatelliteNote) {
		t.Fatalf("environment-collectors-supply-chain.md lost the %q satellite note", wantSatelliteNote)
	}
}

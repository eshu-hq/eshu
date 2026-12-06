// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package compparity

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/eshu-hq/eshu/go/internal/capabilitycatalog"
	"github.com/eshu-hq/eshu/go/internal/cli/evidpacket"
	"github.com/eshu-hq/eshu/go/internal/cli/firstrun"
	"github.com/eshu-hq/eshu/go/internal/cli/opdigest"
	"github.com/eshu-hq/eshu/go/internal/packetdogfood"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
)

// exerciseFirstRunReportArtifact renders the first-run evidence artifact from
// a fixed in-memory result and checks the rendered JSON still carries the
// command field, proving internal/cli/firstrun's evidence path stays wired.
//
// It builds no runtime and contacts nothing: firstrun.NewResult through
// firstrun.RenderEvidenceArtifact are pure value transforms.
func exerciseFirstRunReportArtifact() error {
	result := firstrun.NewResult("http://localhost:8080")
	result.RuntimeShape = firstrun.ShapeExistingAPI
	result.RepoIndexed = "demo/repo"
	result.RepoTarget = "demo/repo"
	result.Readiness = "complete"
	result.QueryAnswered = true
	result.QuerySummary = "bounded query returned one repository"
	result.Truth = map[string]any{"freshness": "current", "completeness": "complete"}
	report := firstrun.BuildEvidence(result, nil)
	raw, err := firstrun.RenderEvidenceArtifact(report, firstrun.EvidenceFormatJSON)
	if err != nil {
		return err
	}
	if !bytes.Contains(raw, []byte(`"command": "first-run-evidence"`)) {
		return fmt.Errorf("first-run evidence artifact missing command field")
	}
	return nil
}

// exerciseOperatorDigestArtifact proves the operator digest and artifact
// paths in internal/cli/opdigest stay wired end to end.
func exerciseOperatorDigestArtifact() error {
	options, err := opdigest.OptionsFromFlags("repo:demo/service", opdigest.DefaultProfile, 2)
	if err != nil {
		return err
	}
	_, err = opdigest.BuildArtifact(opdigest.BuildDigest(options))
	return err
}

// exerciseInvestigationEvidencePacketArtifact renders the fixture supply-chain
// packet and checks it is a supported, complete v2 packet.
func exerciseInvestigationEvidencePacketArtifact() error {
	pkt, err := supportedSupplyChainPacket()
	if err != nil {
		return err
	}
	raw, err := packet.RenderInvestigationPacket(pkt, packet.InvestigationPacketFormatJSON)
	if err != nil {
		return err
	}
	if !pkt.Answer.Supported || pkt.Answer.Partial {
		return fmt.Errorf("investigation packet exercise did not produce a supported complete packet")
	}
	if !bytes.Contains(raw, []byte(`investigation_evidence_packet.v2`)) {
		return fmt.Errorf("investigation packet artifact missing schema marker")
	}
	return nil
}

// supportedSupplyChainPacket builds the fixed supply-chain explanation used
// by the investigation exercise: a fully supported finding with source-fact,
// reducer, and graph evidence layers. TestSupportedSupplyChainPacketIsSupportedComplete
// pins that the fixture stays supported and complete — if it drifts to
// partial, the exercise proves nothing. That test is in this package, so it
// reaches this function without the identifier being exported.
func supportedSupplyChainPacket() (packet.InvestigationEvidencePacket, error) {
	directDependency := true
	result := packet.ExplanationResult{
		Outcome: "finding_explained",
		Input: packet.ExplanationFilter{
			AdvisoryID:   "GHSA-aaaa-bbbb-cccc",
			PackageID:    "pkg:golang/example.com/vuln",
			RepositoryID: "repo-1",
		},
		Finding: &packet.FindingResult{
			FindingID:        "finding-1",
			AdvisoryID:       "GHSA-aaaa-bbbb-cccc",
			PackageID:        "pkg:golang/example.com/vuln",
			PackageName:      "example.com/vuln",
			Status:           "affected",
			WorkloadIDs:      []string{"workload:checkout"},
			ServiceIDs:       []string{"service:checkout"},
			EvidenceFactIDs:  []string{"fact-advisory", "fact-sbom"},
			DirectDependency: &directDependency,
		},
		Anchors: packet.ExplanationAnchors{
			RepositoryID:  "repo-1",
			ImageDigests:  []string{"sha256:abc"},
			Workloads:     []string{"workload:checkout"},
			Services:      []string{"service:checkout"},
			SBOMDocuments: []string{"sbom:checkout"},
		},
		Path: []packet.PathHop{
			{Hop: "advisory", Status: "present", EvidenceFactIDs: []string{"fact-advisory"}},
			{Hop: "sbom", Status: "present", EvidenceFactIDs: []string{"fact-sbom"}},
			{Hop: "image", Status: "present"},
			{Hop: "workload", Status: "present"},
			{Hop: "service", Status: "present"},
		},
		Evidence: []packet.EvidenceFactSummary{
			{FactID: "fact-advisory", FactKind: "vulnerability_advisory", SourceSystem: "osv", ObservedAt: "2026-06-18T00:00:00Z"},
			{FactID: "fact-sbom", FactKind: "sbom_component", SourceSystem: "sbom_document", ObservedAt: "2026-06-18T00:00:00Z"},
		},
		Readiness: packet.ReadinessEnvelope{State: packet.ReadinessStateReadyWithFindings},
		Freshness: packet.ExplanationFreshness{
			State:             "fresh",
			LatestObservedAt:  "2026-06-18T00:00:00Z",
			EvidenceFactCount: 2,
		},
	}
	truth := &querycontract.TruthEnvelope{
		Level:      querycontract.TruthLevelExact,
		Capability: "supply_chain.impact_explain",
		Profile:    querycontract.ProfileLocalAuthoritative,
		Basis:      querycontract.TruthBasisAuthoritativeGraph,
		Backend:    querycontract.GraphBackendNornicDB,
		Freshness:  querycontract.TruthFreshness{State: querycontract.FreshnessFresh},
	}
	return packet.BuildSupplyChainImpactPacket(result, truth, nil)
}

// exerciseEvidencePacketDogfoodFixture scores the committed dogfood benchmark
// fixture under repoRoot and fails when the fixture is missing or no longer
// passes.
func exerciseEvidencePacketDogfoodFixture(repoRoot string) error {
	raw, err := os.ReadFile(filepath.Join(repoRoot, "go/internal/packetdogfood/testdata/fixture_benchmark.json")) // #nosec G304 -- path suffix is a fixed literal; repoRoot is the operator-supplied repo root, not an HTTP request param //nolint:gosec // fixed suffix under operator-supplied repoRoot
	if err != nil {
		return fmt.Errorf("read dogfood fixture: %w", err)
	}
	benchmark, err := packetdogfood.ParseBenchmark(raw)
	if err != nil {
		return err
	}
	verdict := packetdogfood.Score(benchmark)
	if !verdict.Pass {
		return fmt.Errorf("dogfood fixture failed: %s", evidpacket.FailureSummary(verdict))
	}
	return nil
}

// exerciseCapabilityCatalogArtifacts loads the embedded capability catalog and
// surface inventory and proves both are non-empty and JSON-renderable.
func exerciseCapabilityCatalogArtifacts() error {
	catalog, err := capabilitycatalog.Load()
	if err != nil {
		return err
	}
	if len(catalog.Entries) == 0 {
		return fmt.Errorf("capability catalog is empty")
	}
	inventory, err := capabilitycatalog.LoadSurfaceInventory()
	if err != nil {
		return err
	}
	if len(inventory.Surfaces) == 0 {
		return fmt.Errorf("surface inventory is empty")
	}
	if _, err := json.Marshal(catalog); err != nil {
		return fmt.Errorf("marshal capability catalog: %w", err)
	}
	return nil
}

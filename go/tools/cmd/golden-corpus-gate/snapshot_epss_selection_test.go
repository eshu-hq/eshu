// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	chain "github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
)

func TestGoldenSnapshotPinsSelectedEPSSObservation(t *testing.T) {
	t.Parallel()
	snapshot, err := LoadSnapshot(goldenSnapshotPath())
	if err != nil {
		t.Fatal(err)
	}
	committed := snapshot.QueryShapes.MCP["list_supply_chain_impact_findings"]
	if committed.Arguments["cve_id"] != "CVE-2026-00010" || committed.MinimumResults != 1 || committed.MaximumResults != 1 {
		t.Fatalf("EPSS finding shape is not bound to the one CVE finding: %+v", committed)
	}
	want := map[string]any{
		"findings[].provenance.selected_epss_score_date": "2026-06-24",
		"findings[].epss_probability":                    "0.87345",
		// Served value: the reducer floors the selected percentile to 0.01
		// (#11598 Option C, applyRiskSignals), so raw 0.99012 is served as 0.99.
		"findings[].epss_percentile": "0.99",
	}
	for path, value := range want {
		if got := committed.RequiredJSONValues[path]; got != value {
			t.Errorf("committed EPSS pin %q = %#v, want %#v", path, got, value)
		}
	}
	shape := QueryShape{
		RequiredResponseFields: []string{"findings"},
		ResultsField:           "findings",
		MinimumResults:         1,
		MaximumResults:         1,
		RequiredJSONValues:     want,
	}
	for _, tc := range []struct {
		name   string
		body   string
		wantOK bool
	}{
		{"selected observation", `{"findings":[{"epss_probability":"0.87345","epss_percentile":"0.99","provenance":{"selected_epss_score_date":"2026-06-24"}}]}`, true},
		{"older observation", `{"findings":[{"epss_probability":"0.12","epss_percentile":"0.32","provenance":{"selected_epss_score_date":"2026-06-23"}}]}`, false},
		{"wrong date, same score", `{"findings":[{"epss_probability":"0.87345","epss_percentile":"0.99","provenance":{"selected_epss_score_date":"2026-06-23"}}]}`, false},
		{"missing date", `{"findings":[{"epss_probability":"0.87345","epss_percentile":"0.99"}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			finding := EvaluateQueryShape("list_supply_chain_impact_findings", shape, []byte(tc.body))
			if finding.OK != tc.wantOK {
				t.Fatalf("query shape OK = %t, want %t: %s", finding.OK, tc.wantOK, finding.Detail)
			}
		})
	}
}

// TestGoldenSnapshotEPSSPercentileIsQuantizedServedValue pins the #11726
// contract: the snapshot carries the served, 0.01-floored percentile produced
// by the reducer from raw source percentile 0.99012.
func TestGoldenSnapshotEPSSPercentileIsQuantizedServedValue(t *testing.T) {
	t.Parallel()
	snapshot, err := LoadSnapshot(goldenSnapshotPath())
	if err != nil {
		t.Fatal(err)
	}
	shape := snapshot.QueryShapes.MCP["list_supply_chain_impact_findings"]
	if got := shape.RequiredJSONValues["findings[].epss_percentile"]; got == "0.99012" {
		t.Fatalf("snapshot pins raw EPSS percentile %v; the read model serves the 0.01-floored value (#11598)", got)
	}

	const scopeID = "vulnerability_intelligence:supply-chain-demo:debian-image"
	findings := core.BuildSupplyChainImpactFindings([]facts.Envelope{
		{
			FactID:   "cve-00010",
			ScopeID:  scopeID,
			FactKind: chain.VulnerabilityCVEFactKind,
			Payload: map[string]any{
				"cve_id":         "CVE-2026-00010",
				"advisory_id":    "DSA-2026-00010",
				"source":         "debian",
				"cvss_score":     7.5,
				"severity_label": "HIGH",
			},
		},
		{
			FactID:   "affected-00010",
			ScopeID:  scopeID,
			FactKind: chain.VulnerabilityAffectedPackageFactKind,
			Payload: map[string]any{
				"cve_id":            "CVE-2026-00010",
				"advisory_id":       "DSA-2026-00010",
				"source":            "debian",
				"package_id":        "pkg:deb/debian/openssl",
				"purl":              "pkg:deb/debian/openssl?arch=amd64&distro=debian-12",
				"ecosystem":         "deb",
				"package_name":      "openssl",
				"affected_versions": []any{"3.0.11-1~deb12u2"},
				"fixed_versions":    []any{"3.0.11-1~deb12u3"},
			},
		},
		{
			FactID:   "os-00010",
			ScopeID:  scopeID,
			FactKind: chain.VulnerabilityOSPackageFactKind,
			Payload: map[string]any{
				"distro":                 "debian",
				"distro_version":         "12",
				"package_manager":        "dpkg",
				"name":                   "openssl",
				"arch":                   "amd64",
				"repository_class":       "vendor",
				"vendor_advisory_source": "debian",
				"installed_version_raw":  "3.0.11-1~deb12u2",
				"purl":                   "pkg:deb/debian/openssl@3.0.11-1~deb12u2?arch=amd64&distro=debian-12",
			},
		},
		{
			FactID:   "epss-00010",
			ScopeID:  scopeID,
			FactKind: chain.VulnerabilityEPSSScoreFactKind,
			Payload: map[string]any{
				"cve_id":      "CVE-2026-00010",
				"probability": "0.87345",
				"percentile":  "0.99012",
				"score_date":  "2026-06-24",
			},
		},
	})
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want 1", len(findings))
	}
	if got := shape.RequiredJSONValues["findings[].epss_percentile"]; got != findings[0].EPSSPercentile {
		t.Fatalf("snapshot epss_percentile = %v, want reducer served value %q", got, findings[0].EPSSPercentile)
	}
}

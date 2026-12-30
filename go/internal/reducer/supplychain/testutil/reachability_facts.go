// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	factloadcontract "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
)

// ContainsString reports whether haystack contains needle.
func ContainsString(haystack []string, needle string) bool {
	for _, value := range haystack {
		if value == needle {
			return true
		}
	}
	return false
}

// GoAffectedPackageEnvelope builds the Go OSV affected-package envelope for one module.
func GoAffectedPackageEnvelope(t *testing.T, osvID, modulePath string) facts.Envelope {
	t.Helper()
	return GoAffectedPackageEnvelopeWithRange(t, osvID, modulePath, nil, nil)
}

// GoModuleEvidenceEnvelope builds a vulnerability.go_module_evidence fixture.
// line_number is a JSON number (5, not "5"): the real collector
// (vulnerabilityintelligence.GoModuleRequirement.LineNumber, an int) always
// emits it as a number, so a string fixture value was never realistic
// collector output — it silently exercised a payload shape the typed decode
// seam now correctly rejects as a type mismatch on that field.
func GoModuleEvidenceEnvelope(
	t *testing.T,
	repoID, relativePath, modulePath, requiredVersion string,
	indirect bool,
	replacementPath, replacementVersion string,
) facts.Envelope {
	t.Helper()
	return facts.Envelope{
		FactID:        facts.StableID(chain.VulnerabilityGoModuleEvidenceFactKind, map[string]any{"repo": repoID, "module": modulePath, "version": requiredVersion}),
		FactKind:      chain.VulnerabilityGoModuleEvidenceFactKind,
		SchemaVersion: chain.VulnerabilityIntelligenceSchemaVersionV1,
		Payload: map[string]any{
			"repository_id":       repoID,
			"relative_path":       relativePath,
			"module_path":         modulePath,
			"required_version":    requiredVersion,
			"indirect":            indirect,
			"replacement_path":    replacementPath,
			"replacement_version": replacementVersion,
			"ecosystem":           "go-module",
			"package_id":          "go-module/proxy.golang.org/" + modulePath,
			"package_name":        modulePath,
			"line_number":         5,
		},
	}
}

// GoReachabilityEnvelope builds a Go call-graph reachability evidence envelope.
func GoReachabilityEnvelope(
	t *testing.T,
	repoID, osvID, modulePath, moduleVersion, packagePath, symbol, level string,
) facts.Envelope {
	t.Helper()
	trace := []map[string]string{}
	frame := map[string]string{
		"module":  modulePath,
		"version": moduleVersion,
	}
	if packagePath != "" {
		frame["package"] = packagePath
	}
	if symbol != "" {
		frame["function"] = symbol
	}
	trace = append(trace, frame)
	return facts.Envelope{
		FactID:        facts.StableID(chain.VulnerabilityGoCallReachabilityFactKind, map[string]any{"osv": osvID, "module": modulePath, "package": packagePath}),
		FactKind:      chain.VulnerabilityGoCallReachabilityFactKind,
		SchemaVersion: chain.VulnerabilityIntelligenceSchemaVersionV1,
		Payload: map[string]any{
			"repository_id":      repoID,
			"osv_id":             osvID,
			"deepest_module":     modulePath,
			"deepest_package":    packagePath,
			"deepest_symbol":     symbol,
			"reachability_level": level,
			"trace":              trace,
		},
	}
}

// GovulncheckConfig mirrors the govulncheck stream's config message for fixture decoding.
type GovulncheckConfig struct {
	ScannerVersion string `json:"scanner_version"`
	DBLastModified string `json:"db_last_modified"`
	GoVersion      string `json:"go_version"`
	ScanLevel      string `json:"scan_level"`
	ScanMode       string `json:"scan_mode"`
}

// GovulncheckFinding mirrors one govulncheck stream finding for fixture decoding.
type GovulncheckFinding struct {
	OSV          string            `json:"osv"`
	FixedVersion string            `json:"fixed_version"`
	Trace        []GovulncheckPath `json:"trace"`
}

// GovulncheckPath mirrors one upstream golang/vuln Frame. Position is an
// object upstream, not a string.
type GovulncheckPath struct {
	Module   string `json:"module"`
	Version  string `json:"version"`
	Package  string `json:"package"`
	Function string `json:"function"`
	Receiver string `json:"receiver"`
	Position *struct {
		Filename string `json:"filename"`
		Offset   int    `json:"offset"`
		Line     int    `json:"line"`
		Column   int    `json:"column"`
	} `json:"position"`
}

// GovulncheckStreamFixture is a recorded govulncheck run: config plus the
// finding messages, in stream order.
type GovulncheckStreamFixture struct {
	Config   GovulncheckConfig
	Findings []GovulncheckFinding
}

// JSTSPackageAPIFileFact builds a JS/TS package API-surface file fact for reachability fixtures.
func JSTSPackageAPIFileFact(
	factID string,
	repositoryID string,
	relativePath string,
	language string,
	imports []map[string]any,
	calls []map[string]any,
	scipCalls []map[string]any,
) facts.Envelope {
	payload := map[string]any{
		"repo_id":       repositoryID,
		"relative_path": relativePath,
		"parsed_file_data": map[string]any{
			"language":            language,
			"imports":             imports,
			"function_calls":      calls,
			"function_calls_scip": scipCalls,
		},
	}
	return facts.Envelope{
		FactID:   factID,
		FactKind: factloadcontract.FactKindFile,
		ScopeID:  repositoryID,
		Payload:  payload,
	}
}

// LoadGovulncheckStream decodes a recorded govulncheck JSON stream, keeping
// the config and finding messages and ignoring osv, SBOM, and progress.
func LoadGovulncheckStream(t *testing.T, name string) GovulncheckStreamFixture {
	t.Helper()
	raw, err := os.ReadFile(coreTestdataPath("govulncheck", name))
	if err != nil {
		t.Fatalf("read govulncheck fixture %s: %v", name, err)
	}
	var out GovulncheckStreamFixture
	decoder := json.NewDecoder(bytes.NewReader(raw))
	for {
		var message struct {
			Config  *GovulncheckConfig  `json:"config"`
			Finding *GovulncheckFinding `json:"finding"`
		}
		if err := decoder.Decode(&message); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatalf("decode govulncheck fixture %s: %v", name, err)
		}
		if message.Config != nil {
			out.Config = *message.Config
		}
		if message.Finding != nil {
			out.Findings = append(out.Findings, *message.Finding)
		}
	}
	return out
}

// RealShapeImpactEnvelopes builds the full fact set the supply-chain impact
// reducer needs for the recorded x/text advisories: advisory, affected range,
// manifest consumption, go.mod evidence, plus the supplied reachability facts.
func RealShapeImpactEnvelopes(t *testing.T, stream GovulncheckStreamFixture, reach []facts.Envelope) []facts.Envelope {
	t.Helper()
	packageID := "gomod://proxy.golang.org/" + RealShapeModule
	out := []facts.Envelope{
		PackageConsumptionFactWithRange("consume-xtext", packageID, RealShapeRepositoryID, RealShapeVersion),
		GoModuleEvidenceEnvelope(t, RealShapeRepositoryID, "go.mod", RealShapeModule, RealShapeVersion, false, "", ""),
	}
	seen := map[string]bool{}
	for _, finding := range stream.Findings {
		if finding.Trace[0].Module != RealShapeModule || seen[finding.OSV] {
			continue
		}
		seen[finding.OSV] = true
		fixed := strings.TrimPrefix(finding.FixedVersion, "v")
		out = append(out,
			VulnerabilityCVEFact("cve-"+finding.OSV, finding.OSV, 7.5),
			VulnerabilityAffectedPackageGoRangeFact("affected-"+finding.OSV, finding.OSV, packageID, RealShapeModule, fixed),
		)
	}
	return append(out, reach...)
}

// RealShapeModule is the Go module path of the real-shape govulncheck fixture.
const RealShapeModule = "golang.org/x/text"

// RealShapeRepositoryID is the repository id of the real-shape govulncheck fixture.
const RealShapeRepositoryID = "repo://example/gvcexp"

// RealShapeVersion is the module version of the real-shape govulncheck fixture.
const RealShapeVersion = "v0.3.5"

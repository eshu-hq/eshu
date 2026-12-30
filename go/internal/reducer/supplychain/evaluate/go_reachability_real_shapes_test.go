// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	screach "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

// Tests in this file feed the reducer facts derived from RECORDED govulncheck
// output (testdata/govulncheck, see its README) instead of hand-written
// payloads, so a wrong reading of the real wire shape fails here. Issue
// eshu-hq/eshu#10028, epic #10002.
//
// Recorded module: golang.org/x/text v0.3.5 with main calling language.Parse.
//   GO-2021-0113  module + package + symbol finding  -> called
//   GO-2022-1059  module + package findings only     -> imported, not called
//   GO-2026-5970  module finding only                -> required, not imported
//   GO-2026-6629  module finding only                -> required, not imported

func realShapeFindings(t *testing.T, stream testutil.GovulncheckStreamFixture, reach []facts.Envelope) map[string]scfinding.SupplyChainImpactFinding {
	t.Helper()
	findings := evaluate.BuildSupplyChainImpactFindings(testutil.RealShapeImpactEnvelopes(t, stream, reach))
	return findingtest.SupplyChainImpactFindingsByCVE(findings)
}

func recordedSymbolScan(t *testing.T) (testutil.GovulncheckStreamFixture, []facts.Envelope) {
	t.Helper()
	stream := testutil.LoadGovulncheckStream(t, "xtext_v0_3_5_symbol_source.jsonl")
	if stream.Config.ScanLevel != "symbol" || stream.Config.ScanMode != "source" {
		t.Fatalf("fixture config = %+v, want symbol/source", stream.Config)
	}
	var xtext []testutil.GovulncheckFinding
	for _, finding := range stream.Findings {
		if finding.Trace[0].Module == testutil.RealShapeModule {
			xtext = append(xtext, finding)
		}
	}
	stream.Findings = xtext
	return stream, deriveGoCallReachabilityFacts(t, stream, testutil.RealShapeRepositoryID)
}

// TestRecordedSymbolFindingKeepsRealTraceAndReadsReachable pins the one
// finding of the recorded run that has a call path: GO-2021-0113 reaches
// language.Parse from main. Real govulncheck lists the vulnerable symbol
// first; the fact the emitter writes (and the reducer preserves) lists the
// entry point first and the vulnerable symbol last.
func TestRecordedSymbolFindingKeepsRealTraceAndReadsReachable(t *testing.T) {
	t.Parallel()
	stream, reach := recordedSymbolScan(t)

	got := realShapeFindings(t, stream, reach)["GO-2021-0113"]
	findingtest.WantReachability(t, got, scfinding.SupplyChainReachabilityReachable, string(screach.GoVulnReachabilitySymbolReachable))
	if got.Reachability.Confidence != "strong" {
		t.Fatalf("Confidence = %q, want strong for a symbol-level call path", got.Reachability.Confidence)
	}

	classified := screach.ClassifyGoVulnerabilityReachability(testutil.RealShapeImpactEnvelopes(t, stream, reach))
	var finding screach.GoVulnerabilityFinding
	for _, candidate := range classified {
		if candidate.OSVID == "GO-2021-0113" {
			finding = candidate
		}
	}
	if finding.Symbol != "Parse" || finding.PackagePath != "golang.org/x/text/language" {
		t.Fatalf("deepest = %q in %q, want Parse in golang.org/x/text/language", finding.Symbol, finding.PackagePath)
	}
	if len(finding.CallTrace) != 2 {
		t.Fatalf("CallTrace = %#v, want 2 frames", finding.CallTrace)
	}
	entry, vulnerable := finding.CallTrace[0], finding.CallTrace[1]
	if entry.Function != "main" || entry.Module != "example.com/gvcexp" || entry.Position != "main.go:10:28" {
		t.Fatalf("first frame = %#v, want the entry point main at main.go:10:28", entry)
	}
	if vulnerable.Function != "Parse" || vulnerable.Package != "golang.org/x/text/language" ||
		vulnerable.Version != testutil.RealShapeVersion || vulnerable.Position != "language/parse.go:33:6" {
		t.Fatalf("last frame = %#v, want the vulnerable symbol Parse at language/parse.go:33:6", vulnerable)
	}
}

// TestRecordedPackageLevelFindingReadsNotCalled covers GO-2022-1059: the
// symbol-level scan found the vulnerable package imported (package finding)
// but never called ParseAcceptLanguage. It must never read as reachable.
func TestRecordedPackageLevelFindingReadsNotCalled(t *testing.T) {
	t.Parallel()
	stream, reach := recordedSymbolScan(t)

	got := realShapeFindings(t, stream, reach)["GO-2022-1059"]
	findingtest.WantReachability(t, got, scfinding.SupplyChainReachabilityNotCalled, string(screach.GoVulnReachabilityNotCalled))
	if got.Reachability.State == scfinding.SupplyChainReachabilityReachable {
		t.Fatalf("import-only finding of a symbol-level scan read as reachable: %#v", got.Reachability)
	}
}

// TestRecordedModuleLevelFindingReadsNotCalled covers GO-2026-5970 and
// GO-2026-6629: the module is required but the code imports none of the
// vulnerable packages. A symbol-level scan that found nothing to call is
// not_called, not "module only" and not reachable.
func TestRecordedModuleLevelFindingReadsNotCalled(t *testing.T) {
	t.Parallel()
	stream, reach := recordedSymbolScan(t)

	findings := realShapeFindings(t, stream, reach)
	for _, osv := range []string{"GO-2026-5970", "GO-2026-6629"} {
		findingtest.WantReachability(t, findings[osv], scfinding.SupplyChainReachabilityNotCalled, string(screach.GoVulnReachabilityNotCalled))
	}
}

// TestEmitterRulesNeverEmitImportForSymbolLevelScan guards the derivation
// contract itself: no fact of a symbol-level scan may carry level import or
// module, because the reducer reads import as reachable (see
// TestReducerReadsImportLevelAsReachablePackageScanOnly).
func TestEmitterRulesNeverEmitImportForSymbolLevelScan(t *testing.T) {
	t.Parallel()
	_, reach := recordedSymbolScan(t)

	levels := map[string]string{}
	for _, envelope := range reach {
		levels[envelope.Payload["osv_id"].(string)] = envelope.Payload["reachability_level"].(string)
	}
	want := map[string]string{
		"GO-2021-0113": "symbol",
		"GO-2022-1059": "not_called",
		"GO-2026-5970": "not_called",
		"GO-2026-6629": "not_called",
	}
	for osv, level := range want {
		if levels[osv] != level {
			t.Fatalf("level[%s] = %q, want %q (all: %v)", osv, levels[osv], level, levels)
		}
	}
}

// TestDerivePackageGroupKeepsLexicographicMin pins the tie-break for an
// (osv, module) group that holds several package-level findings: govulncheck
// emits one package-level finding per imported vulnerable package
// (emitPackageFindings in golang.org/x/vuln v1.9.0, one Vuln per matching
// package from importedVulnPackages), so one advisory names several packages
// of the same module when each is imported but never called. The derived fact
// keeps the lexicographically smallest package. Findings are listed
// largest-first so a first-wins derivation would keep the wrong package.
func TestDerivePackageGroupKeepsLexicographicMin(t *testing.T) {
	t.Parallel()
	stream := testutil.GovulncheckStreamFixture{
		Config: testutil.GovulncheckConfig{
			ScannerVersion: "v1.9.0",
			DBLastModified: "2026-11-02T22:01:43Z",
			GoVersion:      "go1.26.6",
			ScanLevel:      "symbol",
			ScanMode:       "source",
		},
		Findings: []testutil.GovulncheckFinding{
			{
				OSV:          "GO-2099-0001",
				FixedVersion: "v0.4.0",
				Trace:        []testutil.GovulncheckPath{{Module: testutil.RealShapeModule, Version: testutil.RealShapeVersion, Package: testutil.RealShapeModule + "/message"}},
			},
			{
				OSV:          "GO-2099-0001",
				FixedVersion: "v0.4.0",
				Trace:        []testutil.GovulncheckPath{{Module: testutil.RealShapeModule, Version: testutil.RealShapeVersion, Package: testutil.RealShapeModule + "/language"}},
			},
		},
	}

	got := deriveGoCallReachabilityFacts(t, stream, testutil.RealShapeRepositoryID)
	if len(got) != 1 {
		t.Fatalf("derived %d facts, want 1 (one fact per (osv, module))", len(got))
	}
	payload := got[0].Payload
	if payload["deepest_package"] != testutil.RealShapeModule+"/language" {
		t.Fatalf("deepest_package = %q, want the lexicographic min %q", payload["deepest_package"], testutil.RealShapeModule+"/language")
	}
	if payload["reachability_level"] != "not_called" {
		t.Fatalf("reachability_level = %q, want not_called for a symbol-level scan with no call path", payload["reachability_level"])
	}
}

// TestReducerReadsImportLevelAsReachablePackageScanOnly pins the reducer's
// handling of level import: a PACKAGE-level scan (govulncheck -scan package)
// cannot see calls, so a vulnerable imported package is reported reachable
// with the missing symbol evidence named. That reading is only valid for a
// package-level scan; the symbol-level emitter never produces import.
func TestReducerReadsImportLevelAsReachablePackageScanOnly(t *testing.T) {
	t.Parallel()
	stream := testutil.LoadGovulncheckStream(t, "xtext_v0_3_5_package_source.jsonl")
	if stream.Config.ScanLevel != "package" {
		t.Fatalf("fixture scan_level = %q, want package", stream.Config.ScanLevel)
	}
	reach := deriveGoCallReachabilityFacts(t, stream, testutil.RealShapeRepositoryID)

	got := realShapeFindings(t, stream, reach)["GO-2022-1059"]
	findingtest.WantReachability(t, got, scfinding.SupplyChainReachabilityReachable, string(screach.GoVulnReachabilityPackageImportReachable))
	if !testutil.StringSliceContains(got.Reachability.MissingEvidence, "symbol-level call trace missing") {
		t.Fatalf("MissingEvidence = %#v, want the missing symbol trace named", got.Reachability.MissingEvidence)
	}
}

// TestNotCalledFactWithoutDeepestModuleIsDropped pins the join boundary: the
// reducer matches a reachability fact to its module row by deepest_module, so
// a not_called fact (which has no call trace) must still carry it. Without it
// the fact is never joined and the finding falls back to module_only, which
// reads unknown instead of not_called.
func TestNotCalledFactWithoutDeepestModuleIsDropped(t *testing.T) {
	t.Parallel()
	stream, reach := recordedSymbolScan(t)

	for _, envelope := range reach {
		if envelope.Payload["reachability_level"] != "not_called" {
			continue
		}
		if envelope.Payload["deepest_module"] != testutil.RealShapeModule {
			t.Fatalf("emitter rules left deepest_module off a not_called fact: %#v", envelope.Payload)
		}
		if _, hasTrace := envelope.Payload["trace"]; hasTrace {
			t.Fatalf("not_called fact carries a trace: %#v", envelope.Payload)
		}
	}

	stripped := make([]facts.Envelope, 0, len(reach))
	for _, envelope := range reach {
		payload := map[string]any{}
		for key, value := range envelope.Payload {
			payload[key] = value
		}
		delete(payload, "deepest_module")
		envelope.Payload = payload
		stripped = append(stripped, envelope)
	}
	findings := realShapeFindings(t, stream, stripped)
	for _, osv := range []string{"GO-2022-1059", "GO-2026-5970", "GO-2026-6629", "GO-2021-0113"} {
		got := findings[osv]
		findingtest.WantReachability(t, got, scfinding.SupplyChainReachabilityUnknown, string(screach.GoVulnReachabilityModuleOnly))
	}
}

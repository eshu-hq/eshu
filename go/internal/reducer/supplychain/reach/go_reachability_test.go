// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reach_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	screach "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/reach"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

func TestClassifyGoVulnerabilityReachabilityModuleOnly(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		testutil.GoModuleEvidenceEnvelope(t, "repo-1", "go.mod", "golang.org/x/text", "v0.3.7", false, "", ""),
		testutil.GoAffectedPackageEnvelope(t, "GO-2022-1059", "golang.org/x/text"),
	}
	findings := screach.ClassifyGoVulnerabilityReachability(envelopes)
	if got, want := len(findings), 1; got != want {
		t.Fatalf("findings = %d, want %d: %#v", got, want, findings)
	}
	finding := findings[0]
	if finding.Reachability != screach.GoVulnReachabilityModuleOnly {
		t.Fatalf("Reachability = %q, want module_only", finding.Reachability)
	}
	if finding.RequiredVersion != "v0.3.7" {
		t.Fatalf("RequiredVersion = %q", finding.RequiredVersion)
	}
	if !testutil.ContainsString(finding.MissingEvidence, "govulncheck call-graph evidence missing") {
		t.Fatalf("MissingEvidence = %#v, want govulncheck note", finding.MissingEvidence)
	}
	if !testutil.ContainsString(finding.MissingEvidence, "advisory affected-range evidence missing") {
		t.Fatalf("MissingEvidence = %#v, want range note", finding.MissingEvidence)
	}
}

func TestClassifyGoVulnerabilityReachabilityDropsSafeVersionAgainstFixedRange(t *testing.T) {
	t.Parallel()

	advisory := testutil.GoAffectedPackageEnvelopeWithRange(
		t, "GO-2022-1059", "golang.org/x/text",
		[]map[string]any{
			{
				"type": "SEMVER",
				"events": []map[string]any{
					{"introduced": "0.0.0"},
					{"fixed": "0.3.8"},
				},
			},
		},
		nil,
	)
	envelopes := []facts.Envelope{
		testutil.GoModuleEvidenceEnvelope(t, "repo-1", "go.mod", "golang.org/x/text", "v0.3.7", false, "golang.org/x/text", "v0.21.0"),
		advisory,
	}
	findings := screach.ClassifyGoVulnerabilityReachability(envelopes)
	if got, want := len(findings), 0; got != want {
		t.Fatalf("findings = %d, want %d (replacement v0.21.0 is past the fix): %#v", got, want, findings)
	}
}

func TestClassifyGoVulnerabilityReachabilityKeepsVulnerableVersionAgainstRange(t *testing.T) {
	t.Parallel()

	advisory := testutil.GoAffectedPackageEnvelopeWithRange(
		t, "GO-2022-1059", "golang.org/x/text",
		[]map[string]any{
			{
				"type": "SEMVER",
				"events": []map[string]any{
					{"introduced": "0.0.0"},
					{"fixed": "0.3.8"},
				},
			},
		},
		nil,
	)
	envelopes := []facts.Envelope{
		testutil.GoModuleEvidenceEnvelope(t, "repo-1", "go.mod", "golang.org/x/text", "v0.3.7", false, "", ""),
		advisory,
	}
	findings := screach.ClassifyGoVulnerabilityReachability(envelopes)
	if got, want := len(findings), 1; got != want {
		t.Fatalf("findings = %d, want %d", got, want)
	}
	if findings[0].Reachability != screach.GoVulnReachabilityModuleOnly {
		t.Fatalf("Reachability = %q, want module_only", findings[0].Reachability)
	}
	if testutil.ContainsString(findings[0].MissingEvidence, "advisory affected-range evidence missing") {
		t.Fatalf("range-applicable finding should not flag missing range evidence: %#v", findings[0].MissingEvidence)
	}
}

func TestClassifyGoVulnerabilityReachabilityDropsSafeVersionAgainstFixedVersionsOnly(t *testing.T) {
	t.Parallel()

	advisory := testutil.GoAffectedPackageEnvelopeWithRange(
		t, "GO-2024-3333", "example.com/safe",
		nil,
		[]string{"v1.2.5"},
	)
	envelopes := []facts.Envelope{
		testutil.GoModuleEvidenceEnvelope(t, "repo-1", "go.mod", "example.com/safe", "v1.2.5", false, "", ""),
		advisory,
	}
	findings := screach.ClassifyGoVulnerabilityReachability(envelopes)
	if got, want := len(findings), 0; got != want {
		t.Fatalf("findings = %d, want %d (observed v1.2.5 is the fixed version)", got, want)
	}
}

func TestClassifyGoVulnerabilityReachabilityImportReachable(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		testutil.GoModuleEvidenceEnvelope(t, "repo-1", "go.mod", "golang.org/x/text", "v0.3.7", false, "", ""),
		testutil.GoAffectedPackageEnvelope(t, "GO-2022-1059", "golang.org/x/text"),
		testutil.GoReachabilityEnvelope(t, "repo-1", "GO-2022-1059", "golang.org/x/text", "v0.3.7", "golang.org/x/text/language", "", "import"),
	}
	findings := screach.ClassifyGoVulnerabilityReachability(envelopes)
	if got, want := len(findings), 1; got != want {
		t.Fatalf("findings = %d, want %d", got, want)
	}
	if findings[0].Reachability != screach.GoVulnReachabilityPackageImportReachable {
		t.Fatalf("Reachability = %q, want package_import_reachable", findings[0].Reachability)
	}
	if findings[0].PackagePath != "golang.org/x/text/language" {
		t.Fatalf("PackagePath = %q", findings[0].PackagePath)
	}
	if findings[0].Symbol != "" {
		t.Fatalf("Symbol must be blank for import-only, got %q", findings[0].Symbol)
	}
}

func TestClassifyGoVulnerabilityReachabilitySymbolReachable(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		testutil.GoModuleEvidenceEnvelope(t, "repo-1", "go.mod", "example.com/vuln", "v1.2.3", false, "", ""),
		testutil.GoAffectedPackageEnvelope(t, "GO-2024-9999", "example.com/vuln"),
		testutil.GoReachabilityEnvelope(t, "repo-1", "GO-2024-9999", "example.com/vuln", "v1.2.3", "example.com/vuln/inner", "DangerousCall", "symbol"),
	}
	findings := screach.ClassifyGoVulnerabilityReachability(envelopes)
	if got, want := len(findings), 1; got != want {
		t.Fatalf("findings = %d, want %d", got, want)
	}
	if findings[0].Reachability != screach.GoVulnReachabilitySymbolReachable {
		t.Fatalf("Reachability = %q, want symbol_reachable", findings[0].Reachability)
	}
	if findings[0].Symbol != "DangerousCall" {
		t.Fatalf("Symbol = %q", findings[0].Symbol)
	}
	if len(findings[0].CallTrace) == 0 {
		t.Fatalf("CallTrace must be preserved")
	}
}

func TestClassifyGoVulnerabilityReachabilityDoesNotCrossApplyModuleTrace(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		testutil.GoModuleEvidenceEnvelope(t, "repo-1", "go.mod", "example.com/a", "v1.0.0", false, "", ""),
		testutil.GoModuleEvidenceEnvelope(t, "repo-1", "go.mod", "example.com/b", "v1.0.0", false, "", ""),
		testutil.GoAffectedPackageEnvelope(t, "GO-2024-9090", "example.com/a"),
		testutil.GoAffectedPackageEnvelope(t, "GO-2024-9090", "example.com/b"),
		testutil.GoReachabilityEnvelope(t, "repo-1", "GO-2024-9090", "example.com/b", "v1.0.0", "example.com/b/vuln", "DangerousCall", "symbol"),
	}

	findings := screach.ClassifyGoVulnerabilityReachability(envelopes)
	if got, want := len(findings), 2; got != want {
		t.Fatalf("findings = %d, want %d: %#v", got, want, findings)
	}
	byModule := make(map[string]screach.GoVulnerabilityFinding, len(findings))
	for _, finding := range findings {
		byModule[finding.ModulePath] = finding
	}
	if byModule["example.com/a"].Reachability != screach.GoVulnReachabilityModuleOnly {
		t.Fatalf("module a reachability = %q, want module_only without module b call trace", byModule["example.com/a"].Reachability)
	}
	if !testutil.ContainsString(byModule["example.com/a"].MissingEvidence, "govulncheck call-graph evidence missing") {
		t.Fatalf("module a MissingEvidence = %#v, want missing call proof", byModule["example.com/a"].MissingEvidence)
	}
	if byModule["example.com/b"].Reachability != screach.GoVulnReachabilitySymbolReachable {
		t.Fatalf("module b reachability = %q, want symbol_reachable", byModule["example.com/b"].Reachability)
	}
}

func TestClassifyGoVulnerabilityReachabilityNotCalled(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		testutil.GoModuleEvidenceEnvelope(t, "repo-1", "go.mod", "example.com/quiet", "v2.0.0", true, "", ""),
		testutil.GoAffectedPackageEnvelope(t, "GO-2024-8888", "example.com/quiet"),
		testutil.GoReachabilityEnvelope(t, "repo-1", "GO-2024-8888", "example.com/quiet", "v2.0.0", "example.com/quiet/sub", "", "not_called"),
	}
	findings := screach.ClassifyGoVulnerabilityReachability(envelopes)
	if got, want := len(findings), 1; got != want {
		t.Fatalf("findings = %d, want %d", got, want)
	}
	if findings[0].Reachability != screach.GoVulnReachabilityNotCalled {
		t.Fatalf("Reachability = %q, want not_called", findings[0].Reachability)
	}
	if !findings[0].Indirect {
		t.Fatalf("Indirect should be true for not-called fixture")
	}
}

func TestClassifyGoVulnerabilityReachabilityRequiresOwnedModuleEvidence(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		testutil.GoReachabilityEnvelope(t, "repo-1", "GO-2024-7777", "example.com/lonely", "v1.0.0", "", "", ""),
	}
	findings := screach.ClassifyGoVulnerabilityReachability(envelopes)
	if got, want := len(findings), 0; got != want {
		t.Fatalf("findings = %d, want %d; govulncheck evidence alone must not prove owned module impact: %#v", got, want, findings)
	}
}

func TestClassifyGoVulnerabilityReachabilityReplacementPreserved(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		testutil.GoModuleEvidenceEnvelope(t, "repo-1", "go.mod", "golang.org/x/text", "v0.3.7", false, "golang.org/x/text", "v0.21.0"),
		testutil.GoAffectedPackageEnvelope(t, "GO-2022-1059", "golang.org/x/text"),
	}
	findings := screach.ClassifyGoVulnerabilityReachability(envelopes)
	if got, want := len(findings), 1; got != want {
		t.Fatalf("findings = %d, want %d", got, want)
	}
	if findings[0].ReplacementPath != "golang.org/x/text" || findings[0].ReplacementVersion != "v0.21.0" {
		t.Fatalf("replacement not preserved: %#v", findings[0])
	}
}

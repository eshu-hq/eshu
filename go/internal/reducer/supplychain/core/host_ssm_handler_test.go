// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	ssmhostfacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/ssmhost"
)

type crossScopeCPESSMLoader struct {
	*stubSupplyChainImpactFactLoader
	manifestFacts   []facts.Envelope
	ssmApps         []facts.Envelope
	ssmHosts        []facts.Envelope
	gotEcosystems   [][]string
	gotSSMNames     []string
	gotSSMInstances []string
}

func (l *crossScopeCPESSMLoader) ListActivePackageManifestDependencyFactsWithRefusals(
	_ context.Context,
	ecosystems []string,
	_ []string,
) ([]facts.Envelope, bool, error) {
	l.gotEcosystems = append(l.gotEcosystems, append([]string(nil), ecosystems...))
	return append([]facts.Envelope(nil), l.manifestFacts...), false, nil
}

func (l *crossScopeCPESSMLoader) ListActiveSSMHostApplicationFacts(
	_ context.Context,
	filter ssmhostfacts.PackageFilter,
) ([]facts.Envelope, bool, error) {
	l.gotSSMNames = append(l.gotSSMNames, filter.Names...)
	return append([]facts.Envelope(nil), l.ssmApps...), false, nil
}

func (l *crossScopeCPESSMLoader) ListSSMHostFactEnvelopes(
	_ context.Context,
	instanceIDs []string,
	_ int,
) ([]facts.Envelope, int, bool, error) {
	l.gotSSMInstances = append(l.gotSSMInstances, instanceIDs...)
	return append([]facts.Envelope(nil), l.ssmHosts...), 0, false, nil
}

func TestSupplyChainImpactHandlerCrossScopeLoadsMavenCPEAndSSMHost(t *testing.T) {
	t.Parallel()

	obsAt := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	captureFresh := obsAt.Add(-20 * time.Minute).Format(time.RFC3339)
	loader := &crossScopeCPESSMLoader{
		stubSupplyChainImpactFactLoader: &stubSupplyChainImpactFactLoader{
			scopeFacts: []facts.Envelope{
				{
					FactID:       "cve-tomcat",
					ScopeID:      "vuln-intel://nvd/CVE-2020-1938",
					GenerationID: "gen-1",
					FactKind:     chain.VulnerabilityCVEFactKind,
					ObservedAt:   obsAt,
					Payload: map[string]any{
						"cve_id":      "CVE-2020-1938",
						"advisory_id": "CVE-2020-1938",
						"source":      "nvd",
						"cvss_score":  9.8,
						"aliases":     []any{"CVE-2020-1938"},
					},
				},
				{
					FactID:       "prod-tomcat",
					ScopeID:      "vuln-intel://nvd/CVE-2020-1938",
					GenerationID: "gen-1",
					FactKind:     chain.VulnerabilityAffectedProductFactKind,
					ObservedAt:   obsAt,
					Payload: map[string]any{
						"cve_id":                "CVE-2020-1938",
						"criteria":              "cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*",
						"match_criteria_id":     "crit-tomcat",
						"version_end_excluding": "8.5.51",
						"vulnerable":            true,
					},
				},
			},
		},
		manifestFacts: []facts.Envelope{
			{
				FactID:       "dep-tomcat-maven",
				ScopeID:      "repository:r_legacy",
				GenerationID: "gen-repo-1",
				FactKind:     factload.FactKindContentEntity,
				ObservedAt:   obsAt,
				Payload: map[string]any{
					"repo_id":       "repository:r_legacy",
					"relative_path": "pom.xml",
					"entity_type":   "Variable",
					"entity_name":   "org.apache.tomcat:tomcat-catalina",
					"entity_metadata": map[string]any{
						"config_kind":     "dependency",
						"package_manager": "maven",
						"section":         "dependencies",
						"value":           "8.5.50",
					},
				},
			},
		},
		ssmApps: []facts.Envelope{
			{
				FactID:       "ssm-app-1",
				ScopeID:      "aws-ssm://111111111111/us-east-1",
				GenerationID: "gen-ssm-1",
				FactKind:     cloud.SSMHostApplicationFactKind,
				ObservedAt:   obsAt,
				Payload: map[string]any{
					"partition":      "aws",
					"account_id":     "111111111111",
					"region":         "us-east-1",
					"instance_id":    "i-0handlerhost",
					"resource_type":  "AWS::EC2::Instance",
					"source_type":    "AWS:Application",
					"schema_version": "1.0",
					"capture_time":   captureFresh,
					"name":           "apache-tomcat",
					"version":        "8.5.50",
				},
			},
		},
		ssmHosts: []facts.Envelope{
			{
				FactID:       "ssm-plat-1",
				ScopeID:      "aws-ssm://111111111111/us-east-1",
				GenerationID: "gen-ssm-1",
				FactKind:     cloud.SSMHostPlatformFactKind,
				ObservedAt:   obsAt,
				Payload: map[string]any{
					"partition":        "aws",
					"account_id":       "111111111111",
					"region":           "us-east-1",
					"instance_id":      "i-0handlerhost",
					"resource_type":    "AWS::EC2::Instance",
					"platform_type":    "Linux",
					"platform_name":    "AmazonLinux",
					"platform_version": "2",
					"source_type":      "ssm_inventory",
					"capture_time":     captureFresh,
					"observation_time": obsAt.Format(time.RFC3339),
				},
			},
		},
	}

	writer := &recordingSupplyChainImpactWriter{}
	handler := SupplyChainImpactHandler{
		FencingTokenIssuer: newTestImpactFencingTokenIssuer(),
		FactLoader:         loader,
		Writer:             writer,
		Now:                func() time.Time { return obsAt },
	}
	res, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-cpe-ssm",
		Domain:       reducercontract.DomainSupplyChainImpact,
		ScopeID:      "vuln-intel://nvd/CVE-2020-1938",
		GenerationID: "gen-1",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if res.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Outcome = %q, want succeeded", res.Status)
	}
	if len(loader.gotEcosystems) == 0 || !slices.Contains(loader.gotEcosystems[0], "maven") {
		t.Fatalf("manifest loader ecosystems = %v, want maven queried for CPE-only CVE", loader.gotEcosystems)
	}
	if !slices.Contains(loader.gotSSMNames, "apache-tomcat") || !slices.Contains(loader.gotSSMInstances, "i-0handlerhost") {
		t.Fatalf("SSM loader calls: names=%v instances=%v", loader.gotSSMNames, loader.gotSSMInstances)
	}

	var sawMaven, sawSSM bool
	for _, f := range writer.write.Findings {
		if f.RepositoryID == "repository:r_legacy" && f.Confidence == "cpe_exact" {
			sawMaven = true
		}
		if f.HostInstanceID == "i-0handlerhost" && f.Confidence == "cpe_mapped" {
			sawSSM = true
		}
	}
	if !sawMaven || !sawSSM {
		t.Fatalf("writer findings = %+v (sawMaven=%v sawSSM=%v)", writer.write.Findings, sawMaven, sawSSM)
	}
}

func TestBuildSupplyChainImpactFindingsHostSBOMAffectedPackage(t *testing.T) {
	t.Parallel()

	obsAt := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-pkg", "CVE-2026-8888", 8.0),
		testutil.VulnerabilityAffectedPackageFact("affected-pkg", "CVE-2026-8888", "maven://repo.maven.apache.org/org.apache.struts/struts2-core", "maven", "org.apache.struts:struts2-core", "2.3.30", "2.3.32"),
		{
			FactID:       "att-ami-pkg",
			ScopeID:      "sbom://ami-0pkgonly",
			GenerationID: "gen-1",
			FactKind:     reducercontract.SBOMAttestationAttachmentFactKind,
			ObservedAt:   obsAt,
			Payload: map[string]any{
				"document_id":       "doc-ami-pkg",
				"subject_digest":    "",
				"subject_kind":      "ami",
				"subject_id":        "ami-0pkgonly",
				"attachment_status": "attached_verified",
			},
		},
		{
			FactID:       "comp-ami-pkg",
			ScopeID:      "sbom://ami-0pkgonly",
			GenerationID: "gen-1",
			FactKind:     chain.SBOMComponentFactKind,
			ObservedAt:   obsAt,
			Payload: map[string]any{
				"document_id": "doc-ami-pkg",
				"purl":        "pkg:maven/org.apache.struts/struts2-core@2.3.30",
				"package_id":  "maven://repo.maven.apache.org/org.apache.struts/struts2-core",
				"version":     "2.3.30",
			},
		},
	})

	var saw bool
	for _, f := range findings {
		if f.CVEID == "CVE-2026-8888" && f.SubjectID == "ami-0pkgonly" {
			saw = true
			if f.SubjectKind != "ami" || f.RuntimeReachability != "ami_sbom" {
				t.Errorf("host SBOM identity = (%q, %q), want (ami, ami_sbom)", f.SubjectKind, f.RuntimeReachability)
			}
			if f.Status != SupplyChainImpactAffectedExact {
				t.Errorf("Status = %q, want affected_exact", f.Status)
			}
		}
	}
	if !saw {
		t.Fatalf("missing affected_package AMI SBOM finding in %+v", findings)
	}
}

func TestSupplyChainImpactHandlerDropsStaleOfflineSSMHostAtEvaluationClock(t *testing.T) {
	t.Parallel()

	captureAt := time.Date(2026, 4, 1, 11, 30, 0, 0, time.UTC)
	obsAt := time.Date(2026, 4, 1, 11, 45, 0, 0, time.UTC)
	captureStr := captureAt.Format(time.RFC3339)
	obsStr := obsAt.Format(time.RFC3339)

	runAt := func(evalNow time.Time) []SupplyChainImpactFinding {
		t.Helper()
		loader := &strictKindAndCriteriaLoader{
			scopeFacts: []facts.Envelope{
				{
					FactID: "ssm-app-offline-struts", ScopeID: "aws-ssm://111111111111/us-east-1", GenerationID: "gen-ssm-offline",
					FactKind: cloud.SSMHostApplicationFactKind, ObservedAt: obsAt,
					Payload: map[string]any{
						"partition": "aws", "account_id": "111111111111", "region": "us-east-1", "instance_id": "i-0offlineec2",
						"resource_type": "AWS::EC2::Instance", "source_type": "AWS:Application", "schema_version": "1.0",
						"capture_time": captureStr, "name": "apache-struts", "version": "2.3.30",
					},
				},
				{
					FactID: "ssm-app-offline-tomcat", ScopeID: "aws-ssm://111111111111/us-east-1", GenerationID: "gen-ssm-offline",
					FactKind: cloud.SSMHostApplicationFactKind, ObservedAt: obsAt,
					Payload: map[string]any{
						"partition": "aws", "account_id": "111111111111", "region": "us-east-1", "instance_id": "i-0offlineec2",
						"resource_type": "AWS::EC2::Instance", "source_type": "AWS:Application", "schema_version": "1.0",
						"capture_time": captureStr, "name": "apache-tomcat", "version": "8.5.50",
					},
				},
				{
					FactID: "ssm-plat-offline", ScopeID: "aws-ssm://111111111111/us-east-1", GenerationID: "gen-ssm-offline",
					FactKind: cloud.SSMHostPlatformFactKind, ObservedAt: obsAt,
					Payload: map[string]any{
						"partition": "aws", "account_id": "111111111111", "region": "us-east-1", "instance_id": "i-0offlineec2",
						"resource_type": "AWS::EC2::Instance", "platform_type": "Linux", "platform_name": "AmazonLinux",
						"platform_version": "2", "source_type": "ssm_inventory", "capture_time": captureStr,
						"observation_time": obsStr,
					},
				},
			},
			activeFacts: []facts.Envelope{
				{
					FactID: "cve-tomcat-offline", ScopeID: "vuln-intel://nvd", GenerationID: "gen-nvd",
					FactKind: chain.VulnerabilityCVEFactKind, ObservedAt: obsAt,
					Payload: map[string]any{"cve_id": "CVE-2020-1938", "advisory_id": "CVE-2020-1938", "source": "nvd", "cvss_score": 9.8},
				},
				{
					FactID: "prod-tomcat-offline", ScopeID: "vuln-intel://nvd", GenerationID: "gen-nvd",
					FactKind: chain.VulnerabilityAffectedProductFactKind, ObservedAt: obsAt,
					Payload: map[string]any{
						"cve_id": "CVE-2020-1938", "criteria": "cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*",
						"match_criteria_id": "crit-tomcat-offline", "version_end_excluding": "8.5.51", "vulnerable": true,
					},
				},
			},
		}
		writer := &recordingSupplyChainImpactWriter{}
		h := SupplyChainImpactHandler{
			CriteriaExpansionBound: &SupplyChainImpactCriteriaExpansionBound{},
			FencingTokenIssuer:     newTestImpactFencingTokenIssuer(),
			FactLoader:             loader,
			Writer:                 writer,
			Now:                    func() time.Time { return evalNow },
		}
		res, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "int-ssm-offline",
			ScopeID:      "aws-ssm://111111111111/us-east-1",
			GenerationID: "gen-ssm-offline",
			Domain:       reducercontract.DomainSupplyChainImpact,
		})
		if err != nil || res.Status != reducercontract.ResultStatusSucceeded {
			t.Fatalf("Handle(evalNow=%v) = (%+v, %v)", evalNow, res, err)
		}
		return writer.write.Findings
	}

	freshFindings := runAt(captureAt.Add(30 * time.Minute))
	var sawCPECVE, sawSSMEOL bool
	for _, f := range freshFindings {
		if f.HostInstanceID == "i-0offlineec2" && f.CVEID == "CVE-2020-1938" {
			sawCPECVE = true
		}
		if f.HostInstanceID == "i-0offlineec2" && f.CVEID == "" && f.EOLRisk != nil && f.EOLRisk.Product == "struts" {
			sawSSMEOL = true
		}
	}
	if !sawCPECVE || !sawSSMEOL {
		t.Fatalf("fresh evaluation within 24h missing expected CPE CVE (%v) or standalone SSM EOL (%v): %+v",
			sawCPECVE, sawSSMEOL, freshFindings)
	}

	staleFindings := runAt(captureAt.Add(48 * time.Hour))
	for _, f := range staleFindings {
		if f.HostInstanceID == "i-0offlineec2" {
			t.Fatalf("stale offline SSM host (>24h after capture) emitted finding at pinned h.Now: %+v", f)
		}
	}
	if len(staleFindings) != 0 {
		t.Fatalf("expected 0 findings for stale offline SSM host, got %+v", staleFindings)
	}
}

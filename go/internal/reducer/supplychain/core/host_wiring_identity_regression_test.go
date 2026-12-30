// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	scwriter "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factdecode "github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	supplychainmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/model"

	ssmhostfacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/ssmhost"
)

type strictKindAndCriteriaLoader struct {
	scopeFacts   []facts.Envelope
	activeFacts  []facts.Envelope
	ssmApps      []facts.Envelope
	ssmHosts     []facts.Envelope
	ssmAppsTrunc bool
	ssmHostTrunc bool
	ssmCalls     int
	kindCalls    [][]string
	filters      []SupplyChainImpactFactFilter
}

func (l *strictKindAndCriteriaLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return append([]facts.Envelope(nil), l.scopeFacts...), nil
}

func (l *strictKindAndCriteriaLoader) ListActivePackageManifestDependencyFactsWithRefusals(context.Context, []string, []string) ([]facts.Envelope, bool, error) {
	return nil, false, nil
}

func (l *strictKindAndCriteriaLoader) ListFactsByKind(_ context.Context, _ string, _ string, kinds []string) ([]facts.Envelope, error) {
	l.kindCalls = append(l.kindCalls, append([]string(nil), kinds...))
	var out []facts.Envelope
	for _, env := range l.scopeFacts {
		if slices.Contains(kinds, env.FactKind) {
			out = append(out, env)
		}
	}
	return out, nil
}

func (l *strictKindAndCriteriaLoader) ListActiveSupplyChainImpactFacts(_ context.Context, filter SupplyChainImpactFactFilter) ([]facts.Envelope, bool, error) {
	l.filters = append(l.filters, filter)
	var out []facts.Envelope
	for _, env := range l.activeFacts {
		switch env.FactKind {
		case chain.VulnerabilityAffectedProductFactKind:
			crit, _ := env.Payload["criteria"].(string)
			if slices.Contains(filter.ProductCriteria, crit) {
				out = append(out, env)
			}
		case chain.VulnerabilityCVEFactKind:
			cveID, _ := env.Payload["cve_id"].(string)
			if slices.Contains(filter.CVEIDs, cveID) || slices.Contains(filter.AdvisoryIDs, cveID) {
				out = append(out, env)
			}
		case chain.SBOMComponentFactKind:
			docID, _ := env.Payload["document_id"].(string)
			if slices.Contains(filter.DocumentIDs, docID) {
				out = append(out, env)
			}
		}
	}
	return out, false, nil
}

func (l *strictKindAndCriteriaLoader) ListActiveSSMHostApplicationFacts(_ context.Context, filter ssmhostfacts.PackageFilter) ([]facts.Envelope, bool, error) {
	l.ssmCalls++
	var out []facts.Envelope
	for _, env := range l.ssmApps {
		name, _ := env.Payload["name"].(string)
		norm := strings.ToLower(strings.TrimSpace(name))
		matched := slices.ContainsFunc(filter.Names, func(cand string) bool {
			return strings.ToLower(cand) == norm
		})
		if !matched {
			matched = slices.ContainsFunc(filter.NamePrefixes, func(pref string) bool {
				return strings.HasPrefix(norm, strings.ToLower(pref))
			})
		}
		if matched {
			out = append(out, env)
		}
	}
	return out, l.ssmAppsTrunc, nil
}

func (l *strictKindAndCriteriaLoader) ListSSMHostFactEnvelopes(_ context.Context, _ []string, _ int) ([]facts.Envelope, int, bool, error) {
	return append([]facts.Envelope(nil), l.ssmHosts...), 0, l.ssmHostTrunc, nil
}

type stage2BManifestSeedIndexStub struct {
	SupplyChainImpactCatalogAssetIndexPort
	manifestEnvs []facts.Envelope
}

func (stage2BManifestSeedIndexStub) IsAssetOwnedEvalReady(context.Context) (bool, error) {
	return true, nil
}

func (stage2BManifestSeedIndexStub) SyncAssetKeys(context.Context, string, string, []AssetDependencyKey, []AssetCPEKey) (int64, int64, error) {
	return 0, 0, nil
}

func (s stage2BManifestSeedIndexStub) LoadEffectiveAssetManifestEnvelopes(context.Context, string, string) ([]facts.Envelope, bool, error) {
	return append([]facts.Envelope(nil), s.manifestEnvs...), false, nil
}

func (stage2BManifestSeedIndexStub) LoadMatchingCatalogEnvelopes(context.Context, []AssetDependencyKey, []AssetCPEKey) ([]facts.Envelope, error) {
	return nil, nil
}

func TestProductionWiringKindFilteredCriteriaBoundSSMAndAuthorizedLoader(t *testing.T) {
	t.Parallel()

	obsAt := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	captureFresh := obsAt.Add(-15 * time.Minute).Format(time.RFC3339)

	advisories := []facts.Envelope{
		{
			FactID: "cve-tomcat", ScopeID: "vuln-intel://nvd", GenerationID: "gen-nvd",
			FactKind: chain.VulnerabilityCVEFactKind, ObservedAt: obsAt,
			Payload: map[string]any{"cve_id": "CVE-2020-1938", "advisory_id": "CVE-2020-1938", "source": "nvd", "cvss_score": 9.8},
		},
		{
			FactID: "prod-tomcat", ScopeID: "vuln-intel://nvd", GenerationID: "gen-nvd",
			FactKind: chain.VulnerabilityAffectedProductFactKind, ObservedAt: obsAt,
			Payload: map[string]any{
				"cve_id": "CVE-2020-1938", "criteria": "cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*",
				"match_criteria_id": "crit-1", "version_end_excluding": "8.5.51", "vulnerable": true,
			},
		},
		{
			FactID: "cve-struts", ScopeID: "vuln-intel://nvd", GenerationID: "gen-nvd",
			FactKind: chain.VulnerabilityCVEFactKind, ObservedAt: obsAt,
			Payload: map[string]any{"cve_id": "CVE-2017-5638", "advisory_id": "CVE-2017-5638", "source": "nvd", "cvss_score": 10.0},
		},
		{
			FactID: "prod-struts", ScopeID: "vuln-intel://nvd", GenerationID: "gen-nvd",
			FactKind: chain.VulnerabilityAffectedProductFactKind, ObservedAt: obsAt,
			Payload: map[string]any{
				"cve_id": "CVE-2017-5638", "criteria": "cpe:2.3:a:apache:struts:*:*:*:*:*:*:*:*",
				"match_criteria_id": "crit-2", "version_end_excluding": "2.3.32", "vulnerable": true,
			},
		},
	}

	t.Run("owned git maven and runtime declaration under CriteriaExpansionBound", func(t *testing.T) {
		t.Parallel()
		mavenDep := facts.Envelope{
			FactID: "dep-maven", ScopeID: "git-repository-scope:repo:legacy", GenerationID: "gen-1",
			FactKind: factload.FactKindContentEntity, ObservedAt: obsAt,
			Payload: map[string]any{
				"repo_id": "repo:legacy", "entity_type": "Variable", "entity_name": "org.apache.tomcat:tomcat-catalina",
				"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "maven", "value": "8.5.50"},
			},
		}
		loader := &strictKindAndCriteriaLoader{
			scopeFacts: []facts.Envelope{
				{
					FactID: "rt-java7", ScopeID: "git-repository-scope:repo:legacy", GenerationID: "gen-1",
					FactKind: facts.RuntimeDeclarationVersionFactKind, ObservedAt: obsAt,
					Payload: map[string]any{
						"repo_id": "repo:legacy", "relative_path": ".java-version", "scope_dir": ".",
						"line_number": 1, "order_index": 0, "source_kind": "java_version_file",
						"runtime": "java", "raw_spec": "1.7.0_80", "spec_kind": "exact", "version_major": 7,
					},
				},
			},
			activeFacts: advisories,
		}
		writer := &recordingSupplyChainImpactWriter{}
		h := SupplyChainImpactHandler{
			CriteriaExpansionBound:      &SupplyChainImpactCriteriaExpansionBound{},
			CatalogAssetIndex:           stage2BManifestSeedIndexStub{manifestEnvs: []facts.Envelope{mavenDep}},
			AssetOwnedEvaluationEnabled: true,
			FencingTokenIssuer:          newTestImpactFencingTokenIssuer(),
			FactLoader:                  loader,
			Writer:                      writer,
			Now:                         func() time.Time { return obsAt },
		}
		res, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID: "int-git", ScopeID: "git-repository-scope:repo:legacy", GenerationID: "gen-1", Domain: reducercontract.DomainSupplyChainImpact,
		})
		if err != nil || res.Status != reducercontract.ResultStatusSucceeded {
			t.Fatalf("Handle() = (%+v, %v)", res, err)
		}
		var sawMavenCVE, sawJavaEOL bool
		for _, f := range writer.write.Findings {
			if f.CVEID == "CVE-2020-1938" && f.RepositoryID == "repo:legacy" {
				sawMavenCVE = true
			}
			if f.CVEID == "" && f.EOLRisk != nil && f.EOLRisk.Product == "java" {
				sawJavaEOL = true
			}
		}
		if !sawMavenCVE || !sawJavaEOL {
			t.Fatalf("findings missing Maven CVE or Java EOL (maven=%v java=%v): %+v", sawMavenCVE, sawJavaEOL, writer.write.Findings)
		}
	})

	t.Run("owned ssm host and host ami sbom under CriteriaExpansionBound", func(t *testing.T) {
		t.Parallel()
		ssmLoader := &strictKindAndCriteriaLoader{
			scopeFacts: []facts.Envelope{
				{
					FactID: "ssm-app", ScopeID: "aws-ssm://111111111111/us-east-1", GenerationID: "gen-ssm",
					FactKind: cloud.SSMHostApplicationFactKind, ObservedAt: obsAt,
					Payload: map[string]any{
						"partition": "aws", "account_id": "111111111111", "region": "us-east-1", "instance_id": "i-wire",
						"resource_type": "AWS::EC2::Instance", "source_type": "AWS:Application", "schema_version": "1.0",
						"capture_time": captureFresh, "name": "apache-tomcat-8.5.50", "version": "8.5.50",
					},
				},
				{
					FactID: "ssm-plat", ScopeID: "aws-ssm://111111111111/us-east-1", GenerationID: "gen-ssm",
					FactKind: cloud.SSMHostPlatformFactKind, ObservedAt: obsAt,
					Payload: map[string]any{
						"partition": "aws", "account_id": "111111111111", "region": "us-east-1", "instance_id": "i-wire",
						"resource_type": "AWS::EC2::Instance", "platform_type": "Linux", "platform_name": "AmazonLinux",
						"platform_version": "2", "source_type": "ssm_inventory", "capture_time": captureFresh,
						"observation_time": obsAt.Format(time.RFC3339),
					},
				},
			},
			activeFacts: advisories,
		}
		w1 := &recordingSupplyChainImpactWriter{}
		h1 := SupplyChainImpactHandler{
			CriteriaExpansionBound: &SupplyChainImpactCriteriaExpansionBound{},
			FencingTokenIssuer:     newTestImpactFencingTokenIssuer(),
			FactLoader:             ssmLoader,
			Writer:                 w1,
			Now:                    func() time.Time { return obsAt },
		}
		if _, err := h1.Handle(context.Background(), reducercontract.Intent{
			IntentID: "int-ssm", ScopeID: "aws-ssm://111111111111/us-east-1", GenerationID: "gen-ssm", Domain: reducercontract.DomainSupplyChainImpact,
		}); err != nil {
			t.Fatalf("SSM Handle() error = %v", err)
		}
		if !slices.ContainsFunc(w1.write.Findings, func(f SupplyChainImpactFinding) bool {
			return f.CVEID == "CVE-2020-1938" && f.HostInstanceID == "i-wire"
		}) {
			t.Fatalf("missing SSM finding under CriteriaExpansionBound: %+v", w1.write.Findings)
		}

		amiLoader := &strictKindAndCriteriaLoader{
			scopeFacts: []facts.Envelope{
				{
					FactID: "att-ami", ScopeID: "sbom://ami-wire", GenerationID: "gen-ami",
					FactKind: reducercontract.SBOMAttestationAttachmentFactKind, ObservedAt: obsAt,
					Payload: map[string]any{"document_id": "doc-ami-wire", "subject_digest": "", "subject_kind": "ami", "subject_id": "ami-wire", "attachment_status": "attached_verified"},
				},
			},
			activeFacts: append(slices.Clone(advisories), facts.Envelope{
				FactID: "comp-ami", ScopeID: "sbom://other", GenerationID: "gen-ami",
				FactKind: chain.SBOMComponentFactKind, ObservedAt: obsAt,
				Payload: map[string]any{
					"document_id": "doc-ami-wire", "package_id": "pkg:maven/org.apache.struts/struts2-core",
					"purl": "pkg:maven/org.apache.struts/struts2-core@2.3.30",
					"cpe":  "cpe:2.3:a:apache:struts:2.3.30:*:*:*:*:*:*:*", "version": "2.3.30",
				},
			}),
		}
		w2 := &recordingSupplyChainImpactWriter{}
		h2 := SupplyChainImpactHandler{
			CriteriaExpansionBound: &SupplyChainImpactCriteriaExpansionBound{},
			FencingTokenIssuer:     newTestImpactFencingTokenIssuer(),
			FactLoader:             amiLoader,
			Writer:                 w2,
		}
		if _, err := h2.Handle(context.Background(), reducercontract.Intent{
			IntentID: "int-ami", ScopeID: "sbom://ami-wire", GenerationID: "gen-ami", Domain: reducercontract.DomainSupplyChainImpact,
		}); err != nil {
			t.Fatalf("AMI Handle() error = %v", err)
		}
		if !slices.ContainsFunc(w2.write.Findings, func(f SupplyChainImpactFinding) bool {
			return f.CVEID == "CVE-2017-5638" && f.SubjectID == "ami-wire"
		}) {
			t.Fatalf("missing host/AMI SBOM finding under CriteriaExpansionBound: %+v", w2.write.Findings)
		}
	})

	t.Run("engaged AuthorizedEvidenceLoader still loads SSM host facts and propagates truncation", func(t *testing.T) {
		t.Parallel()
		ssmApp := facts.Envelope{
			FactID: "ssm-app-auth", ScopeID: "aws-ssm://111111111111/us-east-1", GenerationID: "gen-ssm",
			FactKind: cloud.SSMHostApplicationFactKind, ObservedAt: obsAt,
			Payload: map[string]any{
				"partition": "aws", "account_id": "111111111111", "region": "us-east-1", "instance_id": "i-engaged",
				"resource_type": "AWS::EC2::Instance", "source_type": "AWS:Application", "schema_version": "1.0",
				"capture_time": captureFresh, "name": "tomcat-9", "version": "8.5.50",
			},
		}
		ssmPlat := facts.Envelope{
			FactID: "ssm-plat-auth", ScopeID: "aws-ssm://111111111111/us-east-1", GenerationID: "gen-ssm",
			FactKind: cloud.SSMHostPlatformFactKind, ObservedAt: obsAt,
			Payload: map[string]any{
				"partition": "aws", "account_id": "111111111111", "region": "us-east-1", "instance_id": "i-engaged",
				"resource_type": "AWS::EC2::Instance", "platform_type": "Linux", "platform_name": "AmazonLinux",
				"platform_version": "2", "source_type": "ssm_inventory", "capture_time": captureFresh,
				"observation_time": obsAt.Format(time.RFC3339),
			},
		}
		staticLoader := &strictKindAndCriteriaLoader{
			ssmApps:  []facts.Envelope{ssmApp},
			ssmHosts: []facts.Envelope{ssmPlat},
		}
		authLoader := engagedTestAuthorizedLoader{staticLoader: staticLoader, publicAdvisories: advisories[:2]}
		writer := &recordingSupplyChainImpactWriter{}
		h := SupplyChainImpactHandler{
			CriteriaExpansionBound:          &SupplyChainImpactCriteriaExpansionBound{},
			AuthorizedEvidenceLoader:        authLoader,
			RequireAuthorizedEvidenceLoader: true,
			FencingTokenIssuer:              newTestImpactFencingTokenIssuer(),
			Writer:                          writer,
			Now:                             func() time.Time { return obsAt },
		}
		if _, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID: "int-auth", ScopeID: "vuln-intel://nvd", GenerationID: "gen-nvd", Domain: reducercontract.DomainSupplyChainImpact,
		}); err != nil {
			t.Fatalf("engaged Handle() error = %v", err)
		}
		if staticLoader.ssmCalls == 0 {
			t.Fatal("engaged AuthorizedEvidenceLoader skipped loadSupplyChainImpactSSMHostFacts")
		}
		if !slices.ContainsFunc(writer.write.Findings, func(f SupplyChainImpactFinding) bool {
			return f.HostInstanceID == "i-engaged" && f.CVEID == "CVE-2020-1938"
		}) {
			t.Fatalf("engaged AuthorizedEvidenceLoader missing SSM host finding: %+v", writer.write.Findings)
		}

		// Verify truncation bool propagation from SSM loader.
		truncLoader := &strictKindAndCriteriaLoader{
			ssmApps:      []facts.Envelope{ssmApp},
			ssmHosts:     []facts.Envelope{ssmPlat},
			ssmAppsTrunc: true,
		}
		hTrunc := SupplyChainImpactHandler{
			FactLoader: truncLoader,
		}
		budget := evidence.NewSupplyChainImpactEvidenceBudget(100)
		_, truncated, err := hTrunc.loadSupplyChainImpactSSMHostFacts(context.Background(), advisories[:2], budget)
		if err != nil || !truncated {
			t.Fatalf("loadSupplyChainImpactSSMHostFacts truncated = (%v, %v), want (true, nil)", truncated, err)
		}
	})
}

type engagedTestAuthorizedLoader struct {
	staticLoader     factload.FactLoader
	publicAdvisories []facts.Envelope
}

func (l engagedTestAuthorizedLoader) ListAuthorizedSupplyChainImpactEvidence(
	ctx context.Context,
	_ reducercontract.Intent,
	static AuthorizedStaticSupplyChainImpactExpansion,
) (AuthorizedSupplyChainImpactLoad, error) {
	staticLoad, err := static(ctx, l.staticLoader, l.publicAdvisories)
	if err != nil {
		return AuthorizedSupplyChainImpactLoad{}, err
	}
	return AuthorizedSupplyChainImpactLoad{
		StaticEnvelopes:      staticLoad.Envelopes,
		SuppressionEnvelopes: staticLoad.SuppressionEnvelopes,
		ProtectionEngaged:    true,
		Complete:             staticLoad.Complete,
		CoverageReason:       staticLoad.CoverageReason,
	}, nil
}

func TestHostAndSSMIdentityDistinctKeysAndContainerStability(t *testing.T) {
	t.Parallel()

	ami1 := SupplyChainImpactFinding{
		CVEID: "CVE-2017-5638", AdvisoryID: "CVE-2017-5638", PackageID: "pkg:maven/org.apache.struts/struts2-core",
		ObservedVersion: "2.3.30", Status: SupplyChainImpactAffectedExact, SubjectKind: "ami", SubjectID: "ami-111",
	}
	ami2 := ami1
	ami2.SubjectID = "ami-222"

	if scwriter.SupplyChainImpactFindingID(ami1) == scwriter.SupplyChainImpactFindingID(ami2) {
		t.Fatal("ami-111 and ami-222 produced identical finding_id")
	}
	if scwriter.SupplyChainImpactFactID(SupplyChainImpactWrite{}, ami1) == scwriter.SupplyChainImpactFactID(SupplyChainImpactWrite{}, ami2) {
		t.Fatal("ami-111 and ami-222 produced identical fact_id")
	}
	if scwriter.SupplyChainImpactStableFactKey(SupplyChainImpactWrite{}, ami1) == scwriter.SupplyChainImpactStableFactKey(SupplyChainImpactWrite{}, ami2) {
		t.Fatal("ami-111 and ami-222 produced identical stable_fact_key")
	}

	ssm1 := SupplyChainImpactFinding{
		CVEID: "CVE-2020-1938", AdvisoryID: "CVE-2020-1938", PackageID: "ssm://1111/us-east-1/i-111/tomcat",
		ObservedVersion: "8.5.50", Status: SupplyChainImpactAffectedExact, SubjectKind: "ec2_instance", SubjectID: "i-111", HostInstanceID: "i-111",
	}
	ssm2 := ssm1
	ssm2.SubjectID, ssm2.HostInstanceID = "i-222", "i-222"
	if scwriter.SupplyChainImpactStableFactKey(SupplyChainImpactWrite{}, ssm1) == scwriter.SupplyChainImpactStableFactKey(SupplyChainImpactWrite{}, ssm2) {
		t.Fatal("i-111 and i-222 produced identical stable_fact_key")
	}

	payload := scwriter.SupplyChainImpactPayload(SupplyChainImpactWrite{ScopeID: "sbom://ami-111", GenerationID: "gen-1"}, ami1)
	if _, exists := payload["subject_id"]; exists {
		t.Fatalf("unexpected top-level subject_id = %#v", payload["subject_id"])
	}
	amiProv, _ := payload["provenance"].(map[string]any)
	if amiProv["subject_kind"] != "ami" || amiProv["subject_id"] != "ami-111" {
		t.Fatalf("ami provenance = %#v, want subject_kind=ami subject_id=ami-111", amiProv)
	}
	ssmPayload := scwriter.SupplyChainImpactPayload(SupplyChainImpactWrite{ScopeID: "aws-ssm://1111/us-east-1", GenerationID: "gen-1"}, ssm1)
	ssmProv, _ := ssmPayload["provenance"].(map[string]any)
	if ssmProv["subject_kind"] != "ec2_instance" || ssmProv["subject_id"] != "i-111" || ssmProv["host_instance_id"] != "i-111" {
		t.Fatalf("ssm provenance = %#v, want subject_kind=ec2_instance subject_id=i-111 host_instance_id=i-111", ssmProv)
	}
	var err error
	_, err = factschema.EncodeReducerSupplyChainImpactFinding(scwriter.SupplyChainImpactTypedPayload(SupplyChainImpactWrite{}, ami1))
	if err != nil {
		t.Fatalf("EncodeReducerSupplyChainImpactFinding: %v", err)
	}

	// Digest-anchored container finding MUST ignore host/subject IDs for backward compatibility.
	img1 := ami1
	img1.SubjectDigest = "sha256:aaaa"
	img2 := img1
	img2.SubjectID = "ami-222"
	if scwriter.SupplyChainImpactStableFactKey(SupplyChainImpactWrite{}, img1) != scwriter.SupplyChainImpactStableFactKey(SupplyChainImpactWrite{}, img2) {
		t.Fatal("digest-anchored container stable_fact_key must stay unchanged")
	}
	if scwriter.SupplyChainImpactFindingID(img1) != scwriter.SupplyChainImpactFindingID(img2) {
		t.Fatal("digest-anchored container finding_id must stay unchanged")
	}
}

func TestEOLDedupeSeparatesVendorsAndQuarantinesInvalidRuntimeDecl(t *testing.T) {
	t.Parallel()

	asOf := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	k1 := evaluate.EolDedupeKey("repo:1", "", "", "", "", supplychainmodel.EOLRisk{Vendor: "amazon", Product: "java", Cycle: "17"})
	k2 := evaluate.EolDedupeKey("repo:1", "", "", "", "", supplychainmodel.EOLRisk{Vendor: "oracle", Product: "java", Cycle: "17"})
	if k1 == k2 {
		t.Fatalf("eolDedupeKey collapsed distinct vendors onto same key %q", k1)
	}

	_, quarantined, _, err := evaluate.BuildSupplyChainImpactFindingsAndExclusionsWithNow([]facts.Envelope{{
		FactID: "rt-bad-1", ScopeID: "git-repository-scope:repo:1", GenerationID: "gen-1",
		FactKind: facts.RuntimeDeclarationVersionFactKind, ObservedAt: asOf,
		Payload: map[string]any{"runtime": "java"},
	}}, asOf)
	if err != nil {
		t.Fatalf("buildSupplyChainImpactFindingsAndExclusionsWithNow err = %v", err)
	}
	if !slices.ContainsFunc(quarantined, func(q factdecode.QuarantinedFact) bool { return q.FactID == "rt-bad-1" }) {
		t.Fatalf("malformed runtime_declaration.version was not quarantined: %+v", quarantined)
	}

	runAt := func(now time.Time) []SupplyChainImpactFinding {
		t.Helper()
		l := &strictKindAndCriteriaLoader{
			scopeFacts: []facts.Envelope{{
				FactID: "rt-java17", ScopeID: "git-repository-scope:repo:det", GenerationID: "gen-det",
				FactKind: facts.RuntimeDeclarationVersionFactKind, ObservedAt: now,
				Payload: map[string]any{
					"repo_id": "repo:det", "relative_path": ".java-version", "scope_dir": ".",
					"line_number": 1, "order_index": 0, "source_kind": "java_version_file",
					"runtime": "java", "raw_spec": "17.0.8+7", "spec_kind": "exact", "version_major": 17,
				},
			}},
		}
		w := &recordingSupplyChainImpactWriter{}
		h := SupplyChainImpactHandler{
			FencingTokenIssuer: newTestImpactFencingTokenIssuer(),
			FactLoader:         l,
			Writer:             w,
			Now:                func() time.Time { return now },
		}
		if _, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID: "int-det", ScopeID: "git-repository-scope:repo:det", GenerationID: "gen-det", Domain: reducercontract.DomainSupplyChainImpact,
		}); err != nil {
			t.Fatalf("Handle(%v) err = %v", now, err)
		}
		return w.write.Findings
	}

	if got := runAt(time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)); len(got) != 0 {
		t.Fatalf("expected 0 actionable EOL findings for Java 17 in 2023, got %+v", got)
	}
	if got := runAt(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)); !slices.ContainsFunc(got, func(f SupplyChainImpactFinding) bool {
		return f.EOLRisk != nil && f.EOLRisk.Product == "java" && f.EOLRisk.Status == "eol"
	}) {
		t.Fatalf("expected Java 17 EOL finding in 2030 via h.Now determinism, got %+v", got)
	}
}

func TestExactVersionNVDProbesMatchShindigAndSSMTomcat(t *testing.T) {
	t.Parallel()

	obsAt := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	captureFresh := obsAt.Add(-15 * time.Minute).Format(time.RFC3339)

	advisories := []facts.Envelope{
		{
			FactID: "cve-shindig", ScopeID: "vuln-intel://nvd", GenerationID: "gen-nvd",
			FactKind: chain.VulnerabilityCVEFactKind, ObservedAt: obsAt,
			Payload: map[string]any{"cve_id": "CVE-2013-4295", "advisory_id": "CVE-2013-4295", "source": "nvd", "cvss_score": 7.5},
		},
		{
			FactID: "prod-shindig-exact", ScopeID: "vuln-intel://nvd", GenerationID: "gen-nvd",
			FactKind: chain.VulnerabilityAffectedProductFactKind, ObservedAt: obsAt,
			Payload: map[string]any{
				"cve_id": "CVE-2013-4295", "criteria": "cpe:2.3:a:apache:shindig:2.5.2:*:*:*:*:*:*:*",
				"match_criteria_id": "crit-shindig", "vulnerable": true,
			},
		},
		{
			FactID: "cve-tomcat-exact", ScopeID: "vuln-intel://nvd", GenerationID: "gen-nvd",
			FactKind: chain.VulnerabilityCVEFactKind, ObservedAt: obsAt,
			Payload: map[string]any{"cve_id": "CVE-2020-1939", "advisory_id": "CVE-2020-1939", "source": "nvd", "cvss_score": 8.0},
		},
		{
			FactID: "prod-tomcat-exact", ScopeID: "vuln-intel://nvd", GenerationID: "gen-nvd",
			FactKind: chain.VulnerabilityAffectedProductFactKind, ObservedAt: obsAt,
			Payload: map[string]any{
				"cve_id": "CVE-2020-1939", "criteria": "cpe:2.3:a:apache:tomcat:9.0.31:*:*:*:*:*:*:*",
				"match_criteria_id": "crit-tomcat", "vulnerable": true,
			},
		},
	}

	t.Run("maven shindig-server@2.5.2 matches exact NVD CPE", func(t *testing.T) {
		t.Parallel()
		mavenDep := facts.Envelope{
			FactID: "dep-shindig", ScopeID: "git-repository-scope:repo:shindig", GenerationID: "gen-1",
			FactKind: factload.FactKindContentEntity, ObservedAt: obsAt,
			Payload: map[string]any{
				"repo_id": "repo:shindig", "entity_type": "Variable", "entity_name": "org.apache.shindig:shindig-server",
				"entity_metadata": map[string]any{"config_kind": "dependency", "package_manager": "maven", "value": "2.5.2"},
			},
		}
		loader := &strictKindAndCriteriaLoader{activeFacts: advisories}
		writer := &recordingSupplyChainImpactWriter{}
		h := SupplyChainImpactHandler{
			CriteriaExpansionBound:      &SupplyChainImpactCriteriaExpansionBound{},
			CatalogAssetIndex:           stage2BManifestSeedIndexStub{manifestEnvs: []facts.Envelope{mavenDep}},
			AssetOwnedEvaluationEnabled: true,
			FencingTokenIssuer:          newTestImpactFencingTokenIssuer(),
			FactLoader:                  loader,
			Writer:                      writer,
			Now:                         func() time.Time { return obsAt },
		}
		res, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID: "int-shindig", ScopeID: "git-repository-scope:repo:shindig", GenerationID: "gen-1", Domain: reducercontract.DomainSupplyChainImpact,
		})
		if err != nil || res.Status != reducercontract.ResultStatusSucceeded {
			t.Fatalf("Handle() = (%+v, %v)", res, err)
		}
		if !slices.ContainsFunc(writer.write.Findings, func(f SupplyChainImpactFinding) bool {
			return f.CVEID == "CVE-2013-4295" && f.RepositoryID == "repo:shindig" && f.ObservedVersion == "2.5.2"
		}) {
			t.Fatalf("missing exact-version Shindig NVD CPE finding: %+v", writer.write.Findings)
		}
	})

	t.Run("ssm apache-tomcat@9.0.31 matches exact NVD CPE", func(t *testing.T) {
		t.Parallel()
		ssmLoader := &strictKindAndCriteriaLoader{
			scopeFacts: []facts.Envelope{
				{
					FactID: "ssm-app-exact", ScopeID: "aws-ssm://111111111111/us-east-1", GenerationID: "gen-ssm",
					FactKind: cloud.SSMHostApplicationFactKind, ObservedAt: obsAt,
					Payload: map[string]any{
						"partition": "aws", "account_id": "111111111111", "region": "us-east-1", "instance_id": "i-exact",
						"resource_type": "AWS::EC2::Instance", "source_type": "AWS:Application", "schema_version": "1.0",
						"capture_time": captureFresh, "name": "apache-tomcat", "version": "9.0.31",
					},
				},
				{
					FactID: "ssm-plat-exact", ScopeID: "aws-ssm://111111111111/us-east-1", GenerationID: "gen-ssm",
					FactKind: cloud.SSMHostPlatformFactKind, ObservedAt: obsAt,
					Payload: map[string]any{
						"partition": "aws", "account_id": "111111111111", "region": "us-east-1", "instance_id": "i-exact",
						"resource_type": "AWS::EC2::Instance", "platform_type": "Linux", "platform_name": "AmazonLinux",
						"platform_version": "2", "source_type": "ssm_inventory", "capture_time": captureFresh,
						"observation_time": obsAt.Format(time.RFC3339),
					},
				},
			},
			activeFacts: advisories,
		}
		writer := &recordingSupplyChainImpactWriter{}
		h := SupplyChainImpactHandler{
			CriteriaExpansionBound: &SupplyChainImpactCriteriaExpansionBound{},
			FencingTokenIssuer:     newTestImpactFencingTokenIssuer(),
			FactLoader:             ssmLoader,
			Writer:                 writer,
			Now:                    func() time.Time { return obsAt },
		}
		res, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID: "int-ssm-exact", ScopeID: "aws-ssm://111111111111/us-east-1", GenerationID: "gen-ssm", Domain: reducercontract.DomainSupplyChainImpact,
		})
		if err != nil || res.Status != reducercontract.ResultStatusSucceeded {
			t.Fatalf("Handle() = (%+v, %v)", res, err)
		}
		if !slices.ContainsFunc(writer.write.Findings, func(f SupplyChainImpactFinding) bool {
			return f.CVEID == "CVE-2020-1939" && f.HostInstanceID == "i-exact" && f.ObservedVersion == "9.0.31"
		}) {
			t.Fatalf("missing exact-version SSM Tomcat NVD CPE finding: %+v", writer.write.Findings)
		}
	})
}

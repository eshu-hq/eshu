// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

func testNVDCVEEnvelope(factID, cveID string, cvssScore float64) facts.Envelope {
	return facts.Envelope{
		FactID:       factID,
		ScopeID:      "vuln-intel://nvd/" + cveID,
		GenerationID: "gen-nvd-1",
		FactKind:     chain.VulnerabilityCVEFactKind,
		ObservedAt:   time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC),
		Payload: map[string]any{
			"cve_id":       cveID,
			"advisory_id":  cveID,
			"source":       "nvd",
			"cvss_score":   cvssScore,
			"published_at": "2020-03-01T00:00:00Z",
		},
	}
}

func testAffectedProductEnvelope(factID, cveID, criteria, startInc, endExc string) facts.Envelope {
	payload := map[string]any{
		"cve_id":            cveID,
		"criteria":          criteria,
		"match_criteria_id": "crit-" + factID,
		"vulnerable":        true,
	}
	if startInc != "" {
		payload["version_start_including"] = startInc
	}
	if endExc != "" {
		payload["version_end_excluding"] = endExc
	}
	return facts.Envelope{
		FactID:       factID,
		ScopeID:      "vuln-intel://nvd/" + cveID,
		GenerationID: "gen-nvd-1",
		FactKind:     chain.VulnerabilityAffectedProductFactKind,
		ObservedAt:   time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC),
		Payload:      payload,
	}
}

func testMavenManifestDepEnvelope(factID, repoID, depName, version string) facts.Envelope {
	return facts.Envelope{
		FactID:       factID,
		ScopeID:      repoID,
		GenerationID: "gen-repo-1",
		FactKind:     factload.FactKindContentEntity,
		ObservedAt:   time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC),
		Payload: map[string]any{
			"repo_id":       repoID,
			"relative_path": "pom.xml",
			"entity_type":   "Variable",
			"entity_name":   depName,
			"entity_metadata": map[string]any{
				"config_kind":       "dependency",
				"package_manager":   "maven",
				"section":           "dependencies",
				"value":             version,
				"dependency_scope":  "compile",
				"direct_dependency": true,
			},
		},
	}
}

func testJavaRuntimeDeclarationEnvelope(factID, repoID, rawSpec string, major int) facts.Envelope {
	return facts.Envelope{
		FactID:       factID,
		ScopeID:      repoID,
		GenerationID: "gen-repo-1",
		FactKind:     facts.RuntimeDeclarationVersionFactKind,
		ObservedAt:   time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC),
		Payload: map[string]any{
			"repo_id":       repoID,
			"relative_path": ".sdkmanrc",
			"scope_dir":     ".",
			"line_number":   1,
			"order_index":   0,
			"source_kind":   "sdkmanrc",
			"runtime":       "java",
			"raw_spec":      rawSpec,
			"spec_kind":     "exact",
			"version_major": major,
		},
	}
}

func testHostSBOMAttachment(factID, docID, subjectKind, subjectID, status string) facts.Envelope {
	return facts.Envelope{
		FactID:       factID,
		ScopeID:      "sbom://" + subjectID,
		GenerationID: "gen-sbom-1",
		FactKind:     "reducer_sbom_attestation_attachment",
		ObservedAt:   time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC),
		Payload: map[string]any{
			"document_id":       docID,
			"subject_digest":    "",
			"subject_kind":      subjectKind,
			"subject_id":        subjectID,
			"attachment_status": status,
		},
	}
}

func testSBOMComponentEnvelope(factID, docID, purl, cpeURI, pkgID, version string) facts.Envelope {
	return facts.Envelope{
		FactID:       factID,
		ScopeID:      "sbom://" + docID,
		GenerationID: "gen-sbom-1",
		FactKind:     chain.SBOMComponentFactKind,
		ObservedAt:   time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC),
		Payload: map[string]any{
			"document_id": docID,
			"purl":        purl,
			"cpe":         cpeURI,
			"package_id":  pkgID,
			"version":     version,
		},
	}
}

func testSSMAppEnv(factID, instanceID, captureTime, name, version string) facts.Envelope {
	return facts.Envelope{
		FactID:       factID,
		ScopeID:      "aws-ssm://111111111111/us-east-1",
		GenerationID: "gen-ssm-1",
		FactKind:     cloud.SSMHostApplicationFactKind,
		ObservedAt:   time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC),
		Payload: map[string]any{
			"partition":      "aws",
			"account_id":     "111111111111",
			"region":         "us-east-1",
			"instance_id":    instanceID,
			"resource_type":  "AWS::EC2::Instance",
			"source_type":    "AWS:Application",
			"schema_version": "1.0",
			"capture_time":   captureTime,
			"name":           name,
			"version":        version,
		},
	}
}

func testSSMPlatformEnv(factID, instanceID, captureTime, obsTime string) facts.Envelope {
	return facts.Envelope{
		FactID:       factID,
		ScopeID:      "aws-ssm://111111111111/us-east-1",
		GenerationID: "gen-ssm-1",
		FactKind:     cloud.SSMHostPlatformFactKind,
		ObservedAt:   time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC),
		Payload: map[string]any{
			"partition":        "aws",
			"account_id":       "111111111111",
			"region":           "us-east-1",
			"instance_id":      instanceID,
			"resource_type":    "AWS::EC2::Instance",
			"platform_type":    "Linux",
			"platform_name":    "AmazonLinux",
			"platform_version": "2",
			"source_type":      "ssm_inventory",
			"capture_time":     captureTime,
			"observation_time": obsTime,
		},
	}
}

func TestLegacyEndToEndCPEHostSBOMSSMAndEOLSignals(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	captureFresh := now.Add(-30 * time.Minute).Format(time.RFC3339)
	captureStale := now.Add(-96 * time.Hour).Format(time.RFC3339)
	obsFresh := now.Add(-15 * time.Minute).Format(time.RFC3339)

	envelopes := []facts.Envelope{
		// NVD CPE-only Struts vulnerability (zero affected_package facts).
		testNVDCVEEnvelope("cve-struts", "CVE-2017-5638", 10.0),
		testAffectedProductEnvelope("prod-struts", "CVE-2017-5638", "cpe:2.3:a:apache:struts:*:*:*:*:*:*:*:*", "2.3.5", "2.3.32"),
		// NVD CPE-only Tomcat vulnerability.
		testNVDCVEEnvelope("cve-tomcat", "CVE-2020-1938", 9.8),
		testAffectedProductEnvelope("prod-tomcat", "CVE-2020-1938", "cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*", "8.5.0", "8.5.51"),
		// Unanchored CPE-only product that must still be dropped.
		testNVDCVEEnvelope("cve-orphan", "CVE-2025-0001", 7.5),
		testAffectedProductEnvelope("prod-orphan", "CVE-2025-0001", "cpe:2.3:a:orphanvendor:orphanpkg:1.0:*:*:*:*:*:*:*", "", ""),

		// Legacy repo pom.xml dependencies and declared EOL Java runtime:
		testMavenManifestDepEnvelope("dep-struts", "repo:legacy-java", "org.apache.struts:struts2-core", "2.3.30"),
		testMavenManifestDepEnvelope("dep-seam", "repo:legacy-java", "org.jboss.seam:jboss-seam", "2.3.1.Final"),
		testMavenManifestDepEnvelope("dep-shindig", "repo:legacy-java", "org.apache.shindig:shindig-server", "2.5.2"),
		testJavaRuntimeDeclarationEnvelope("rt-java7", "repo:legacy-java", "1.7.0_80", 7),
		// Contradicting vendor / generic artifacts that must produce ZERO CVE findings:
		testMavenManifestDepEnvelope("dep-collision", "repo:legacy-java", "com.other:struts-utils", "2.3.30"),
		testMavenManifestDepEnvelope("dep-generic", "repo:legacy-java", "com.example:core", "2.3.30"),

		// Two distinct AMI Host SBOMs attached without container image digest:
		testHostSBOMAttachment("att-ami1", "doc-ami-1", "ami", "ami-0legacy123", "attached_verified"),
		testSBOMComponentEnvelope("comp-ami1", "doc-ami-1", "pkg:maven/org.apache.struts/struts2-core@2.3.30", "cpe:2.3:a:apache:struts:2.3.30:*:*:*:*:*:*:*", "pkg:maven/org.apache.struts/struts2-core", "2.3.30"),
		testHostSBOMAttachment("att-ami2", "doc-ami-2", "ami", "ami-0legacy456", "attached_verified"),
		testSBOMComponentEnvelope("comp-ami2", "doc-ami-2", "pkg:maven/org.apache.struts/struts2-core@2.3.30", "cpe:2.3:a:apache:struts:2.3.30:*:*:*:*:*:*:*", "pkg:maven/org.apache.struts/struts2-core", "2.3.30"),
		// Rejected host SBOM attachment must NOT emit findings:
		testHostSBOMAttachment("att-ami-bad", "doc-ami-bad", "ami", "ami-0rejected", "subject_mismatch"),
		testSBOMComponentEnvelope("comp-ami-bad", "doc-ami-bad", "pkg:maven/org.apache.struts/struts2-core@2.3.30", "cpe:2.3:a:apache:struts:2.3.30:*:*:*:*:*:*:*", "pkg:maven/org.apache.struts/struts2-core", "2.3.30"),

		// Fresh EC2 SSM host running Tomcat 8.5.50 + Corretto 11:
		testSSMAppEnv("ssm-app-tomcat", "i-0legacyec2", captureFresh, "apache-tomcat", "8.5.50"),
		testSSMAppEnv("ssm-app-corretto", "i-0legacyec2", captureFresh, "java-11-amazon-corretto", "11.0.20.8.1"),
		testSSMPlatformEnv("ssm-plat-fresh", "i-0legacyec2", captureFresh, obsFresh),
		// Stale EC2 SSM host (>24h capture) must NOT emit vulnerable findings:
		testSSMAppEnv("ssm-app-stale", "i-0staleec2", captureStale, "apache-tomcat", "8.5.50"),
		testSSMPlatformEnv("ssm-plat-stale", "i-0staleec2", captureStale, obsFresh),
	}

	findings := evaluate.BuildSupplyChainImpactFindings(envelopes)
	if len(findings) == 0 {
		t.Fatal("BuildSupplyChainImpactFindings returned 0 findings")
	}

	var sawMavenStruts, sawAMIStruts, sawAMI2Struts, sawSSMTomcat, sawStandaloneSeam, sawStandaloneShindig, sawStandaloneJava7 bool
	for _, f := range findings {
		if f.CVEID == "CVE-2025-0001" {
			t.Fatalf("unexpected unanchored weak_product finding survived: %+v", f)
		}
		if f.PackageName == "com.other:struts-utils" || f.PackageName == "com.example:core" {
			t.Fatalf("anti-collision violated: unrelated Maven coordinate produced finding %+v", f)
		}
		if f.SubjectID == "ami-0rejected" {
			t.Fatalf("rejected host SBOM attachment produced finding: %+v", f)
		}
		if f.HostInstanceID == "i-0staleec2" {
			t.Fatalf("stale SSM host produced finding: %+v", f)
		}
		if f.CVEID == "CVE-2017-5638" && f.RepositoryID == "repo:legacy-java" {
			sawMavenStruts = true
			if f.Confidence != "cpe_exact" {
				t.Errorf("Maven Struts Confidence = %q, want cpe_exact", f.Confidence)
			}
			if f.EOLRisk == nil || f.EOLRisk.Status != "eol" || f.EOLRisk.Product != "struts" {
				t.Errorf("Maven Struts EOLRisk = %+v, want eol struts", f.EOLRisk)
			}
		}
		if f.CVEID == "CVE-2017-5638" && f.SubjectID == "ami-0legacy123" {
			sawAMIStruts = true
			if f.SubjectKind != "ami" || f.RuntimeReachability != "ami_sbom" {
				t.Errorf("AMI SBOM identity = (%q, %q), want (ami, ami_sbom)", f.SubjectKind, f.RuntimeReachability)
			}
		}
		if f.CVEID == "CVE-2017-5638" && f.SubjectID == "ami-0legacy456" {
			sawAMI2Struts = true
		}
		if f.CVEID == "CVE-2020-1938" && f.HostInstanceID == "i-0legacyec2" {
			sawSSMTomcat = true
			if f.Confidence != "cpe_mapped" || f.SubjectKind != "ec2_instance" {
				t.Errorf("SSM Tomcat finding = (%q, %q), want (cpe_mapped, ec2_instance)", f.Confidence, f.SubjectKind)
			}
			if f.EOLRisk == nil || f.EOLRisk.Status != "eol" || f.EOLRisk.Product != "tomcat" {
				t.Errorf("SSM Tomcat EOLRisk = %+v, want eol tomcat", f.EOLRisk)
			}
		}
		if f.CVEID == "" && f.EOLRisk != nil && f.EOLRisk.Product == "seam" && f.RepositoryID == "repo:legacy-java" {
			sawStandaloneSeam = true
			if f.EOLRisk.MaintenanceStatus != "unmaintained" || f.EOLRisk.EOLDate == "" {
				t.Errorf("Seam EOLRisk = %+v, want unmaintained + eol_date", f.EOLRisk)
			}
		}
		if f.CVEID == "" && f.EOLRisk != nil && f.EOLRisk.Product == "shindig" && f.RepositoryID == "repo:legacy-java" {
			sawStandaloneShindig = true
		}
		if f.CVEID == "" && f.EOLRisk != nil && f.EOLRisk.Product == "java" && f.RepositoryID == "repo:legacy-java" {
			sawStandaloneJava7 = true
		}

		// Verify every emitted finding survives typed factschema encode + query decode round-trip!
		typed := writer.SupplyChainImpactTypedPayload(writer.SupplyChainImpactWrite{}, f)
		encoded, err := factschema.EncodeReducerSupplyChainImpactFinding(typed)
		if err != nil {
			t.Fatalf("EncodeReducerSupplyChainImpactFinding(%+v): %v", f.AdvisoryID, err)
		}
		if _, exists := encoded["subject_id"]; exists {
			t.Fatalf("direct typed encode unexpectedly emitted top-level subject_id = %#v", encoded["subject_id"])
		}
		if _, exists := encoded["host_instance_id"]; exists {
			t.Fatalf("direct typed encode unexpectedly emitted top-level host_instance_id = %#v", encoded["host_instance_id"])
		}
		prov, _ := encoded["provenance"].(map[string]any)
		if f.SubjectKind != "" {
			if got, _ := prov["subject_kind"].(string); got != f.SubjectKind {
				t.Fatalf("direct typed encode provenance[subject_kind] = %#v, want %q", prov["subject_kind"], f.SubjectKind)
			}
		} else if _, exists := prov["subject_kind"]; exists {
			t.Fatalf("direct typed encode unexpectedly emitted provenance[subject_kind] = %#v for empty SubjectKind", prov["subject_kind"])
		}
		if f.SubjectID != "" {
			if got, _ := prov["subject_id"].(string); got != f.SubjectID {
				t.Fatalf("direct typed encode provenance[subject_id] = %#v, want %q", prov["subject_id"], f.SubjectID)
			}
		} else if _, exists := prov["subject_id"]; exists {
			t.Fatalf("direct typed encode unexpectedly emitted provenance[subject_id] = %#v for empty SubjectID", prov["subject_id"])
		}
		if f.HostInstanceID != "" {
			if got, _ := prov["host_instance_id"].(string); got != f.HostInstanceID {
				t.Fatalf("direct typed encode provenance[host_instance_id] = %#v, want %q", prov["host_instance_id"], f.HostInstanceID)
			}
		} else if _, exists := prov["host_instance_id"]; exists {
			t.Fatalf("direct typed encode unexpectedly emitted provenance[host_instance_id] = %#v for empty HostInstanceID", prov["host_instance_id"])
		}
		payloadBytes, err := json.Marshal(encoded)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		var decoded struct {
			Provenance struct {
				SubjectKind    string `json:"subject_kind"`
				SubjectID      string `json:"subject_id"`
				HostInstanceID string `json:"host_instance_id"`
				EOLRisk        *struct {
					Status string `json:"status"`
				} `json:"eol_risk"`
			} `json:"provenance"`
		}
		if err := json.Unmarshal(payloadBytes, &decoded); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		if decoded.Provenance.SubjectKind != f.SubjectKind || decoded.Provenance.SubjectID != f.SubjectID || decoded.Provenance.HostInstanceID != f.HostInstanceID {
			t.Errorf("round-trip host/subject lost: got (%q, %q, %q), want (%q, %q, %q)",
				decoded.Provenance.SubjectKind, decoded.Provenance.SubjectID, decoded.Provenance.HostInstanceID, f.SubjectKind, f.SubjectID, f.HostInstanceID)
		}
		if f.EOLRisk != nil && (decoded.Provenance.EOLRisk == nil || decoded.Provenance.EOLRisk.Status != f.EOLRisk.Status) {
			t.Errorf("round-trip EOLRisk lost: encoded=%+v decoded=%+v", f.EOLRisk, decoded.Provenance.EOLRisk)
		}
	}

	if !sawMavenStruts || !sawAMIStruts || !sawAMI2Struts || !sawSSMTomcat || !sawStandaloneSeam || !sawStandaloneShindig || !sawStandaloneJava7 {
		t.Fatalf("missing expected findings: mavenStruts=%v amiStruts=%v ami2Struts=%v ssmTomcat=%v standaloneSeam=%v standaloneShindig=%v standaloneJava7=%v (count=%d)",
			sawMavenStruts, sawAMIStruts, sawAMI2Struts, sawSSMTomcat, sawStandaloneSeam, sawStandaloneShindig, sawStandaloneJava7, len(findings))
	}
}

func TestHybridDigestAndAMISBOMAttachmentRequiresContainerIdentity(t *testing.T) {
	t.Parallel()

	digest := "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	comp := testSBOMComponentEnvelope(
		"comp-hybrid",
		"doc-hybrid",
		"pkg:maven/org.apache.struts/struts2-core@2.3.30",
		"cpe:2.3:a:apache:struts:2.3.30:*:*:*:*:*:*:*",
		"pkg:maven/org.apache.struts/struts2-core",
		"2.3.30",
	)
	att := facts.Envelope{
		FactID:       "att-hybrid",
		ScopeID:      "sbom://doc-hybrid",
		GenerationID: "gen-sbom-1",
		FactKind:     reducercontract.SBOMAttestationAttachmentFactKind,
		ObservedAt:   time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC),
		Payload: map[string]any{
			"document_id":       "doc-hybrid",
			"subject_digest":    digest,
			"subject_kind":      "ami",
			"subject_id":        "ami-hybrid",
			"attachment_status": "attached_verified",
		},
	}

	withoutImg := evaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testNVDCVEEnvelope("cve-struts", "CVE-2017-5638", 10.0),
		testAffectedProductEnvelope("prod-struts", "CVE-2017-5638", "cpe:2.3:a:apache:struts:*:*:*:*:*:*:*:*", "2.3.5", "2.3.32"),
		att,
		comp,
	})
	for _, f := range withoutImg {
		if f.CVEID == "CVE-2017-5638" {
			t.Fatalf("hybrid attachment with subject_digest emitted CVE finding without ContainerImageIdentity: %+v", f)
		}
	}

	withImg := evaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testNVDCVEEnvelope("cve-struts", "CVE-2017-5638", 10.0),
		testAffectedProductEnvelope("prod-struts", "CVE-2017-5638", "cpe:2.3:a:apache:struts:*:*:*:*:*:*:*:*", "2.3.5", "2.3.32"),
		att,
		comp,
		{
			FactID:       "img-hybrid",
			ScopeID:      "oci://ghcr.io/acme/app",
			GenerationID: "gen-oci-1",
			FactKind:     reducercontract.ContainerImageIdentityFactKind,
			ObservedAt:   time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC),
			Payload: map[string]any{
				"digest":        digest,
				"image_ref":     "ghcr.io/acme/app:2.3.30",
				"repository_id": "repo:hybrid-app",
				"status":        "verified",
			},
		},
	})
	var sawImageSBOM bool
	for _, f := range withImg {
		if f.CVEID == "CVE-2017-5638" && f.SubjectDigest == digest {
			sawImageSBOM = true
			if f.RuntimeReachability != "image_sbom" || f.RepositoryID != "repo:hybrid-app" {
				t.Fatalf("hybrid finding = (reach=%q, repo=%q), want (image_sbom, repo:hybrid-app)", f.RuntimeReachability, f.RepositoryID)
			}
		}
	}
	if !sawImageSBOM {
		t.Fatalf("missing image_sbom finding for hybrid attachment with ContainerImageIdentity in %+v", withImg)
	}
}

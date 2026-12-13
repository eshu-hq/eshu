// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	cicdrunv1 "github.com/eshu-hq/eshu/sdk/go/factschema/cicdrun/v1"
	ociregistryv1 "github.com/eshu-hq/eshu/sdk/go/factschema/ociregistry/v1"
	packageregistryv1 "github.com/eshu-hq/eshu/sdk/go/factschema/packageregistry/v1"
	sbomv1 "github.com/eshu-hq/eshu/sdk/go/factschema/sbom/v1"
)

// supplyChainAdditiveFields lists, per existing schema file, the optional
// fields eshu-sdk#110 adds. Each must appear in the schema's properties,
// accept JSON null, and stay out of "required", so payloads from older
// collectors keep validating.
var supplyChainAdditiveFields = map[string][]string{
	"oci_registry.image_manifest.v1.schema.json": {
		"annotations", "subject", "os", "architecture", "variant", "created",
		"licenses", "vendor", "base_image_name", "base_image_digest",
		"source_repository", "source_revision",
	},
	"oci_registry.image_index.v1.schema.json": {
		"annotations", "subject", "created", "licenses", "vendor",
		"base_image_name", "base_image_digest", "source_repository",
		"source_revision", "platform_manifests",
	},
	"oci_registry.image_descriptor.v1.schema.json": {
		"annotations", "subject", "os", "architecture", "variant",
	},
	"ci.run.v1.schema.json": {
		"workflow_id", "workflow_path", "triggering_actor", "head_commit",
		"pull_requests", "referenced_workflows",
	},
	"ci.deployment_event.v1.schema.json": {"provider_repository_id"},
	"attestation.signature_verification.v1.schema.json": {
		"dsse_envelope_verified", "verifier_identity", "issuer",
		"subject_alternative_name", "rekor_log_index", "rekor_log_id",
		"rekor_integrated_time", "transparency_log_verified",
	},
	"package_registry.package.v1.schema.json":         {"licenses", "maintainers"},
	"package_registry.package_version.v1.schema.json": {"licenses", "attestations_present"},
}

func TestSupplyChainAdditiveFieldsAreOptionalAndNullable(t *testing.T) {
	t.Parallel()

	for file, fields := range supplyChainAdditiveFields {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			raw, err := os.ReadFile(filepath.Join("schema", file))
			if err != nil {
				t.Fatalf("read schema: %v", err)
			}
			var schema struct {
				Required   []string                  `json:"required"`
				Properties map[string]map[string]any `json:"properties"`
			}
			if err := json.Unmarshal(raw, &schema); err != nil {
				t.Fatalf("unmarshal schema: %v", err)
			}
			required := map[string]struct{}{}
			for _, name := range schema.Required {
				required[name] = struct{}{}
			}
			for _, field := range fields {
				prop, ok := schema.Properties[field]
				if !ok {
					t.Fatalf("schema/%s has no property %q", file, field)
				}
				if _, isRequired := required[field]; isRequired {
					t.Fatalf("schema/%s requires additive field %q; additive fields must stay optional", file, field)
				}
				if !typeAcceptsNull(prop["type"]) {
					t.Fatalf("schema/%s property %q type = %v, want it to accept null", file, field, prop["type"])
				}
			}
		})
	}
}

func TestOCIManifestAndIndexProvenanceRoundTrip(t *testing.T) {
	t.Parallel()

	subject := ociregistryv1.Descriptor{Digest: scanningStr("sha256:aaaa"), MediaType: scanningStr("application/vnd.oci.image.manifest.v1+json")}
	manifest := ociregistryv1.ImageManifest{
		RepositoryID:     "oci-registry://ghcr.io/eshu-hq/eshu",
		Digest:           "sha256:bbbb",
		Annotations:      map[string]string{ociregistryv1.AnnotationSource: "https://github.com/eshu-hq/eshu"},
		Subject:          &subject,
		OS:               scanningStr("linux"),
		Architecture:     scanningStr("arm64"),
		Variant:          scanningStr("v8"),
		Created:          scanningStr("2026-12-01T10:00:00Z"),
		Licenses:         scanningStr("MIT"),
		Vendor:           scanningStr("eshu-hq"),
		BaseImageName:    scanningStr("docker.io/library/alpine:3.21"),
		BaseImageDigest:  scanningStr("sha256:cccc"),
		SourceRepository: scanningStr("https://github.com/eshu-hq/eshu"),
		SourceRevision:   scanningStr("0123456789abcdef0123456789abcdef01234567"),
	}
	payload, err := EncodeOCIImageManifest(manifest)
	if err != nil {
		t.Fatalf("EncodeOCIImageManifest() error = %v", err)
	}
	gotManifest, err := DecodeOCIImageManifest(Envelope{SchemaVersion: "1.0.0", Payload: payload})
	if err != nil {
		t.Fatalf("DecodeOCIImageManifest() error = %v", err)
	}
	if !reflect.DeepEqual(gotManifest, manifest) {
		t.Fatalf("manifest round trip mismatch\n got: %#v\nwant: %#v", gotManifest, manifest)
	}

	index := ociregistryv1.ImageIndex{
		RepositoryID:     "oci-registry://ghcr.io/eshu-hq/eshu",
		Digest:           "sha256:dddd",
		Annotations:      map[string]string{ociregistryv1.AnnotationRevision: "0123456789abcdef0123456789abcdef01234567"},
		Subject:          &subject,
		Created:          scanningStr("2026-12-01T10:00:00Z"),
		Licenses:         scanningStr("MIT"),
		Vendor:           scanningStr("eshu-hq"),
		BaseImageName:    scanningStr("docker.io/library/alpine:3.21"),
		BaseImageDigest:  scanningStr("sha256:cccc"),
		SourceRepository: scanningStr("https://github.com/eshu-hq/eshu"),
		SourceRevision:   scanningStr("0123456789abcdef0123456789abcdef01234567"),
		PlatformManifests: []ociregistryv1.PlatformManifest{{
			Digest:           scanningStr("sha256:bbbb"),
			MediaType:        scanningStr("application/vnd.oci.image.manifest.v1+json"),
			OS:               scanningStr("linux"),
			Architecture:     scanningStr("arm64"),
			Variant:          scanningStr("v8"),
			OSVersion:        scanningStr("10.0.17763.1040"),
			ConfigDigest:     scanningStr("sha256:eeee"),
			Created:          scanningStr("2026-12-01T10:00:00Z"),
			BaseImageName:    scanningStr("docker.io/library/alpine:3.21"),
			BaseImageDigest:  scanningStr("sha256:cccc"),
			SourceRepository: scanningStr("https://github.com/eshu-hq/eshu"),
			SourceRevision:   scanningStr("0123456789abcdef0123456789abcdef01234567"),
		}},
	}
	payload, err = EncodeOCIImageIndex(index)
	if err != nil {
		t.Fatalf("EncodeOCIImageIndex() error = %v", err)
	}
	gotIndex, err := DecodeOCIImageIndex(Envelope{SchemaVersion: "1.0.0", Payload: payload})
	if err != nil {
		t.Fatalf("DecodeOCIImageIndex() error = %v", err)
	}
	if !reflect.DeepEqual(gotIndex, index) {
		t.Fatalf("index round trip mismatch\n got: %#v\nwant: %#v", gotIndex, index)
	}

	descriptor := ociregistryv1.ImageDescriptor{
		RepositoryID: "oci-registry://ghcr.io/eshu-hq/eshu",
		Digest:       "sha256:ffff",
		Annotations:  map[string]string{ociregistryv1.AnnotationCreated: "2026-12-01T10:00:00Z"},
		Subject:      &subject,
		OS:           scanningStr("linux"),
		Architecture: scanningStr("amd64"),
		Variant:      scanningStr(""),
	}
	payload, err = EncodeOCIImageDescriptor(descriptor)
	if err != nil {
		t.Fatalf("EncodeOCIImageDescriptor() error = %v", err)
	}
	gotDescriptor, err := DecodeOCIImageDescriptor(Envelope{SchemaVersion: "1.0.0", Payload: payload})
	if err != nil {
		t.Fatalf("DecodeOCIImageDescriptor() error = %v", err)
	}
	if !reflect.DeepEqual(gotDescriptor, descriptor) {
		t.Fatalf("descriptor round trip mismatch\n got: %#v\nwant: %#v", gotDescriptor, descriptor)
	}
}

func TestCICDRunAndDeploymentEventAdditiveRoundTrip(t *testing.T) {
	t.Parallel()

	run := cicdrunv1.Run{
		Provider:        "github_actions",
		RunID:           "123",
		WorkflowID:      scanningStr("456"),
		WorkflowPath:    scanningStr(".github/workflows/ci.yml"),
		TriggeringActor: scanningStr("octocat"),
		HeadCommit: &cicdrunv1.HeadCommit{
			SHA:           scanningStr("0123456789abcdef0123456789abcdef01234567"),
			TreeID:        scanningStr("89abcdef0123456789abcdef0123456789abcdef"),
			Timestamp:     scanningStr("2026-12-01T10:00:00Z"),
			AuthorName:    scanningStr("Octo Cat"),
			CommitterName: scanningStr("GitHub"),
		},
		PullRequests: []cicdrunv1.PullRequestRef{{
			Number:                scanningInt64(12),
			ProviderPullRequestID: scanningStr("987654"),
			URL:                   scanningStr("https://api.github.com/repos/eshu-hq/eshu/pulls/12"),
			HeadRef:               scanningStr("feature"),
			HeadSHA:               scanningStr("0123456789abcdef0123456789abcdef01234567"),
			BaseRef:               scanningStr("main"),
			BaseSHA:               scanningStr("fedcba9876543210fedcba9876543210fedcba98"),
		}},
		ReferencedWorkflows: []cicdrunv1.ReferencedWorkflow{{
			Path: scanningStr("eshu-hq/shared/.github/workflows/build.yml@v1"),
			SHA:  scanningStr("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"),
			Ref:  scanningStr("refs/tags/v1"),
		}},
	}
	payload, err := EncodeCICDRun(run)
	if err != nil {
		t.Fatalf("EncodeCICDRun() error = %v", err)
	}
	gotRun, err := DecodeCICDRun(Envelope{SchemaVersion: "1.0.0", Payload: payload})
	if err != nil {
		t.Fatalf("DecodeCICDRun() error = %v", err)
	}
	if !reflect.DeepEqual(gotRun, run) {
		t.Fatalf("run round trip mismatch\n got: %#v\nwant: %#v", gotRun, run)
	}

	event := cicdrunv1.DeploymentEvent{
		Provider:             "github_actions",
		DeploymentID:         "1",
		Environment:          "production",
		SHA:                  "0123456789abcdef0123456789abcdef01234567",
		RepositoryID:         scanningStr("repository:r_0123abcd"),
		ProviderRepositoryID: scanningStr("github.com/eshu-hq/eshu"),
	}
	payload, err = EncodeCICDDeploymentEvent(event)
	if err != nil {
		t.Fatalf("EncodeCICDDeploymentEvent() error = %v", err)
	}
	gotEvent, err := DecodeCICDDeploymentEvent(Envelope{SchemaVersion: "1.0.0", Payload: payload})
	if err != nil {
		t.Fatalf("DecodeCICDDeploymentEvent() error = %v", err)
	}
	if !reflect.DeepEqual(gotEvent, event) {
		t.Fatalf("deployment event round trip mismatch\n got: %#v\nwant: %#v", gotEvent, event)
	}
}

func TestSignatureVerificationSigstoreRoundTrip(t *testing.T) {
	t.Parallel()

	want := sbomv1.SignatureVerification{
		StatementID:             "statement-1",
		DSSEEnvelopeVerified:    scanningBool(true),
		VerifierIdentity:        scanningStr("https://github.com/eshu-hq/eshu/.github/workflows/release.yml@refs/tags/v1.0.0"),
		Issuer:                  scanningStr("https://token.actions.githubusercontent.com"),
		SubjectAlternativeName:  scanningStr("https://github.com/eshu-hq/eshu/.github/workflows/release.yml@refs/tags/v1.0.0"),
		RekorLogIndex:           scanningInt64(123456789),
		RekorLogID:              scanningStr("c0d23d6ad406973f9559f3ba2d1ca01f84147d8ffc5b8445c224f98b9591801d"),
		RekorIntegratedTime:     scanningStr("2026-12-01T10:00:00Z"),
		TransparencyLogVerified: scanningBool(true),
	}
	payload, err := EncodeAttestationSignatureVerification(want)
	if err != nil {
		t.Fatalf("EncodeAttestationSignatureVerification() error = %v", err)
	}
	got, err := DecodeAttestationSignatureVerification(Envelope{SchemaVersion: "1.0.0", Payload: payload})
	if err != nil {
		t.Fatalf("DecodeAttestationSignatureVerification() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip mismatch\n got: %#v\nwant: %#v", got, want)
	}
}

func TestPackageRegistryAdditiveRoundTrip(t *testing.T) {
	t.Parallel()

	pkg := packageregistryv1.Package{
		PackageID:   "package://npm/registry.npmjs.org/left-pad",
		Licenses:    []string{"MIT"},
		Maintainers: []string{"stevemao"},
	}
	payload, err := EncodePackageRegistryPackage(pkg)
	if err != nil {
		t.Fatalf("EncodePackageRegistryPackage() error = %v", err)
	}
	gotPkg, err := DecodePackageRegistryPackage(Envelope{SchemaVersion: "1.0.0", Payload: payload})
	if err != nil {
		t.Fatalf("DecodePackageRegistryPackage() error = %v", err)
	}
	if !reflect.DeepEqual(gotPkg, pkg) {
		t.Fatalf("package round trip mismatch\n got: %#v\nwant: %#v", gotPkg, pkg)
	}

	version := packageregistryv1.PackageVersion{
		PackageID:           "package://npm/registry.npmjs.org/left-pad",
		VersionID:           "package-version://npm/registry.npmjs.org/left-pad@1.3.0",
		Version:             "1.3.0",
		PublishedAt:         scanningStr("2018-04-09T00:00:00Z"),
		Licenses:            []string{"MIT"},
		AttestationsPresent: scanningBool(false),
	}
	payload, err = EncodePackageRegistryPackageVersion(version)
	if err != nil {
		t.Fatalf("EncodePackageRegistryPackageVersion() error = %v", err)
	}
	gotVersion, err := DecodePackageRegistryPackageVersion(Envelope{SchemaVersion: "1.0.0", Payload: payload})
	if err != nil {
		t.Fatalf("DecodePackageRegistryPackageVersion() error = %v", err)
	}
	if !reflect.DeepEqual(gotVersion, version) {
		t.Fatalf("version round trip mismatch\n got: %#v\nwant: %#v", gotVersion, version)
	}
}

// TestSupplyChainLegacyPayloadsStillDecode proves a payload from a collector
// that predates eshu-sdk#110 (no additive keys at all) decodes with every new
// field nil, and that an explicit JSON null for a new field decodes as absent.
func TestSupplyChainLegacyPayloadsStillDecode(t *testing.T) {
	t.Parallel()

	manifest, err := DecodeOCIImageManifest(Envelope{SchemaVersion: "1.0.0", Payload: map[string]any{
		"repository_id": "oci-registry://ghcr.io/eshu-hq/eshu",
		"digest":        "sha256:bbbb",
		"annotations":   nil,
		"subject":       nil,
	}})
	if err != nil {
		t.Fatalf("legacy manifest error = %v", err)
	}
	if manifest.Annotations != nil || manifest.Subject != nil || manifest.BaseImageDigest != nil {
		t.Fatalf("legacy manifest decoded additive fields: %#v", manifest)
	}

	run, err := DecodeCICDRun(Envelope{SchemaVersion: "1.0.0", Payload: map[string]any{
		"provider": "github_actions",
		"run_id":   "123",
	}})
	if err != nil {
		t.Fatalf("legacy run error = %v", err)
	}
	if run.HeadCommit != nil || run.PullRequests != nil || run.ReferencedWorkflows != nil {
		t.Fatalf("legacy run decoded additive fields: %#v", run)
	}

	verification, err := DecodeAttestationSignatureVerification(Envelope{SchemaVersion: "1.0.0", Payload: map[string]any{
		"statement_id": "statement-1",
	}})
	if err != nil {
		t.Fatalf("legacy verification error = %v", err)
	}
	if verification.DSSEEnvelopeVerified != nil || verification.RekorLogIndex != nil {
		t.Fatalf("legacy verification decoded additive fields: %#v", verification)
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionconformance

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
	"gopkg.in/yaml.v3"

	"github.com/eshu-hq/eshu/go/internal/component"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

const (
	awsSatelliteComponentID    = "collector-aws-cloud"
	awsSatelliteVersion        = "0.1.0"
	awsSatelliteCollectorKind  = "aws"
	awsSatellitePublisher      = "eshu-hq"
	awsSatelliteCompatibleCore = ">=0.0.5 <0.2.0"
	awsSatellitePlatform       = "linux/amd64"
	awsSatelliteMetricsPrefix  = "eshu_collector_aws_cloud_"
	awsSatelliteImageRef       = "ghcr.io/eshu-hq/eshu-collector-aws-cloud@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

func awsSatelliteEmittedKinds() []string {
	kinds := append([]string{}, cloud.AWSFactKinds()...)
	kinds = append(kinds, cloud.EC2InstancePostureFactKinds()...)
	kinds = append(kinds, cloud.S3BucketPostureFactKinds()...)
	kinds = append(kinds, cloud.RDSPostureFactKinds()...)
	kinds = append(kinds, cloud.S3ExternalPrincipalGrantFactKinds()...)
	kinds = append(kinds, cloud.SSMHostFactKinds()...)
	return kinds
}

func awsSatelliteSchemaVersion(kind string) (string, error) {
	resolvers := []func(string) (string, bool){
		cloud.AWSSchemaVersion,
		cloud.EC2InstancePostureSchemaVersion,
		cloud.S3BucketPostureSchemaVersion,
		cloud.RDSPostureSchemaVersion,
		cloud.S3ExternalPrincipalGrantSchemaVersion,
		cloud.SSMHostSchemaVersion,
	}
	for _, resolve := range resolvers {
		if version, ok := resolve(kind); ok {
			return version, nil
		}
	}
	return "", fmt.Errorf("aws satellite has no schema version for fact kind %q", kind)
}

func awsSatelliteManifestFor(imageRef string) (component.Manifest, error) {
	artifact := component.Artifact{Platform: awsSatellitePlatform, Image: imageRef}
	if err := artifact.Validate(); err != nil {
		return component.Manifest{}, fmt.Errorf("aws satellite artifact: %w", err)
	}
	kinds := awsSatelliteEmittedKinds()
	families := make([]component.FactFamily, 0, len(kinds))
	seenPhases := make(map[string]struct{}, len(kinds))
	for _, kind := range kinds {
		version, err := awsSatelliteSchemaVersion(kind)
		if err != nil {
			return component.Manifest{}, err
		}
		schemaRef := ""
		if _, ok := fixturepack.SchemaFor(kind); ok {
			schemaRef = kind
		}
		families = append(families, component.FactFamily{
			Kind:             kind,
			PayloadSchemaRef: schemaRef,
			SchemaVersions:   []string{version},
			SourceConfidence: []string{facts.SourceConfidenceReported},
		})
		entry, ok := facts.FactKindRegistryEntryFor(kind)
		if !ok {
			return component.Manifest{}, fmt.Errorf("aws satellite fact kind %q has no registry entry", kind)
		}
		seenPhases[entry.ReducerDomain] = struct{}{}
	}
	phases := make([]string, 0, len(seenPhases))
	for phase := range seenPhases {
		phases = append(phases, phase)
	}
	sort.Strings(phases)
	return component.Manifest{
		APIVersion: "eshu.dev/v1alpha1",
		Kind:       "ComponentPackage",
		Metadata: component.Metadata{
			ID:        awsSatelliteComponentID,
			Name:      "AWS cloud collector",
			Publisher: awsSatellitePublisher,
			Version:   awsSatelliteVersion,
		},
		Spec: component.Spec{
			CompatibleCore: awsSatelliteCompatibleCore,
			ComponentType:  component.ComponentTypeCollector,
			CollectorKinds: []string{awsSatelliteCollectorKind},
			Runtime: component.RuntimeContract{
				SDKProtocol: component.CollectorSDKProtocolV1Alpha1,
				Adapter:     component.RuntimeAdapterOCI,
			},
			Artifacts:    []component.Artifact{artifact},
			EmittedFacts: families,
			ConsumerContracts: component.ConsumerContracts{
				Reducer: component.ReducerContract{Phases: phases},
			},
			Telemetry: component.Telemetry{MetricsPrefix: awsSatelliteMetricsPrefix},
		},
	}, nil
}

func awsSatelliteRequiredGrants(manifest component.Manifest) []component.ProducerGrant {
	grants := make([]component.ProducerGrant, 0, len(manifest.Spec.EmittedFacts))
	for _, family := range manifest.Spec.EmittedFacts {
		grants = append(grants, component.ProducerGrant{
			ProducerID:     manifest.Metadata.ID,
			Version:        manifest.Metadata.Version,
			Kind:           family.Kind,
			SchemaVersions: append([]string(nil), family.SchemaVersions...),
			Scope:          awsSatelliteCollectorKind,
			ExpiresAt:      time.Date(2030, time.January, 1, 0, 0, 0, 0, time.UTC),
		})
	}
	return grants
}

// writeSatelliteManifest writes the typed AWS satellite manifest to a temp
// path so the host loaders (inspect/verify/conform/install) judge the same
// document the satellite publishes.
func writeSatelliteManifest(t *testing.T) string {
	t.Helper()

	manifest, err := awsSatelliteManifestFor(awsSatelliteImageRef)
	if err != nil {
		t.Fatalf("awsSatelliteManifestFor() error = %v", err)
	}
	raw, err := yaml.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal satellite manifest: %v", err)
	}
	path := filepath.Join(t.TempDir(), "aws-satellite.yaml")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write satellite manifest: %v", err)
	}
	return path
}

// installSatelliteActivation records the satellite's required grants,
// verifies, installs, and enables one claims-enabled instance, mirroring
// the chart reconcile state production activation uses.
func installSatelliteActivation(t *testing.T, home string) {
	t.Helper()

	manifestPath := writeSatelliteManifest(t)
	manifest, err := awsSatelliteManifestFor(awsSatelliteImageRef)
	if err != nil {
		t.Fatalf("awsSatelliteManifestFor() error = %v", err)
	}
	registry := component.NewRegistry(home)
	for _, grant := range awsSatelliteRequiredGrants(manifest) {
		if err := registry.RecordGrant(grant); err != nil {
			t.Fatalf("RecordGrant(%q) error = %v", grant.Kind, err)
		}
	}
	policy := component.Policy{
		Mode:              component.TrustModeAllowlist,
		AllowedIDs:        []string{manifest.Metadata.ID},
		AllowedPublishers: []string{manifest.Metadata.Publisher},
		CoreVersion:       "v0.1.0",
	}
	verification := policy.VerifyWithGrants(context.Background(), manifest, awsSatelliteRequiredGrants(manifest))
	if !verification.Allowed {
		t.Fatalf("VerifyWithGrants() Allowed = false, want true: %s", verification.Reason)
	}
	if _, err := registry.Install(manifestPath, verification); err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	configPath := filepath.Join(home, "aws-satellite.yaml")
	if err := os.WriteFile(configPath, []byte("process:\n  command: /usr/local/bin/collector\n"), 0o600); err != nil {
		t.Fatalf("write activation config: %v", err)
	}
	if _, err := registry.Enable(manifest.Metadata.ID, component.Activation{
		InstanceID:    "aws-primary",
		Mode:          "scheduled",
		ClaimsEnabled: true,
		ConfigPath:    configPath,
	}); err != nil {
		t.Fatalf("Enable() error = %v", err)
	}
}

// TestSatelliteActivationAdmitsGrantedManifest proves the activation loader
// admits the installed AWS satellite manifest under its live producer
// grants: all seventeen core-owned kinds resolve, so the planner can build
// the aws collector instance.
func TestSatelliteActivationAdmitsGrantedManifest(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	installSatelliteActivation(t, home)

	manifest, err := component.NewRegistry(home).LoadInstalledManifestForActivation(awsSatelliteComponentID, awsSatelliteVersion)
	if err != nil {
		t.Fatalf("LoadInstalledManifestForActivation() error = %v, want nil", err)
	}
	if got, want := len(manifest.Spec.EmittedFacts), 17; got != want {
		t.Fatalf("EmittedFacts = %d, want %d", got, want)
	}
	if got, want := manifest.Spec.CollectorKinds, []string{"aws"}; len(got) != 1 || got[0] != want[0] {
		t.Fatalf("CollectorKinds = %v, want %v", got, want)
	}
}

// TestSatelliteInspectFailsClosedWithoutGrants is the issue #8909
// acceptance for the satellite: with no producer grants recorded, the
// granted-manifest loader (inspect/verify/conform path) rejects the
// satellite manifest with the existing core-owned error.
func TestSatelliteInspectFailsClosedWithoutGrants(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	manifestPath := writeSatelliteManifest(t)
	_, _, err := component.NewRegistry(home).LoadGrantedManifestAt(manifestPath, time.Now().UTC())
	if err == nil {
		t.Fatal("LoadGrantedManifestAt() error = nil, want fail-closed without grants")
	}
	if !strings.Contains(err.Error(), "core-owned") {
		t.Fatalf("LoadGrantedManifestAt() error = %q, want the core-owned denial", err)
	}
}

// TestSatelliteInstallFailsClosedWithoutGrants proves activation cannot be
// reached without grants either: verification denies the manifest and the
// install refuses the denied verification.
func TestSatelliteInstallFailsClosedWithoutGrants(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	manifestPath := writeSatelliteManifest(t)
	manifest, err := awsSatelliteManifestFor(awsSatelliteImageRef)
	if err != nil {
		t.Fatalf("awsSatelliteManifestFor() error = %v", err)
	}
	registry := component.NewRegistry(home)
	policy := component.Policy{
		Mode:              component.TrustModeAllowlist,
		AllowedIDs:        []string{manifest.Metadata.ID},
		AllowedPublishers: []string{manifest.Metadata.Publisher},
		CoreVersion:       "v0.1.0",
	}
	verification := policy.VerifyWithGrants(context.Background(), manifest, nil)
	if verification.Allowed {
		t.Fatal("VerifyWithGrants() Allowed = true, want denial without grants")
	}
	if _, err := registry.Install(manifestPath, verification); err == nil {
		t.Fatal("Install() error = nil, want refusal of the denied verification")
	}
}

// satelliteFixtureKinds are the emitted kinds the pinned SDK fixture pack
// ships schemas and example payloads for, plus the schema-less
// aws_tag_observation whose payloads ride unvalidated. The aws_ssm_host
// pair rides validated: the rc.30 pack ships their schemas (see
// TestSatelliteConformPassesWithSSMPackSchemas).
func satelliteFixtureKinds() []string {
	return []string{
		"aws_resource", "aws_relationship", "aws_dns_record",
		"aws_image_reference", "aws_security_group_rule", "aws_iam_permission",
		"aws_resource_policy_permission", "aws_warning", "aws_service_attempt",
		"ec2_instance_posture", "s3_bucket_posture", "rds_instance_posture",
		"s3_external_principal_grant", "aws_ssm_host_application",
		"aws_ssm_host_platform", "aws_tag_observation",
	}
}

// satelliteResult builds one complete SDK result claiming every
// fixture-provable satellite kind with schema-valid payloads.
func satelliteResult(t *testing.T) sdkcollector.Result {
	t.Helper()

	result := validConformanceResult()
	result.Claim.ComponentID = awsSatelliteComponentID
	result.Claim.InstanceID = "aws-primary"
	result.Claim.CollectorKind = "aws"
	result.Claim.SourceSystem = awsSatelliteComponentID
	result.Claim.Scope = sdkcollector.Scope{ID: "component:aws-primary", Kind: "component"}
	result.Claim.ConfigHandle = "component-config:aws"
	result.Facts = make([]sdkcollector.Fact, 0, len(satelliteFixtureKinds()))
	for _, kind := range satelliteFixtureKinds() {
		payload, ok := fixturepack.ValidPayload(kind)
		if !ok {
			payload = map[string]any{"observation": "tag-snapshot-" + kind}
		}
		result.Facts = append(result.Facts, sdkcollector.Fact{
			Kind:             kind,
			SchemaVersion:    "1.0.0",
			StableKey:        "aws:satellite:" + kind,
			SourceConfidence: sdkcollector.SourceConfidenceReported,
			ObservedAt:       result.Generation.ObservedAt,
			SourceRef: sdkcollector.SourceRef{
				SourceSystem: awsSatelliteComponentID,
				ScopeID:      "component:aws-primary",
				GenerationID: result.Generation.ID,
				FactKey:      "aws:satellite:" + kind,
				URI:          "component://aws/" + kind + "/1",
				RecordID:     "satellite-fact",
			},
			Payload: payload,
		})
	}
	return result
}

// TestSatelliteConformPassesWithSSMPackSchemas proves the satellite
// manifest conforms end to end now that the pinned SDK fixture pack ships
// payload schemas for the aws_ssm_host pair: manifest-level grant admission
// succeeds (no core-owned, tuple, or phase finding), every emitted kind
// carries a trusted payload-schema ref, and the schema-valid fixture result
// covering the whole emitted surface validates clean.
func TestSatelliteConformPassesWithSSMPackSchemas(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	manifest, err := awsSatelliteManifestFor(awsSatelliteImageRef)
	if err != nil {
		t.Fatalf("awsSatelliteManifestFor() error = %v", err)
	}
	registry := component.NewRegistry(home)
	for _, grant := range awsSatelliteRequiredGrants(manifest) {
		if err := registry.RecordGrant(grant); err != nil {
			t.Fatalf("RecordGrant(%q) error = %v", grant.Kind, err)
		}
	}

	report, err := Run(context.Background(), Request{
		ManifestPath:  writeSatelliteManifest(t),
		FixturePaths:  []string{writeConformanceFixture(t, satelliteResult(t))},
		Mode:          ModeFixture,
		ComponentHome: home,
	})
	if err != nil {
		t.Fatalf("Run() error = %v, want StatusPassed with the SSM pack schemas present; findings: %#v", err, report.Findings)
	}
	if report.Status != StatusPassed {
		t.Fatalf("report.Status = %q, want %q; findings: %#v", report.Status, StatusPassed, report.Findings)
	}
	if len(report.Findings) != 0 {
		t.Fatalf("report.Findings = %#v, want none", report.Findings)
	}
}

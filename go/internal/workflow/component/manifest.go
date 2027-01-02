// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package component owns Eshu component package manifests and local install
// metadata.
package component

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"golang.org/x/mod/semver"
	"gopkg.in/yaml.v3"

	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

const (
	manifestAPIVersion = "eshu.dev/v1alpha1"
	manifestKind       = "ComponentPackage"

	// ComponentTypeCollector identifies a component that emits Eshu facts from
	// an external source of truth.
	ComponentTypeCollector = "collector"
	// ComponentTypeRulePack identifies a digest-pinned correlation rule pack
	// that consumes facts and declares graph intents. Index membership is
	// discovery-only and never a runtime trust grant.
	ComponentTypeRulePack = "rule-pack"
	// ComponentTypeReducer identifies the reserved Tier-3 reducer plugin
	// type. Reducer plugins run through the reducer extension host under
	// operator-recorded grants; manifests that declare this type still fail
	// closed here until the package install path for reducers ships.
	ComponentTypeReducer = "reducer"
	// CorrelationDSLConformanceSchema is the required conformance proof
	// schema for rule-pack components.
	CorrelationDSLConformanceSchema = "correlation-dsl"
	// CollectorSDKProtocolV1Alpha1 identifies the first out-of-tree collector
	// SDK wire protocol supported by component manifests.
	CollectorSDKProtocolV1Alpha1 = "collector-sdk/v1alpha1"
	// CollectorSDKProtocolV1Alpha2 identifies the second out-of-tree
	// collector SDK wire protocol. Activation parsing admits an explicitly
	// configured alpha2 value without changing the v1alpha1 default.
	CollectorSDKProtocolV1Alpha2 = "collector-sdk/v1alpha2"
	// CollectorSDKProtocolV1Alpha3 identifies the third out-of-tree
	// collector SDK wire protocol with versioned multi-call pagination.
	// Activation admits it only when explicitly configured; the v1alpha1
	// default is unchanged.
	CollectorSDKProtocolV1Alpha3 = "collector-sdk/v1alpha3"
	// CollectorSDKProtocolV1Alpha4 identifies the fourth out-of-tree
	// collector SDK wire protocol with NDJSON streaming over stdio.
	// Activation admits it only when explicitly configured; the v1alpha1
	// default is unchanged.
	CollectorSDKProtocolV1Alpha4 = "collector-sdk/v1alpha4"
	// RuntimeAdapterOCI identifies a digest-pinned OCI artifact launched by a
	// core-owned extension host.
	RuntimeAdapterOCI = "oci"
	// RuntimeAdapterProcess identifies a local process adapter used only by
	// explicit host wiring.
	RuntimeAdapterProcess = "process"
)

var (
	identifierPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*[a-z0-9]$|^[a-z0-9]$`)
	artifactDigestPattern = regexp.MustCompile(`@sha256:[A-Fa-f0-9]{64}$`)
)

// Manifest is the top-level component package document.
type Manifest struct {
	APIVersion string   `yaml:"apiVersion" json:"apiVersion"`
	Kind       string   `yaml:"kind" json:"kind"`
	Metadata   Metadata `yaml:"metadata" json:"metadata"`
	Spec       Spec     `yaml:"spec" json:"spec"`
}

// Metadata identifies one component package.
type Metadata struct {
	ID        string `yaml:"id" json:"id"`
	Name      string `yaml:"name" json:"name"`
	Publisher string `yaml:"publisher" json:"publisher"`
	Version   string `yaml:"version" json:"version"`
}

// Spec declares runtime compatibility and component-owned surfaces.
type Spec struct {
	CompatibleCore    string            `yaml:"compatibleCore" json:"compatibleCore"`
	ComponentType     string            `yaml:"componentType" json:"componentType"`
	CollectorKinds    []string          `yaml:"collectorKinds" json:"collectorKinds"`
	Runtime           RuntimeContract   `yaml:"runtime" json:"runtime"`
	Artifacts         []Artifact        `yaml:"artifacts" json:"artifacts"`
	EmittedFacts      []FactFamily      `yaml:"emittedFacts" json:"emittedFacts"`
	ConsumedFacts     []ConsumedFact    `yaml:"consumedFacts,omitempty" json:"consumedFacts,omitempty"`
	EmittedGraph      EmittedGraph      `yaml:"emittedGraph,omitempty" json:"emittedGraph,omitempty"`
	Conformance       ConformanceProof  `yaml:"conformance,omitempty" json:"conformance,omitempty"`
	ConsumerContracts ConsumerContracts `yaml:"consumerContracts" json:"consumerContracts"`
	Telemetry         Telemetry         `yaml:"telemetry" json:"telemetry"`
	// Quotas declares the component author's per-component governance
	// bounds (#8471). Absent means unlimited; the operator override
	// (Quota.Resolve) wins per field.
	Quotas Quota `yaml:"quotas,omitempty" json:"quotas,omitempty"`
}

// RuntimeContract declares the public SDK protocol and host adapter a
// component expects before it can become claim-capable.
type RuntimeContract struct {
	SDKProtocol string `yaml:"sdkProtocol" json:"sdkProtocol"`
	Adapter     string `yaml:"adapter" json:"adapter"`
}

// Artifact points at one runnable component artifact.
type Artifact struct {
	Platform string `yaml:"platform" json:"platform"`
	Image    string `yaml:"image" json:"image"`
}

// FactFamily declares one emitted fact kind, schema versions, and source
// confidence values.
type FactFamily struct {
	Kind             string   `yaml:"kind" json:"kind"`
	PayloadSchemaRef string   `yaml:"payloadSchemaRef,omitempty" json:"payloadSchemaRef,omitempty"`
	SchemaVersions   []string `yaml:"schemaVersions" json:"schemaVersions"`
	SourceConfidence []string `yaml:"sourceConfidence" json:"sourceConfidence"`
}

// ConsumerContracts declares downstream runtime contracts required by the
// emitted fact kinds.
type ConsumerContracts struct {
	Reducer ReducerContract `yaml:"reducer" json:"reducer"`
}

// ReducerContract declares reducer phases expected by a component.
type ReducerContract struct {
	Phases []string `yaml:"phases" json:"phases"`
}

// Telemetry declares component-owned telemetry surfaces.
type Telemetry struct {
	MetricsPrefix string `yaml:"metricsPrefix" json:"metricsPrefix"`
}

// LoadManifest loads and validates a component package manifest without
// producer-grant context: core-owned fact kinds are always rejected here.
// Registry flows that consult durable grants use loadManifest with state
// grants instead, and read-only home-aware commands use
// Registry.LoadGrantedManifest.
func LoadManifest(path string) (Manifest, error) {
	return loadManifest(path, nil)
}

// LoadManifestWithGrants loads and validates a manifest, honoring the given
// core-issued producer grants for core-owned fact kinds. Home-aware flows
// (CLI install) pass the registry's durable grants so grant-first-then-
// install resolves; every other caller uses LoadManifest and stays
// fail-closed.
func LoadManifestWithGrants(path string, grants []ProducerGrant) (Manifest, error) {
	return loadManifest(path, grants)
}

// loadManifest loads and validates a manifest, honoring the given
// core-issued producer grants for core-owned fact kinds.
func loadManifest(path string, grants []ProducerGrant) (Manifest, error) {
	return loadManifestObserved(path, grants, nil, "")
}

// loadManifestObserved is loadManifest that also reports the producer-grant
// decisions for the manifest's core-owned fact kinds to observer at stage.
// Decisions are reported once, after the identity checks pass (so a manifest
// that never reached grant evaluation reports nothing) and whether or not the
// grant allows, so a denial is observed even though the load then fails
// closed. A nil observer costs nothing beyond a nil check.
func loadManifestObserved(path string, grants []ProducerGrant, observer GrantObserver, stage GrantStage) (Manifest, error) {
	manifest, err := decodeManifest(path)
	if err != nil {
		return Manifest{}, err
	}
	now := time.Now().UTC()
	manifest.ObserveManifestGrants(context.Background(), observer, stage, grants, now)
	if err := manifest.validateFactFamilies(grants, now); err != nil {
		return Manifest{}, WrapError(ErrorCodeInvalidManifest, err.Error(), err)
	}
	return manifest, nil
}

// decodeManifest reads and decodes a manifest file and checks everything that
// precedes producer-grant evaluation: identity, compatibility, runtime, and
// artifacts. It never evaluates fact families, so it needs no grants.
func decodeManifest(path string) (Manifest, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- path is supplied by the install flow from a locally staged manifest file, not from untrusted external input
	if err != nil {
		return Manifest{}, WrapError(ErrorCodeInvalidManifest, "read component manifest", err)
	}
	var manifest Manifest
	if err := yaml.Unmarshal(raw, &manifest); err != nil {
		return Manifest{}, WrapError(ErrorCodeInvalidManifest, "decode component manifest", err)
	}
	if err := manifest.validateIdentity(); err != nil {
		if errors.Is(err, ErrReducerComponentReserved) {
			return Manifest{}, WrapError(ErrorCodeReservedComponentType, err.Error(), err)
		}
		return Manifest{}, WrapError(ErrorCodeInvalidManifest, err.Error(), err)
	}
	return manifest, nil
}

// Validate checks manifest identity, compatibility, and owned surfaces
// without producer-grant context.
func (m Manifest) Validate() error {
	return m.validate(nil)
}

// ValidateWithGrants checks manifest identity, compatibility, and owned
// surfaces, honoring core-issued producer grants for core-owned fact kinds.
// Callers that admit granted producers (registry install, extension-host
// activation) pass the durable grants they authorize; every other caller
// uses Validate and stays fail-closed.
func (m Manifest) ValidateWithGrants(grants []ProducerGrant) error {
	return m.validate(grants)
}

// validate checks manifest identity, compatibility, and owned surfaces,
// honoring core-issued producer grants for core-owned fact kinds.
func (m Manifest) validate(grants []ProducerGrant) error {
	if err := m.validateIdentity(); err != nil {
		return wrapManifestIdentityError(err)
	}
	return m.validateFactFamilies(grants, time.Now().UTC())
}

func wrapManifestIdentityError(err error) error {
	if errors.Is(err, ErrReducerComponentReserved) {
		return WrapError(ErrorCodeReservedComponentType, err.Error(), err)
	}
	return err
}

// validateIdentity checks everything that precedes producer-grant
// evaluation: manifest identity, compatibility, runtime, and artifacts.
func (m Manifest) validateIdentity() error {
	if strings.TrimSpace(m.APIVersion) != manifestAPIVersion {
		return fmt.Errorf("apiVersion must be %q", manifestAPIVersion)
	}
	if strings.TrimSpace(m.Kind) != manifestKind {
		return fmt.Errorf("kind must be %q", manifestKind)
	}
	if err := validateIdentifier("metadata.id", m.Metadata.ID); err != nil {
		return err
	}
	if strings.TrimSpace(m.Metadata.Name) == "" {
		return fmt.Errorf("metadata.name is required")
	}
	if err := validateIdentifier("metadata.publisher", m.Metadata.Publisher); err != nil {
		return err
	}
	if err := validateSemverVersion("metadata.version", m.Metadata.Version); err != nil {
		return err
	}
	if strings.TrimSpace(m.Spec.CompatibleCore) == "" {
		return fmt.Errorf("spec.compatibleCore is required")
	}
	if err := m.Spec.Quotas.Validate(); err != nil {
		return err
	}
	switch strings.TrimSpace(m.Spec.ComponentType) {
	case ComponentTypeCollector:
		return m.validateCollectorIdentity()
	case ComponentTypeRulePack:
		return m.validateRulePackIdentity()
	case ComponentTypeReducer:
		return fmt.Errorf("%w: spec.componentType %q is reserved; Tier-3 reducer plugins run through the reducer extension host, and the package install path for reducers is not shipped", ErrReducerComponentReserved, ComponentTypeReducer)
	case "":
		return fmt.Errorf("spec.componentType is required")
	default:
		return fmt.Errorf("spec.componentType %q is unsupported", m.Spec.ComponentType)
	}
}

func (m Manifest) validateCollectorIdentity() error {
	if len(m.Spec.CollectorKinds) == 0 {
		return fmt.Errorf("spec.collectorKinds must include at least one collector kind")
	}
	for _, kind := range m.Spec.CollectorKinds {
		if err := validateIdentifier("collector kind", kind); err != nil {
			return err
		}
	}
	if err := m.Spec.Runtime.Validate(); err != nil {
		return err
	}
	if len(m.Spec.Artifacts) == 0 {
		return fmt.Errorf("spec.artifacts must include at least one artifact")
	}
	for _, artifact := range m.Spec.Artifacts {
		if err := artifact.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// validateFactFamilies checks every emitted fact family, honoring the
// producer grants live at now for core-owned kinds.
func (m Manifest) validateFactFamilies(grants []ProducerGrant, now time.Time) error {
	if strings.TrimSpace(m.Spec.ComponentType) != ComponentTypeCollector {
		return nil
	}
	granted := grantedCoreKinds(m.Metadata.ID, m.Metadata.Version, m.Spec.CollectorKinds, grants, now)
	for _, fact := range m.Spec.EmittedFacts {
		if err := fact.validate(m.Metadata.ID, granted); err != nil {
			return err
		}
	}
	return nil
}

// Validate checks the runtime SDK protocol and host adapter declaration. An
// explicitly configured collector-sdk/v1alpha2, v1alpha3, or v1alpha4 protocol
// is admitted without changing the v1alpha1 default; any other protocol stays
// rejected with the raw configured value in the error.
func (r RuntimeContract) Validate() error {
	switch strings.TrimSpace(r.SDKProtocol) {
	case "":
		return fmt.Errorf("spec.runtime.sdkProtocol is required")
	case CollectorSDKProtocolV1Alpha1, CollectorSDKProtocolV1Alpha2, CollectorSDKProtocolV1Alpha3, CollectorSDKProtocolV1Alpha4:
	default:
		return fmt.Errorf("spec.runtime.sdkProtocol %q is unsupported", r.SDKProtocol)
	}
	switch strings.TrimSpace(r.Adapter) {
	case "":
		return fmt.Errorf("spec.runtime.adapter is required")
	case RuntimeAdapterOCI, RuntimeAdapterProcess:
		return nil
	default:
		return fmt.Errorf("spec.runtime.adapter %q is unsupported", r.Adapter)
	}
}

// Validate checks artifact fields.
func (a Artifact) Validate() error {
	if strings.TrimSpace(a.Platform) == "" {
		return fmt.Errorf("artifact platform is required")
	}
	if strings.TrimSpace(a.Image) == "" {
		return fmt.Errorf("artifact image is required")
	}
	if !artifactDigestPattern.MatchString(a.Image) {
		return fmt.Errorf("artifact image must be digest pinned with sha256 and 64 hex characters")
	}
	return nil
}

// Validate checks fact-family fields without producer-grant context.
func (f FactFamily) Validate() error {
	return f.validate("", nil)
}

// validate checks fact-family fields, honoring granted core kinds: the map
// carries kind to covered schema versions for grants already matched to the
// owning manifest. A nil map rejects every core-owned kind. producerID names
// the claiming component so rejections identify the producer.
func (f FactFamily) validate(producerID string, granted map[string][]string) error {
	if err := validateIdentifier("fact kind", f.Kind); err != nil {
		return err
	}
	if err := validateComponentFactKind(producerID, f.Kind, granted[f.Kind], f.SchemaVersions); err != nil {
		return err
	}
	if err := validatePayloadSchemaRef(f.PayloadSchemaRef); err != nil {
		return fmt.Errorf("fact kind %q payloadSchemaRef: %w", f.Kind, err)
	}
	if len(f.SchemaVersions) == 0 {
		return fmt.Errorf("fact kind %q must declare at least one schema version", f.Kind)
	}
	for _, version := range f.SchemaVersions {
		if strings.TrimSpace(version) == "" {
			return fmt.Errorf("fact kind %q has an empty schema version", f.Kind)
		}
	}
	if len(f.SourceConfidence) == 0 {
		return fmt.Errorf("fact kind %q must declare at least one sourceConfidence value", f.Kind)
	}
	for _, confidence := range f.SourceConfidence {
		trimmed := strings.TrimSpace(confidence)
		if trimmed == "" {
			return fmt.Errorf("fact kind %q has an empty sourceConfidence value", f.Kind)
		}
		if confidence != trimmed {
			return fmt.Errorf("fact kind %q has non-canonical sourceConfidence value %q", f.Kind, confidence)
		}
		if err := facts.ValidateSourceConfidence(confidence); err != nil {
			return fmt.Errorf("fact kind %q sourceConfidence: %w", f.Kind, err)
		}
		if confidence == facts.SourceConfidenceUnknown {
			return fmt.Errorf("fact kind %q sourceConfidence must not declare unknown for new component output", f.Kind)
		}
	}
	return nil
}

func validatePayloadSchemaRef(ref string) error {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return nil
	}
	if ref != trimmed {
		return fmt.Errorf("%q must be canonical without surrounding whitespace", ref)
	}
	if err := validateIdentifier("payloadSchemaRef", trimmed); err != nil {
		return err
	}
	if _, ok := fixturepack.SchemaFor(trimmed); !ok {
		return fmt.Errorf("%q does not match a shipped factschema fixture-pack schema", trimmed)
	}
	return nil
}

// validateIdentifier requires value to be a canonical identifier: non-empty
// and matching identifierPattern with no surrounding whitespace. It rejects
// padding instead of trimming it, because every later comparison (revoke and
// allow lists, registry keys, producer grants, signed provenance annotations)
// uses the stored bytes as-is. Trimming here would let a padded manifest load
// while an exact entry such as a revoke ID could never match it.
func validateIdentifier(field, value string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return fmt.Errorf("%s is required", field)
	}
	if value != trimmed {
		return fmt.Errorf("%s %q must be canonical without surrounding whitespace", field, value)
	}
	return checkIdentifierShape(field, value, value)
}

// validateStoredIdentifier checks an identifier that names an entry already
// recorded in registry state, such as the component ID and instance_id passed
// to Disable. It requires the identifier shape but tolerates surrounding
// whitespace, because an older build trimmed identifiers only to validate them
// and then stored the padded bytes. The caller must still look the entry up by
// exact bytes: this function never normalizes what it is given.
func validateStoredIdentifier(field, value string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return fmt.Errorf("%s is required", field)
	}
	return checkIdentifierShape(field, trimmed, value)
}

// checkIdentifierShape matches candidate against identifierPattern. The error
// quotes shown so the message echoes the caller's original bytes.
func checkIdentifierShape(field, candidate, shown string) error {
	if !identifierPattern.MatchString(candidate) {
		return fmt.Errorf("%s %q must use lowercase letters, numbers, dots, underscores, or hyphens", field, shown)
	}
	return nil
}

func validateSemverVersion(field, value string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return fmt.Errorf("%s is required", field)
	}
	if !semver.IsValid(normalizeSemver(trimmed)) {
		return fmt.Errorf("%s %q must be semantic version", field, value)
	}
	return nil
}

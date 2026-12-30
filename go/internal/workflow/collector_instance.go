// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workflow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

const componentInstanceConfigSchema = "eshu.component.instance.v1"

const (
	componentCollectorSDKProtocolV1Alpha1 = "collector-sdk/v1alpha1"
	componentCollectorSDKProtocolV1Alpha2 = "collector-sdk/v1alpha2"
	componentCollectorSDKProtocolV1Alpha3 = "collector-sdk/v1alpha3"
	componentRuntimeAdapterOCI            = "oci"
	componentRuntimeAdapterProcess        = "process"
)

type componentActivationConfiguration struct {
	SchemaVersion    string `json:"schema_version"`
	ComponentID      string `json:"component_id"`
	ComponentVersion string `json:"component_version"`
	ManifestDigest   string `json:"manifest_digest"`
	ConfigHandle     string `json:"config_handle"`
	Runtime          struct {
		SDKProtocol string `json:"sdk_protocol"`
		Adapter     string `json:"adapter"`
	} `json:"runtime"`
}

// DesiredCollectorInstance is the declarative source-of-truth shape reconciled
// into durable collector_instances rows.
type DesiredCollectorInstance struct {
	InstanceID    string
	CollectorKind scope.CollectorKind
	Mode          CollectorMode
	Enabled       bool
	Bootstrap     bool
	ClaimsEnabled bool
	DisplayName   string
	Configuration string
}

// Validate checks that the desired collector instance is well formed.
func (d DesiredCollectorInstance) Validate() error {
	if err := validateIdentifier("instance_id", d.InstanceID); err != nil {
		return err
	}
	if err := validateIdentifier("collector_kind", string(d.CollectorKind)); err != nil {
		return err
	}
	if err := d.Mode.Validate(); err != nil {
		return err
	}
	if err := validateJSONDocument("configuration", d.Configuration); err != nil {
		return err
	}
	if err := validateDesiredCollectorConfiguration(d.CollectorKind, d.Enabled, d.Configuration); err != nil {
		return err
	}
	return nil
}

// CollectorInstance is the durable row shape for one reconciled collector
// runtime instance.
type CollectorInstance struct {
	InstanceID     string
	CollectorKind  scope.CollectorKind
	Mode           CollectorMode
	Enabled        bool
	Bootstrap      bool
	ClaimsEnabled  bool
	DisplayName    string
	Configuration  string
	LastObservedAt time.Time
	DeactivatedAt  time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Validate checks that the stored collector instance has durable identity.
func (i CollectorInstance) Validate() error {
	if err := validateIdentifier("instance_id", i.InstanceID); err != nil {
		return err
	}
	if err := validateIdentifier("collector_kind", string(i.CollectorKind)); err != nil {
		return err
	}
	if err := i.Mode.Validate(); err != nil {
		return err
	}
	if err := validateJSONDocument("configuration", i.Configuration); err != nil {
		return err
	}
	if err := validateDurableCollectorConfiguration(i.CollectorKind, i.Enabled, i.Configuration); err != nil {
		return err
	}
	if err := validateTime("last_observed_at", i.LastObservedAt); err != nil {
		return err
	}
	if err := validateTime("created_at", i.CreatedAt); err != nil {
		return err
	}
	if err := validateTime("updated_at", i.UpdatedAt); err != nil {
		return err
	}
	if i.UpdatedAt.Before(i.CreatedAt) {
		return fmt.Errorf("updated_at must not be before created_at")
	}
	if i.LastObservedAt.Before(i.CreatedAt) {
		return fmt.Errorf("last_observed_at must not be before created_at")
	}
	if !i.DeactivatedAt.IsZero() && i.DeactivatedAt.Before(i.CreatedAt) {
		return fmt.Errorf("deactivated_at must not be before created_at")
	}
	return nil
}

func validateDesiredCollectorConfiguration(kind scope.CollectorKind, enabled bool, raw string) error {
	if kind == scope.CollectorTerraformState {
		// A component activation document is owned by the generic component
		// scheduler, so it must not reach the Terraform state validator.
		if ok, err := validateComponentActivationConfiguration(raw); ok || err != nil {
			return err
		}
		return ValidateTerraformStateCollectorConfiguration(raw)
	}
	return validateDurableCollectorConfiguration(kind, enabled, raw)
}

func validateDurableCollectorConfiguration(kind scope.CollectorKind, enabled bool, raw string) error {
	if ok, err := validateComponentActivationConfiguration(raw); ok || err != nil {
		return err
	}
	if kind == scope.CollectorOCIRegistry {
		return ValidateOCIRegistryCollectorConfiguration(raw)
	}
	if kind == scope.CollectorPackageRegistry {
		return ValidatePackageRegistryCollectorConfiguration(raw)
	}
	if kind == scope.CollectorVulnerabilityIntelligence {
		if err := vulnconfig.ValidateVulnerabilityIntelligenceCollectorConfiguration(raw); err != nil {
			return fmt.Errorf("validate vulnerability intelligence collector configuration: %w", err)
		}
		return nil
	}
	if kind == scope.CollectorSBOMAttestation {
		return ValidateSBOMAttestationCollectorConfiguration(raw)
	}
	if kind == scope.CollectorSecurityAlert {
		if err := vulnconfig.ValidateSecurityAlertCollectorConfiguration(raw); err != nil {
			return fmt.Errorf("validate security alert collector configuration: %w", err)
		}
		return nil
	}
	if kind == scope.CollectorCICDRun {
		return ValidateCICDRunCollectorConfiguration(raw)
	}
	if kind == scope.CollectorVaultLive {
		if !enabled {
			return nil
		}
		return ValidateVaultLiveCollectorConfiguration(raw)
	}
	if !enabled {
		return nil
	}
	if kind == scope.CollectorPagerDuty {
		return ValidatePagerDutyCollectorConfiguration(raw)
	}
	if kind == scope.CollectorJira {
		return ValidateJiraCollectorConfiguration(raw)
	}
	return nil
}

func validateComponentActivationConfiguration(raw string) (bool, error) {
	data := []byte(vulnconfig.NormalizeJSONDocument(raw))
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(data, &envelope); err != nil {
		return false, fmt.Errorf("decode collector configuration json object: %w", err)
	}
	if envelope == nil {
		return false, fmt.Errorf("decode collector configuration json object: expected JSON object, got null")
	}

	rawSchemaVersion, hasSchemaVersion := envelope["schema_version"]
	if !hasSchemaVersion || string(bytes.TrimSpace(rawSchemaVersion)) == "null" {
		return false, nil
	}
	var schemaVersion string
	if err := json.Unmarshal(rawSchemaVersion, &schemaVersion); err != nil {
		return false, fmt.Errorf("decode collector configuration schema_version: %w", err)
	}
	if strings.TrimSpace(schemaVersion) == "" || strings.TrimSpace(schemaVersion) != componentInstanceConfigSchema {
		return false, nil
	}

	var config componentActivationConfiguration
	if err := json.Unmarshal(data, &config); err != nil {
		return true, fmt.Errorf("decode component activation configuration: %w", err)
	}
	if strings.TrimSpace(config.ComponentID) == "" {
		return true, fmt.Errorf("component activation configuration component_id is required")
	}
	if strings.TrimSpace(config.ComponentVersion) == "" {
		return true, fmt.Errorf("component activation configuration component_version is required")
	}
	if strings.TrimSpace(config.ManifestDigest) == "" {
		return true, fmt.Errorf("component activation configuration manifest_digest is required")
	}
	if strings.TrimSpace(config.ConfigHandle) == "" {
		return true, fmt.Errorf("component activation configuration config_handle is required")
	}
	if strings.TrimSpace(config.Runtime.SDKProtocol) == "" {
		return true, fmt.Errorf("component activation configuration runtime.sdk_protocol is required")
	}
	switch strings.TrimSpace(config.Runtime.SDKProtocol) {
	case componentCollectorSDKProtocolV1Alpha1, componentCollectorSDKProtocolV1Alpha2, componentCollectorSDKProtocolV1Alpha3:
	default:
		return true, fmt.Errorf(
			"component activation configuration runtime.sdk_protocol %q is unsupported",
			config.Runtime.SDKProtocol,
		)
	}
	if strings.TrimSpace(config.Runtime.Adapter) == "" {
		return true, fmt.Errorf("component activation configuration runtime.adapter is required")
	}
	switch strings.TrimSpace(config.Runtime.Adapter) {
	case componentRuntimeAdapterOCI, componentRuntimeAdapterProcess:
	default:
		return true, fmt.Errorf(
			"component activation configuration runtime.adapter %q is unsupported",
			config.Runtime.Adapter,
		)
	}
	return true, nil
}

// Materialize binds one desired collector instance to the supplied observation
// timestamp so it can be persisted durably.
func (d DesiredCollectorInstance) Materialize(observedAt time.Time) CollectorInstance {
	now := observedAt.UTC()
	return CollectorInstance{
		InstanceID:     strings.TrimSpace(d.InstanceID),
		CollectorKind:  d.CollectorKind,
		Mode:           d.Mode,
		Enabled:        d.Enabled,
		Bootstrap:      d.Bootstrap,
		ClaimsEnabled:  d.ClaimsEnabled,
		DisplayName:    strings.TrimSpace(d.DisplayName),
		Configuration:  vulnconfig.NormalizeJSONDocument(d.Configuration),
		LastObservedAt: now,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
}

func validateJSONDocument(field, raw string) error {
	normalized := vulnconfig.NormalizeJSONDocument(raw)
	if !json.Valid([]byte(normalized)) {
		return fmt.Errorf("%s must be valid JSON", field)
	}
	return nil
}

// CollectorInstanceProjectionRepair reports one pass of the durable store's
// collector_instances projection repair (#11715): the typed extension_hosted
// and scan interval columns the satellite collector-failure reader reads in
// place of configuration. The pass tries every row that is not current,
// disabled and deactivated rows included.
//
// Repaired rows became current. Raced rows changed under the compare-and-set:
// the configuration changed after the read, another writer made the row
// current first, or the row was deleted. Suppressed rows matched no row yet
// are still not current with the digest the pass read: a row-level trigger
// dropped the write, as the migration 254 fence does to a
// public-advisory-owned row for every role that does not own it. NotCurrent
// is the recount of enabled, not deactivated rows still not current after the
// pass, the rows the satellite reader refuses, and zero without a recount
// when the pass found nothing to repair.
//
// AckedDisabledNotCurrent (#11755) is the count of disabled or deactivated
// instances still not current after the pass that a hosted-sensitive
// terminal-failure acknowledgement names: the rows the satellite
// acknowledgements reader (ListTerminalFailureAcks, rule 4) refuses even
// though the single-instance read never does, so NotCurrent excludes them. It
// is exact in Go (the plain and hosted bounded classes of the acknowledged
// class differ), counts each instance once, and follows NotCurrent's recount
// gate: zero without a read when the pass found nothing to repair, which is
// exact because every not-current row is listed and tried and so adds to
// Repaired, Raced, or Suppressed.
type CollectorInstanceProjectionRepair struct {
	Repaired                int
	Raced                   int
	Suppressed              int
	NotCurrent              int
	AckedDisabledNotCurrent int
}

// HasRemainingNotCurrent reports whether any enabled/live row or
// hosted-sensitive acknowledged disabled row remains not current after the
// repair pass, matching the coordinator's WARN condition.
func (r CollectorInstanceProjectionRepair) HasRemainingNotCurrent() bool {
	return r.NotCurrent > 0 || r.AckedDisabledNotCurrent > 0
}

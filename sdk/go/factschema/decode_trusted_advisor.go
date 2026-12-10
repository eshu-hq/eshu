// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"fmt"

	securityfindingv1 "github.com/eshu-hq/eshu/sdk/go/factschema/securityfinding/v1"
)

// DecodeCloudTrustedAdvisorCheck decodes env.Payload into the latest
// securityfindingv1.CloudTrustedAdvisorCheck struct for the
// "cloud_trusted_advisor_check" fact kind, dispatching on env.SchemaVersion
// major per Contract System v1 §3.2 and strictly validating required non-empty
// strings, closed status/source enums, non-negative counts, and optional
// RFC3339 timestamps.
func DecodeCloudTrustedAdvisorCheck(env Envelope) (securityfindingv1.CloudTrustedAdvisorCheck, error) {
	check, err := decodeLatestMajor[securityfindingv1.CloudTrustedAdvisorCheck](FactKindCloudTrustedAdvisorCheck, env)
	if err != nil {
		return securityfindingv1.CloudTrustedAdvisorCheck{}, err
	}
	if err := validateCloudTrustedAdvisorCheck(check); err != nil {
		return securityfindingv1.CloudTrustedAdvisorCheck{}, err
	}
	return check, nil
}

// EncodeCloudTrustedAdvisorCheck marshals a
// securityfindingv1.CloudTrustedAdvisorCheck into the map[string]any payload
// shape an Envelope carries. It is the inverse of
// DecodeCloudTrustedAdvisorCheck for schema-version-1 payloads.
func EncodeCloudTrustedAdvisorCheck(check securityfindingv1.CloudTrustedAdvisorCheck) (map[string]any, error) {
	return encodeDirectPayload(check)
}

// DecodeCloudTrustedAdvisorResource decodes env.Payload into the latest
// securityfindingv1.CloudTrustedAdvisorResource struct for the
// "cloud_trusted_advisor_resource" fact kind, dispatching on env.SchemaVersion
// major per Contract System v1 §3.2 and strictly validating required non-empty
// strings, closed status and optional source enums, and optional RFC3339
// timestamps.
func DecodeCloudTrustedAdvisorResource(env Envelope) (securityfindingv1.CloudTrustedAdvisorResource, error) {
	resource, err := decodeLatestMajor[securityfindingv1.CloudTrustedAdvisorResource](FactKindCloudTrustedAdvisorResource, env)
	if err != nil {
		return securityfindingv1.CloudTrustedAdvisorResource{}, err
	}
	if err := validateCloudTrustedAdvisorResource(resource); err != nil {
		return securityfindingv1.CloudTrustedAdvisorResource{}, err
	}
	return resource, nil
}

// EncodeCloudTrustedAdvisorResource marshals a
// securityfindingv1.CloudTrustedAdvisorResource into the map[string]any
// payload shape an Envelope carries. It is the inverse of
// DecodeCloudTrustedAdvisorResource for schema-version-1 payloads.
func EncodeCloudTrustedAdvisorResource(resource securityfindingv1.CloudTrustedAdvisorResource) (map[string]any, error) {
	return encodeDirectPayload(resource)
}

func validateCloudTrustedAdvisorCheck(c securityfindingv1.CloudTrustedAdvisorCheck) error {
	for _, req := range []struct {
		field string
		value string
	}{
		{"provider", c.Provider},
		{"account_id", c.AccountID},
		{"check_id", c.CheckID},
		{"dedup_key", c.DedupKey},
		{"name", c.Name},
		{"status", c.Status},
		{"source", c.Source},
	} {
		if err := validateRequiredNonBlank(FactKindCloudTrustedAdvisorCheck, req.field, req.value); err != nil {
			return err
		}
	}

	if !isValidTrustedAdvisorStatus(c.Status) {
		return invalidFieldDecodeError(FactKindCloudTrustedAdvisorCheck, "status", fmt.Errorf("invalid value %q", c.Status))
	}
	if !isValidTrustedAdvisorSource(c.Source) {
		return invalidFieldDecodeError(FactKindCloudTrustedAdvisorCheck, "source", fmt.Errorf("invalid value %q", c.Source))
	}

	for _, count := range []struct {
		field string
		value int64
	}{
		{"error_count", c.ErrorCount},
		{"warning_count", c.WarningCount},
		{"ok_count", c.OKCount},
		{"suppressed_count", c.SuppressedCount},
	} {
		if count.value < 0 {
			return invalidFieldDecodeError(FactKindCloudTrustedAdvisorCheck, count.field, fmt.Errorf("must be non-negative, got %d", count.value))
		}
	}

	if err := validateOptionalTimestamp(FactKindCloudTrustedAdvisorCheck, "last_updated_at", c.LastUpdatedAt, false); err != nil {
		return err
	}
	return nil
}

func validateCloudTrustedAdvisorResource(r securityfindingv1.CloudTrustedAdvisorResource) error {
	for _, req := range []struct {
		field string
		value string
	}{
		{"provider", r.Provider},
		{"account_id", r.AccountID},
		{"check_id", r.CheckID},
		{"resource_id", r.ResourceID},
		{"dedup_key", r.DedupKey},
		{"status", r.Status},
	} {
		if err := validateRequiredNonBlank(FactKindCloudTrustedAdvisorResource, req.field, req.value); err != nil {
			return err
		}
	}

	if !isValidTrustedAdvisorStatus(r.Status) {
		return invalidFieldDecodeError(FactKindCloudTrustedAdvisorResource, "status", fmt.Errorf("invalid value %q", r.Status))
	}
	if r.Source != nil && !isValidTrustedAdvisorSource(*r.Source) {
		return invalidFieldDecodeError(FactKindCloudTrustedAdvisorResource, "source", fmt.Errorf("invalid value %q", *r.Source))
	}

	if err := validateOptionalTimestamp(FactKindCloudTrustedAdvisorResource, "last_updated_at", r.LastUpdatedAt, false); err != nil {
		return err
	}
	return nil
}

func isValidTrustedAdvisorStatus(v string) bool {
	switch v {
	case securityfindingv1.TrustedAdvisorStatusError,
		securityfindingv1.TrustedAdvisorStatusWarning,
		securityfindingv1.TrustedAdvisorStatusOK:
		return true
	default:
		return false
	}
}

func isValidTrustedAdvisorSource(v string) bool {
	switch v {
	case securityfindingv1.TrustedAdvisorSourceTACheck,
		securityfindingv1.TrustedAdvisorSourceSecurityHub,
		securityfindingv1.TrustedAdvisorSourceRDS,
		securityfindingv1.TrustedAdvisorSourceWellArchitected,
		securityfindingv1.TrustedAdvisorSourceComputeOptimizer,
		securityfindingv1.TrustedAdvisorSourceCostOptimizationHub,
		securityfindingv1.TrustedAdvisorSourceOther:
		return true
	default:
		return false
	}
}

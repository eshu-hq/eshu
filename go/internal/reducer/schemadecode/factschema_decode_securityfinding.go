// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schemadecode

import (
	"github.com/eshu-hq/eshu-sdk/factschema"
	securityfindingv1 "github.com/eshu-hq/eshu-sdk/factschema/securityfinding/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
)

// DecodeCloudSecurityFinding decodes one cloud_security_finding envelope into
// the typed securityfindingv1.CloudSecurityFinding struct through the
// contracts seam, returning a self-classifying *factDecodeError when required
// strings, closed enums, numeric bounds, or RFC3339 timestamps fail validation.
func DecodeCloudSecurityFinding(env facts.Envelope) (securityfindingv1.CloudSecurityFinding, error) {
	finding, err := factschema.DecodeCloudSecurityFinding(FactschemaEnvelope(env))
	if err != nil {
		return securityfindingv1.CloudSecurityFinding{}, factdecode.NewFactDecodeError(factschema.FactKindCloudSecurityFinding, err)
	}
	return finding, nil
}

// DecodeCloudResourceVulnerabilityPosture decodes one
// cloud_resource_vulnerability_posture envelope into the typed
// securityfindingv1.CloudResourceVulnerabilityPosture struct through the
// contracts seam, returning a self-classifying *factDecodeError when required
// strings, closed scan_status enum, non-negative counts, or RFC3339 timestamps
// fail validation.
func DecodeCloudResourceVulnerabilityPosture(env facts.Envelope) (securityfindingv1.CloudResourceVulnerabilityPosture, error) {
	posture, err := factschema.DecodeCloudResourceVulnerabilityPosture(FactschemaEnvelope(env))
	if err != nil {
		return securityfindingv1.CloudResourceVulnerabilityPosture{}, factdecode.NewFactDecodeError(factschema.FactKindCloudResourceVulnerabilityPosture, err)
	}
	return posture, nil
}

// DecodeCloudTrustedAdvisorCheck decodes one cloud_trusted_advisor_check
// envelope into the typed securityfindingv1.CloudTrustedAdvisorCheck struct
// through the contracts seam, returning a self-classifying *factDecodeError
// when required strings, closed status/source enums, non-negative counts, or
// RFC3339 timestamps fail validation.
func DecodeCloudTrustedAdvisorCheck(env facts.Envelope) (securityfindingv1.CloudTrustedAdvisorCheck, error) {
	check, err := factschema.DecodeCloudTrustedAdvisorCheck(FactschemaEnvelope(env))
	if err != nil {
		return securityfindingv1.CloudTrustedAdvisorCheck{}, factdecode.NewFactDecodeError(factschema.FactKindCloudTrustedAdvisorCheck, err)
	}
	return check, nil
}

// DecodeCloudTrustedAdvisorResource decodes one cloud_trusted_advisor_resource
// envelope into the typed securityfindingv1.CloudTrustedAdvisorResource struct
// through the contracts seam, returning a self-classifying *factDecodeError
// when required strings, closed status/optional source enums, or RFC3339
// timestamps fail validation.
func DecodeCloudTrustedAdvisorResource(env facts.Envelope) (securityfindingv1.CloudTrustedAdvisorResource, error) {
	resource, err := factschema.DecodeCloudTrustedAdvisorResource(FactschemaEnvelope(env))
	if err != nil {
		return securityfindingv1.CloudTrustedAdvisorResource{}, factdecode.NewFactDecodeError(factschema.FactKindCloudTrustedAdvisorResource, err)
	}
	return resource, nil
}

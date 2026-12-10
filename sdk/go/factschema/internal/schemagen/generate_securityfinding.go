// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schemagen

import (
	securityfindingv1 "github.com/eshu-hq/eshu/sdk/go/factschema/securityfinding/v1"
)

// Checked-in JSON Schema $id values for the securityfinding/v1 fact kinds.
const (
	CloudSecurityFindingSchemaID              = schemaBaseID + "securityfinding/v1/cloud_security_finding.schema.json"
	CloudResourceVulnerabilityPostureSchemaID = schemaBaseID + "securityfinding/v1/cloud_resource_vulnerability_posture.schema.json"
	CloudTrustedAdvisorCheckSchemaID          = schemaBaseID + "securityfinding/v1/cloud_trusted_advisor_check.schema.json"
	CloudTrustedAdvisorResourceSchemaID       = schemaBaseID + "securityfinding/v1/cloud_trusted_advisor_resource.schema.json"
)

// CloudSecurityFindingSchema returns the JSON Schema bytes for
// securityfindingv1.CloudSecurityFinding.
func CloudSecurityFindingSchema() ([]byte, error) {
	return reflectSchema(
		CloudSecurityFindingSchemaID,
		"Eshu cloud_security_finding Payload (schema version 1)",
		&securityfindingv1.CloudSecurityFinding{},
	)
}

// CloudResourceVulnerabilityPostureSchema returns the JSON Schema bytes for
// securityfindingv1.CloudResourceVulnerabilityPosture.
func CloudResourceVulnerabilityPostureSchema() ([]byte, error) {
	return reflectSchema(
		CloudResourceVulnerabilityPostureSchemaID,
		"Eshu cloud_resource_vulnerability_posture Payload (schema version 1)",
		&securityfindingv1.CloudResourceVulnerabilityPosture{},
	)
}

// CloudTrustedAdvisorCheckSchema returns the JSON Schema bytes for
// securityfindingv1.CloudTrustedAdvisorCheck.
func CloudTrustedAdvisorCheckSchema() ([]byte, error) {
	return reflectSchema(
		CloudTrustedAdvisorCheckSchemaID,
		"Eshu cloud_trusted_advisor_check Payload (schema version 1)",
		&securityfindingv1.CloudTrustedAdvisorCheck{},
	)
}

// CloudTrustedAdvisorResourceSchema returns the JSON Schema bytes for
// securityfindingv1.CloudTrustedAdvisorResource.
func CloudTrustedAdvisorResourceSchema() ([]byte, error) {
	return reflectSchema(
		CloudTrustedAdvisorResourceSchemaID,
		"Eshu cloud_trusted_advisor_resource Payload (schema version 1)",
		&securityfindingv1.CloudTrustedAdvisorResource{},
	)
}

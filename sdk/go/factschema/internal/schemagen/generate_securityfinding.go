// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schemagen

import (
	securityfindingv1 "github.com/eshu-hq/eshu/sdk/go/factschema/securityfinding/v1"
)

// CloudSecurityFindingSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "cloud_security_finding" payload.
const CloudSecurityFindingSchemaID = schemaBaseID + "securityfinding/v1/cloud_security_finding.schema.json"

// CloudSecurityFindingSchema returns the JSON Schema bytes for
// securityfindingv1.CloudSecurityFinding.
func CloudSecurityFindingSchema() ([]byte, error) {
	return reflectSchema(
		CloudSecurityFindingSchemaID,
		"Eshu cloud_security_finding Payload (schema version 1)",
		&securityfindingv1.CloudSecurityFinding{},
	)
}

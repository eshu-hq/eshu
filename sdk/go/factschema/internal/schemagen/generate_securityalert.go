// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schemagen

import (
	securityalertv1 "github.com/eshu-hq/eshu/sdk/go/factschema/securityalert/v1"
)

// SecurityAlertRepositoryAlertSchemaID is the checked-in JSON Schema $id for
// the schema-version-1 "security_alert.repository_alert" payload.
const SecurityAlertRepositoryAlertSchemaID = schemaBaseID + "securityalert/v1/repository_alert.schema.json"

// SecurityAlertRepositoryAlertSchema returns the JSON Schema bytes for
// securityalertv1.RepositoryAlert.
func SecurityAlertRepositoryAlertSchema() ([]byte, error) {
	return reflectSchema(SecurityAlertRepositoryAlertSchemaID, "Eshu security_alert.repository_alert Payload (schema version 1)", &securityalertv1.RepositoryAlert{})
}

// SecurityAlertCodeScanningAlertSchemaID is the checked-in JSON Schema $id
// for the schema-version-1 "security_alert.code_scanning_alert" payload.
const SecurityAlertCodeScanningAlertSchemaID = schemaBaseID + "securityalert/v1/code_scanning_alert.schema.json"

// SecurityAlertCodeScanningAlertSchema returns the JSON Schema bytes for
// securityalertv1.CodeScanningAlert.
func SecurityAlertCodeScanningAlertSchema() ([]byte, error) {
	return reflectSchema(SecurityAlertCodeScanningAlertSchemaID, "Eshu security_alert.code_scanning_alert Payload (schema version 1)", &securityalertv1.CodeScanningAlert{})
}

// SecurityAlertSecretScanningAlertSchemaID is the checked-in JSON Schema $id
// for the schema-version-1 "security_alert.secret_scanning_alert" payload.
const SecurityAlertSecretScanningAlertSchemaID = schemaBaseID + "securityalert/v1/secret_scanning_alert.schema.json"

// SecurityAlertSecretScanningAlertSchema returns the JSON Schema bytes for
// securityalertv1.SecretScanningAlert. The top level stays open like every
// other schema (collector conformance refuses closed objects); the decode seam
// enforces this kind's closed key set instead.
func SecurityAlertSecretScanningAlertSchema() ([]byte, error) {
	return reflectSchema(SecurityAlertSecretScanningAlertSchemaID, "Eshu security_alert.secret_scanning_alert Payload (schema version 1)", &securityalertv1.SecretScanningAlert{})
}

// SecurityAlertScanningCoverageSchemaID is the checked-in JSON Schema $id for
// the schema-version-1 "security_alert.scanning_coverage" payload.
const SecurityAlertScanningCoverageSchemaID = schemaBaseID + "securityalert/v1/scanning_coverage.schema.json"

// SecurityAlertScanningCoverageSchema returns the JSON Schema bytes for
// securityalertv1.ScanningCoverage. The top level stays open like every other
// schema (collector conformance refuses closed objects); the decode seam
// enforces this kind's closed key set instead.
func SecurityAlertScanningCoverageSchema() ([]byte, error) {
	return reflectSchema(SecurityAlertScanningCoverageSchemaID, "Eshu security_alert.scanning_coverage Payload (schema version 1)", &securityalertv1.ScanningCoverage{})
}

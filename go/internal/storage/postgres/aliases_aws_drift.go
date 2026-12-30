// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import "github.com/eshu-hq/eshu/go/internal/storage/postgres/aws/drift"

// Compatibility type aliases for the AWS cloud-runtime drift stores and
// evidence loaders moved to go/internal/storage/postgres/aws/drift.
type (
	// AWSCloudRuntimeDriftAdmissionBeginner aliases drift.AWSCloudRuntimeDriftAdmissionBeginner.
	AWSCloudRuntimeDriftAdmissionBeginner = drift.AWSCloudRuntimeDriftAdmissionBeginner
	// AWSCloudRuntimeDriftConfigResolver aliases drift.AWSCloudRuntimeDriftConfigResolver.
	AWSCloudRuntimeDriftConfigResolver = drift.AWSCloudRuntimeDriftConfigResolver
	// AWSCloudRuntimeDriftEvidenceRow aliases drift.AWSCloudRuntimeDriftEvidenceRow.
	AWSCloudRuntimeDriftEvidenceRow = drift.AWSCloudRuntimeDriftEvidenceRow
	// AWSCloudRuntimeDriftFindingFilter aliases drift.AWSCloudRuntimeDriftFindingFilter.
	AWSCloudRuntimeDriftFindingFilter = drift.AWSCloudRuntimeDriftFindingFilter
	// AWSCloudRuntimeDriftFindingRow aliases drift.AWSCloudRuntimeDriftFindingRow.
	AWSCloudRuntimeDriftFindingRow = drift.AWSCloudRuntimeDriftFindingRow
	// AWSCloudRuntimeDriftFindingStore aliases drift.AWSCloudRuntimeDriftFindingStore.
	AWSCloudRuntimeDriftFindingStore = drift.AWSCloudRuntimeDriftFindingStore
	// AWSReplatformingScopeSelectorPage aliases drift.AWSReplatformingScopeSelectorPage.
	AWSReplatformingScopeSelectorPage = drift.AWSReplatformingScopeSelectorPage
	// AWSReplatformingScopeSelectorRow aliases drift.AWSReplatformingScopeSelectorRow.
	AWSReplatformingScopeSelectorRow = drift.AWSReplatformingScopeSelectorRow
	// AWSRuntimeConfigRows aliases drift.AWSRuntimeConfigRows.
	AWSRuntimeConfigRows = drift.AWSRuntimeConfigRows
	// AWSRuntimeStateResourceRow aliases drift.AWSRuntimeStateResourceRow.
	AWSRuntimeStateResourceRow = drift.AWSRuntimeStateResourceRow
	// DriftConfigGenerationMismatchError aliases drift.DriftConfigGenerationMismatchError.
	DriftConfigGenerationMismatchError = drift.DriftConfigGenerationMismatchError
	// PostgresAWSCloudRuntimeDriftEvidenceLoader aliases drift.PostgresAWSCloudRuntimeDriftEvidenceLoader.
	PostgresAWSCloudRuntimeDriftEvidenceLoader = drift.PostgresAWSCloudRuntimeDriftEvidenceLoader
	// PostgresAWSCloudRuntimeDriftFencingTokenIssuer aliases drift.PostgresAWSCloudRuntimeDriftFencingTokenIssuer.
	PostgresAWSCloudRuntimeDriftFencingTokenIssuer = drift.PostgresAWSCloudRuntimeDriftFencingTokenIssuer
	// PostgresAWSCloudRuntimeDriftReadinessChecker aliases drift.PostgresAWSCloudRuntimeDriftReadinessChecker.
	PostgresAWSCloudRuntimeDriftReadinessChecker = drift.PostgresAWSCloudRuntimeDriftReadinessChecker
	// ValueAttributeDecode aliases drift.ValueAttributeDecode.
	ValueAttributeDecode = drift.ValueAttributeDecode
)

// Compatibility constants for AWS cloud-runtime drift.
const (
	// AWSCloudRuntimeDriftFindingFactKind aliases drift.AWSCloudRuntimeDriftFindingFactKind.
	AWSCloudRuntimeDriftFindingFactKind = drift.AWSCloudRuntimeDriftFindingFactKind
	// TerraformDriftOverlayGenerationMismatchFailureClass aliases drift.TerraformDriftOverlayGenerationMismatchFailureClass.
	TerraformDriftOverlayGenerationMismatchFailureClass = drift.TerraformDriftOverlayGenerationMismatchFailureClass
)

// Compatibility constructors for AWS cloud-runtime drift.
var (
	// NewAWSCloudRuntimeDriftFindingStore aliases drift.NewAWSCloudRuntimeDriftFindingStore.
	NewAWSCloudRuntimeDriftFindingStore = drift.NewAWSCloudRuntimeDriftFindingStore
	// NewAWSCloudRuntimeDriftFindingReader aliases drift.NewAWSCloudRuntimeDriftFindingReader.
	NewAWSCloudRuntimeDriftFindingReader = drift.NewAWSCloudRuntimeDriftFindingReader
)

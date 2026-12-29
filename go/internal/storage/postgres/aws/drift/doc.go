// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package drift implements the Postgres evidence loaders for AWS
// cloud-runtime drift: observed AWS resources, active Terraform-state rows,
// and resolved Terraform-config rows joined by ARN for the drift reducer
// domain.
//
//   - [PostgresAWSCloudRuntimeDriftEvidenceLoader] loads the ARN-keyed join
//     for one sealed AWS generation.
//   - [AWSCloudRuntimeDriftFindingStore] reads and writes drift findings.
//   - [PostgresAWSCloudRuntimeDriftReadinessChecker] gates readiness on
//     pending state-snapshot evidence.
//   - [AWSCloudRuntimeDriftAdmissionBeginner] opens the admission
//     transaction the drift writer commits atomically.
//
// The config-resolution engine (LoadConfigByStateScope,
// LoadTerraformConfigByStateScope) and the value-attribute decoders are
// provider-neutral by design: the multi-cloud loader in the parent postgres
// package reuses them so every provider folds identical state, config, and
// value evidence.
package drift

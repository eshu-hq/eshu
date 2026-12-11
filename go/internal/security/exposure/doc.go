// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package exposure provides pure cross-scope security exposure derivation
// helpers shared across cloud runtime domains, including ECR container image
// exposure inheritance over canonical :ContainerImage digests (issues #12456
// and #12458).
//
// Real ECR images live on :ContainerImage graph nodes (oci-descriptor://...)
// rather than :CloudResource nodes, and their runtime consumers span AWS ECS,
// AWS Lambda, and Kubernetes scopes. This package owns the digest-verified
// inheritance contract ([DeriveECRImageExposure], [DeriveECRImageExposures],
// [NormalizeSHA256Digest], [ECRRuntimeRefKind], [ECRRuntimeReference], and
// [ECRImageExposureInput]) over [internetexposure.ExposureTier] and
// [internetexposure.ExposureAssessment].
package exposure

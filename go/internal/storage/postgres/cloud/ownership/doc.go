// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package ownership implements bounded PostgreSQL read lookups of active
// ci.workflow_image_evidence facts for DomainCloudResourceOwnershipCorrelation
// (#12462): private ECR build/push image rows and, since #12978, resolved
// `aws lambda update-function-code` Lambda deploy-target rows.
package ownership

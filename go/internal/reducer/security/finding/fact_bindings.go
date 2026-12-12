// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// HandleBinding declares DomainCloudSecurityFindingMaterialization's verified
// reducer consumption of cloud security finding, vulnerability posture, and
// Trusted Advisor fact kinds. Build-time metadata only.
var HandleBinding = contract.Bind(contract.Binding{
	ID:         "finding/handle",
	FamilyID:   "cloud_security_finding",
	ReducerDir: "go/internal/reducer/security/finding",
	Symbol:     "Handler",
	Kinds: []string{
		"cloud_security_finding",
		"cloud_resource_vulnerability_posture",
		"cloud_trusted_advisor_check",
		"cloud_trusted_advisor_resource",
	},
})

// AWSHandleBinding declares the same handler's consumption of aws family kinds:
// security control-plane aws_resource facts, aws_warning facts, and
// aws_service_attempt facts mark a source service as covered for retraction.
// Build-time metadata only.
var AWSHandleBinding = contract.Bind(contract.Binding{
	ID:         "finding/finding_handle_aws",
	FamilyID:   "aws",
	ReducerDir: "go/internal/reducer/security/finding",
	Symbol:     "Handler",
	Kinds: []string{
		"aws_resource",
		"aws_service_attempt",
		"aws_warning",
	},
})

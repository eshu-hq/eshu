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

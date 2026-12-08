// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// HandleBinding declares DomainCloudSecurityFindingMaterialization's verified
// reducer consumption of cloud_security_finding facts. Build-time metadata only.
var HandleBinding = contract.Bind(contract.Binding{
	ID:         "finding/handle",
	FamilyID:   "cloud_security_finding",
	ReducerDir: "go/internal/reducer/security/finding",
	Symbol:     "Handler",
	Kinds:      []string{"cloud_security_finding"},
})

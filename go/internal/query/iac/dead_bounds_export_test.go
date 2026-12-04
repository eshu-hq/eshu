// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

// The dead-IaC bounds, exported to this package's external tests only. The
// published-text guard imports internal/mcp, which imports this package, so it
// cannot be an in-package test.
const (
	DeadIaCRequestMaxBytes      = deadIaCRequestMaxBytes
	DeadIaCMaxRepoIDs           = deadIaCMaxRepoIDs
	DeadIaCContentMaxBytes      = deadIaCContentMaxBytes
	DeadIaCContentBudgetMessage = deadIaCContentBudgetMessage
	DeadIaCFileLimit            = deadFileLimit
)

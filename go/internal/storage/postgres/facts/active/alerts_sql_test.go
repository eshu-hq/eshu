// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active_test

import (
	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
)

// Test-only aliases binding the historical root names of the security-alert
// reconciliation readers (now in facts/active) for staying root unit tests
// and legacy-exempt live tests.
const (
	listActiveSecurityAlertReconciliationFactsQuery = activefacts.ListActiveSecurityAlertReconciliationFactsQuery
	listSecurityAlertPartitionFactsQuery            = activefacts.ListSecurityAlertPartitionFactsQuery
	supplyChainImpactContainerImageIdentityFactKind = "reducer_container_image_identity"
)

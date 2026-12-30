// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"

	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/poison"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestContainerImageIdentityV3CapabilityLatchCoversQueueLifecycle(t *testing.T) {
	t.Parallel()

	queries := map[string]string{
		"batch claim": reducerqueue.ClaimReducerWorkBatchQuery,
		"ack":         reducerqueue.AckContainerImageIdentityReducerWorkQuery,
		"retry":       reducerqueue.RetryContainerImageIdentityReducerWorkQuery,
		"fail":        reducerqueue.FailContainerImageIdentityReducerWorkQuery,
		"reopen":      reducerqueue.ReopenSucceededReducerWork(telemetry.RequeueReasonMaintenanceReopen),
		"replay":      reducerqueue.ReplaySucceededReducerDomain(telemetry.RequeueReasonMaintenanceReopen),
		"recovery":    projectorqueue.ReplayFailedWorkItemsTemplate,
		"poison":      poison.RecoverDeadLettersQuery,
		"supersede":   supersedeInactiveReducerGenerationsCTE,
	}
	for name, query := range queries {
		if !strings.Contains(query, "container_image_identity_v3_authorized_status") {
			t.Errorf("%s query does not advance digest-v3 authorization", name)
		}
	}
	for name, query := range map[string]string{
		"batch claim": reducerqueue.ClaimReducerWorkBatchQuery,
	} {
		if !strings.Contains(query, "container_image_identity_v3_required") {
			t.Errorf("%s query does not advertise digest-v3 capability", name)
		}
	}
}

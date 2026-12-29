// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentfinding

import (
	"testing"

	findingcontract "github.com/eshu-hq/eshu/go/internal/contract/incident/finding"
)

func TestIncidentFindingStoreUsesLayer0Contract(t *testing.T) {
	t.Parallel()

	var row findingcontract.KeyRow
	if row.FindingKey != "" {
		t.Fatalf("unexpected zero value %+v", row)
	}
}

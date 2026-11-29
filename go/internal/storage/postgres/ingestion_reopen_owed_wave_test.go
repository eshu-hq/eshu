// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// wavePartitionItems builds n listed items, one partition each, in listing
// order wi-0000, wi-0001, ...
func wavePartitionItems(n int) []reopenWorkItemRef {
	items := make([]reopenWorkItemRef, 0, n)
	for i := 0; i < n; i++ {
		items = append(items, reopenWorkItemRef{
			WorkItemID: fmt.Sprintf("wi-%04d", i),
			Partition: backfill.ScopeGenerationPartition{
				ScopeID:      fmt.Sprintf("scope-%04d", i),
				GenerationID: fmt.Sprintf("gen-%04d", i),
			},
		})
	}
	return items
}

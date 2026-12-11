// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package progress

import (
	"context"
	"slices"
	"sync"
)

const (
	truncationReasonWorkItemMetadata = "work_item_status_metadata_truncated"
	truncationReasonWorkItemLinks    = "work_item_external_links_truncated"
)

type workItemTruncationKey struct{}

type workItemTruncationCollector struct {
	mu      sync.Mutex
	reasons []string
}

func withWorkItemTruncationCollector(ctx context.Context) (context.Context, *workItemTruncationCollector) {
	c := &workItemTruncationCollector{}
	return context.WithValue(ctx, workItemTruncationKey{}, c), c
}

func recordWorkItemTruncation(ctx context.Context, reason string) {
	c, ok := ctx.Value(workItemTruncationKey{}).(*workItemTruncationCollector)
	if !ok || c == nil || reason == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !slices.Contains(c.reasons, reason) {
		c.reasons = append(c.reasons, reason)
	}
}

func (c *workItemTruncationCollector) Reasons() []string {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.reasons)
}

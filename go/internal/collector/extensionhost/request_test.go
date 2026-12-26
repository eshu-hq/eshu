// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// requestForWorkItem is a test convenience wrapper around
// buildRequestWithDeadline using the source's configured execution
// deadline calculation.
func (s *Source) requestForWorkItem(ctx context.Context, item workflow.WorkItem) (Request, error) {
	deadline, _ := s.executionDeadline(ctx, item, s.clock().UTC())
	req, _, err := s.buildRequestWithDeadline(ctx, item, deadline)
	return req, err
}

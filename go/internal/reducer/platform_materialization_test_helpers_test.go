// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/reducer/workload/platform/family"
)

// These doubles serve the reducer-root tests that wire the deployment_mapping
// handler through the default domain catalog (defaults, materialization
// sub-duration, semantic-entity and repo-dependency replay coverage). The
// handler itself moved to internal/reducer/workload/platform/family and carries
// its own copies for its own tests; a test double cannot be shared across
// packages without exporting it, which would put test-only types on the
// family's API.

// recordingPlatformMaterializationWriter records the canonical write requests
// the deployment_mapping handler issues and returns a canned result.
type recordingPlatformMaterializationWriter struct {
	requests []family.PlatformMaterializationWrite
	result   family.PlatformMaterializationWriteResult
	err      error
}

func (w *recordingPlatformMaterializationWriter) WritePlatformMaterialization(
	_ context.Context,
	request family.PlatformMaterializationWrite,
) (family.PlatformMaterializationWriteResult, error) {
	w.requests = append(w.requests, request)
	return w.result, w.err
}

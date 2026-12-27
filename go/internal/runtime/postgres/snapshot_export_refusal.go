// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
)

// snapshotExportDenialObserver is the optional observer extension that counts
// refused snapshot sets by closed reason (#7957).
type snapshotExportDenialObserver interface {
	ObserveSnapshotExportDenial(ctx context.Context, reason string)
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// The read-snapshot fencing helpers live in internal/pgshared (Wave 1A-0,
// #13538) so the domain clusters moving out of this package can share them
// without importing root. Root callers keep the historical unexported names
// through these aliases until their own lane repoints them; there are no
// forwarding func wrappers, so reachability stays exact.
var (
	resolveCurrentPrimaryWALMinLSN = pgshared.ResolveCurrentPrimaryWALMinLSN
	resolveScopeGenerationMinLSN   = pgshared.ResolveScopeGenerationCommittedLSN
	withLSNFencedOrRepeatableRead  = pgshared.WithLSNFencedOrRepeatableRead
	withReadOnlyRepeatableRead     = pgshared.WithReadOnlyRepeatableRead
)

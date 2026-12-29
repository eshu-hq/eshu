// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import "github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

// QueryInstrumentWrapper is an optional seam implemented by
// *postgres.InstrumentedDB so extracted leaf packages that open a
// query-local transaction preserve exact postgres.query span and duration
// instrumentation without importing the postgres root package.
type QueryInstrumentWrapper interface {
	WrapTxQueryer(tx db.ExecQueryer) db.ExecQueryer
}

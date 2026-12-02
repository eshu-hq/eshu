// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"database/sql"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/codequery"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// NewCodeContentReader returns the content store the v0.8.0 code mounts
// read through: core's Postgres content store over a guarded read-only
// query port with the host's instruments applied, exactly as core's
// BuildCoreRouter wires it (NewContentReaderWithReadStore over
// pgstatus.NewSQLReadStore, then WithInstruments).
//
// A nil db returns a literal nil interface, so the mounted handlers answer
// their staying fail-closed 503s. A nil instruments keeps the staying
// span-attributes-only behavior. The host owns any standby check: a hot
// standby may not yet show a fact a writer just committed.
func NewCodeContentReader(db *sql.DB, instruments *telemetry.Instruments) codequery.ContentStore {
	if db == nil {
		return nil
	}
	return query.NewContentReaderWithReadStore(pgstatus.NewSQLReadStore(db)).WithInstruments(instruments)
}

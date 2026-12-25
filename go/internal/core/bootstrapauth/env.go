// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package bootstrapauth

import (
	"database/sql"
	"strings"

	"go.opentelemetry.io/otel"

	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const envAuthOIDCSessionRefreshWindow = "ESHU_AUTH_OIDC_SESSION_REFRESH_WINDOW"

// EnvOrEmpty reads one operator variable, trimmed. A nil getenv reads as
// empty.
func EnvOrEmpty(getenv func(string) string, key string) string {
	if getenv == nil {
		return ""
	}
	return strings.TrimSpace(getenv(key))
}

// InstrumentedDB wraps a writer handle with OTEL tracing when instruments
// are wired; otherwise it returns the plain handle. The tracer comes from
// the otel global, so the caller's global TracerProvider applies.
func InstrumentedDB(
	rawDB *sql.DB,
	instruments *telemetry.Instruments,
	storeName string,
) db.ExecQueryer {
	inner := db.ExecQueryer(pgstatus.SQLDB{DB: rawDB})
	if instruments == nil {
		return inner
	}
	return &pgstatus.InstrumentedDB{
		Inner:       inner,
		Tracer:      otel.Tracer(telemetry.DefaultSignalName),
		Instruments: instruments,
		StoreName:   storeName,
	}
}

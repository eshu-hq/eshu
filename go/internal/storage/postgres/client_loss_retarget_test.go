// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// pgx carries the sslmode=prefer and allow retry in Fallbacks, so retargeting
// must move it with the primary entry rather than drop it. No database needed.
func TestRetargetServerKeepsTLSFallback(t *testing.T) {
	t.Parallel()
	for _, sslmode := range []string{"prefer", "allow"} {
		config, err := pgconn.ParseConfig("postgres://u@localhost:6543,localhost:6544/db?sslmode=" + sslmode)
		if err != nil {
			t.Fatalf("parse dsn: %v", err)
		}
		primaryTLS := config.TLSConfig != nil
		retargetServer(config, "192.0.2.10", 5432)
		if config.Host != "192.0.2.10" || config.Port != 5432 || len(config.Fallbacks) != 1 {
			t.Fatalf("%s: primary %s:%d with %d fallbacks, want 192.0.2.10:5432 and 1", sslmode, config.Host, config.Port, len(config.Fallbacks))
		}
		fallback := config.Fallbacks[0]
		if fallback.Host != "192.0.2.10" || fallback.Port != 5432 || (fallback.TLSConfig != nil) == primaryTLS {
			t.Fatalf("%s: fallback %s:%d tls=%t, want the other TLS choice at 192.0.2.10:5432", sslmode, fallback.Host, fallback.Port, fallback.TLSConfig != nil)
		}
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build !windows

package eshulocal

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const embeddedPostgresMajorVersion = 18

var pingLocalPostgres = pingLocalPostgresDB

func pingLocalPostgresDB(ctx context.Context, dsn string) error {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return fmt.Errorf("open local postgres connection: %w", err)
	}
	defer func() { _ = db.Close() }()

	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		return fmt.Errorf("ping local postgres: %w", err)
	}
	return nil
}

func validateEmbeddedPostgresDataVersion(dataDir string) error {
	pgVersionPath := filepath.Join(dataDir, "PG_VERSION")
	content, err := os.ReadFile(pgVersionPath) // #nosec G304 -- path is program-constructed from the embedded-postgres data directory
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read embedded postgres PG_VERSION in %q: %w", dataDir, err)
	}
	raw := strings.TrimSpace(string(content))
	major, err := strconv.Atoi(raw)
	if err != nil || major <= 0 {
		return fmt.Errorf(
			"%w: %q has invalid PG_VERSION %q (expected PostgreSQL %d); remove the disposable local Postgres data directory and restart Eshu: rm -rf %q",
			ErrIncompatiblePostgresVersion,
			pgVersionPath,
			raw,
			embeddedPostgresMajorVersion,
			dataDir,
		)
	}
	if major != embeddedPostgresMajorVersion {
		return fmt.Errorf(
			"%w: data directory %q was initialized with PostgreSQL %d, but this Eshu version requires PostgreSQL %d; remove the disposable local Postgres data directory and restart Eshu: rm -rf %q",
			ErrIncompatiblePostgresVersion,
			dataDir,
			major,
			embeddedPostgresMajorVersion,
			dataDir,
		)
	}
	return nil
}

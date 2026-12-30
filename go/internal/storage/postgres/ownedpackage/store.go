// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownedpackage

import (
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	factoverlay "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Store reads active owned-package dependency targets and resolves OSV package
// names against the owned dependency inventory in PostgreSQL.
type Store struct {
	database    db.ExecQueryer
	instruments *telemetry.Instruments
	logger      *slog.Logger
}

// NewStore constructs a Postgres-backed owned-package target reader and name
// resolver.
func NewStore(database db.ExecQueryer) Store {
	return Store{database: database}
}

// WithInstruments returns a copy that records delta-overlay telemetry on the
// supplied instruments.
func (s Store) WithInstruments(instruments *telemetry.Instruments) Store {
	s.instruments = instruments
	return s
}

// WithLogger returns a copy that records delta-overlay diagnostics on the
// supplied logger.
func (s Store) WithLogger(logger *slog.Logger) Store {
	s.logger = logger
	return s
}

func (s Store) overlayEnv() factoverlay.Env {
	return factoverlay.Env{
		DB:          s.database,
		Instruments: s.instruments,
		Logger:      s.logger,
	}
}

// DependencyTargetLimit clamps raw target limits to the supported page budget.
func DependencyTargetLimit(raw int) int {
	return ownedPackageDependencyTargetLimit(raw)
}

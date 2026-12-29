// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package migrations owns the embedded Postgres bootstrap SQL files and the
// ordered Definition list root's postgres package applies. See doc.go#6693
// D2: this leaf holds the //go:embed so the migrations/ directory is the
// single source of truth for both the embedded bytes and the ordering logic.
package migrations

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"path"
	"sort"
	"strings"
)

//go:embed *.sql
var embedded embed.FS

// Definition describes one ordered bootstrap SQL payload.
//
// Variant and FullChecksum support the deferred-content-search-index
// variant: root's BootstrapDefinitionsWithoutContentSearchIndexes rewrites a
// definition's SQL and sets these two fields so the migration tracker can
// record it as a distinct ("deferred") variant of the same Path, then
// recognize the eventual full-checksum migration as already satisfied. Most
// callers never touch these fields; BootstrapDefinitions leaves them zero.
type Definition struct {
	Name string
	Path string
	SQL  string

	// Variant distinguishes multiple tracked applications of the same Path
	// (e.g. "deferred" vs the default "full"). Empty means "full".
	Variant string
	// FullChecksum is the checksum_sha256 of the eventual full-variant SQL,
	// recorded so the tracker can detect the full migration as already
	// applied once a deferred variant completes.
	FullChecksum string
	// PublicOnly marks a database-global authority migration (#7033) that
	// refuses any non-public schema via its own SQL guard. The marked set
	// lives in publicOnlyMigrationPaths below, next to the files — never
	// in the SQL itself, because #7002 forbids editing a shipped
	// migration. Test binaries bootstrapping isolated schemas skip these
	// definitions explicitly (see postgres.ApplyBootstrapWithOptions);
	// production bootstraps always run public and install them. A rename
	// breaks the checksum manifest loudly, so the map cannot drift
	// silently from the file it names.
	PublicOnly bool
}

// publicOnlyMigrationPaths is the exact set of PublicOnly definitions, keyed
// by embedded path. Post-squash it holds only the 002 authority baseline,
// which touches database-global authority objects (eshu_security) at apply
// time, so an isolated-schema bootstrap must skip it as a whole.
// public_only_paths_exist_test.go pins every key to an embedded file.
var publicOnlyMigrationPaths = map[string]bool{
	"go/internal/storage/postgres/migrations/002_baseline_public_only.sql": true,
}

const (
	// BaselinePath is the Definition.Path of the full v1.0 baseline.
	BaselinePath = "go/internal/storage/postgres/migrations/001_baseline.sql"
	// BaselinePublicOnlyPath is the Definition.Path of the PublicOnly
	// authority baseline.
	BaselinePublicOnlyPath = "go/internal/storage/postgres/migrations/002_baseline_public_only.sql"
	// CurrentPath is the Definition.Path of the latest post-baseline
	// migration (003, renamed from 558; its DDL is idempotent and applies
	// cleanly on both pre-squash 596-row and 597-row ledgers).
	CurrentPath = "go/internal/storage/postgres/migrations/003_kubernetes_live_object_ownership_current.sql"
	// DeferredBaselineName is the embedded deferred-variant file: part of
	// the 001 baseline body, but NOT a Definition of its own.
	DeferredBaselineName = "001_baseline.deferred.sql"
)

//go:embed 001_baseline.deferred.sql
var deferredBaseline []byte

// DeferredBaselineSQL returns the deferred variant of the 001 baseline:
// the full body minus the four content trigram GIN indexes, with the
// content-substring singleton seeded 'not_built'.
func DeferredBaselineSQL() string { return string(deferredBaseline) }

// BootstrapDefinitions returns the ordered Wave 2 bootstrap layout, sourced
// from embed.FS so this package's directory is the single source of truth.
func BootstrapDefinitions() []Definition {
	entries, err := embedded.ReadDir(".")
	if err != nil {
		panic("migrations: read embedded migrations dir: " + err.Error())
	}
	defs := make([]Definition, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".sql") || name == DeferredBaselineName {
			continue
		}
		data, err := embedded.ReadFile(name)
		if err != nil {
			panic("migrations: read embedded migration " + name + ": " + err.Error())
		}
		// Derive definition name: strip numeric prefix and .sql extension.
		// e.g. "001_ingestion_scopes.sql" → "ingestion_scopes".
		// Skip files without the expected NNN_ prefix (a human should rename them).
		parts := strings.SplitN(name, "_", 2)
		if len(parts) < 2 {
			continue
		}
		defName := strings.TrimSuffix(parts[1], ".sql")

		// Path reflects the real embed location for callers that read files
		// from disk (e.g. the bootstrap mirror test).
		fspath := path.Join("go", "internal", "storage", "postgres", "migrations", name)

		defs = append(defs, Definition{
			Name:       defName,
			Path:       fspath,
			SQL:        string(data),
			PublicOnly: publicOnlyMigrationPaths[fspath],
		})
	}
	sort.SliceStable(defs, func(i, j int) bool {
		return defs[i].Path < defs[j].Path
	})
	return defs
}

// Checksum returns the sha256 hex digest of a migration statement, the value
// recorded in the eshu_schema_migrations ledger's checksum_sha256 column.
func Checksum(statement string) string {
	sum := sha256.Sum256([]byte(statement))
	return hex.EncodeToString(sum[:])
}

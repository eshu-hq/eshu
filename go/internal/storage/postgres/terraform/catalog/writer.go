// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const writeBatchSize = 250

var modulePlaceholderPattern = regexp.MustCompile(`\$\{|\$[A-Za-z_]|\{\{`)

// Writer persists Terraform provider and module catalog declarations into
// PostgreSQL inside a single transaction per (scope_id, generation_id).
type Writer struct {
	beginner db.Beginner
}

// NewWriter constructs a transactional Terraform catalog writer.
func NewWriter(beginner db.Beginner) *Writer {
	return &Writer{beginner: beginner}
}

// ReplaceScopeGeneration atomically replaces all provider and module
// declaration rows for (scopeID, generationID). Re-running with identical
// inputs produces identical rows (idempotent under retry).
func (w *Writer) ReplaceScopeGeneration(
	ctx context.Context,
	scopeID string,
	generationID string,
	providers []ProviderDeclarationRow,
	modules []ModuleDeclarationRow,
) error {
	if w == nil || w.beginner == nil {
		return fmt.Errorf("terraform catalog writer database is required")
	}
	if strings.TrimSpace(scopeID) == "" || strings.TrimSpace(generationID) == "" {
		return fmt.Errorf("terraform catalog scope_id and generation_id are required")
	}

	tx, err := w.beginner.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin terraform catalog transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	lockKey := "terraform_catalog:" + scopeID + ":" + generationID
	if _, err := tx.ExecContext(
		db.WithQuerySummary(ctx, "terraform_catalog.advisory_lock_scope_generation"),
		`SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		lockKey,
	); err != nil {
		return fmt.Errorf("acquire terraform catalog scope generation lock: %w", err)
	}

	if _, err := tx.ExecContext(
		db.WithQuerySummary(ctx, "terraform_catalog.delete_provider_declarations"),
		`DELETE FROM terraform_provider_declarations WHERE scope_id = $1 AND generation_id = $2`,
		scopeID, generationID,
	); err != nil {
		return fmt.Errorf("delete prior terraform provider declarations: %w", err)
	}

	if _, err := tx.ExecContext(
		db.WithQuerySummary(ctx, "terraform_catalog.delete_module_declarations"),
		`DELETE FROM terraform_module_declarations WHERE scope_id = $1 AND generation_id = $2`,
		scopeID, generationID,
	); err != nil {
		return fmt.Errorf("delete prior terraform module declarations: %w", err)
	}

	for start := 0; start < len(providers); start += writeBatchSize {
		end := min(start+writeBatchSize, len(providers))
		if err := insertProviderBatch(ctx, tx, scopeID, generationID, providers[start:end]); err != nil {
			return err
		}
	}

	cleanModules, droppedModules := filterCleanModuleRows(modules)
	if droppedModules > 0 {
		slog.WarnContext(ctx, "terraform catalog writer dropped module rows with unresolved placeholders",
			slog.Int("dropped_count", droppedModules),
			slog.String("scope_id", scopeID),
			slog.String("generation_id", generationID),
		)
	}
	for start := 0; start < len(cleanModules); start += writeBatchSize {
		end := min(start+writeBatchSize, len(cleanModules))
		if err := insertModuleBatch(ctx, tx, scopeID, generationID, cleanModules[start:end]); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit terraform catalog transaction: %w", err)
	}
	committed = true
	return nil
}

func filterCleanModuleRows(rows []ModuleDeclarationRow) ([]ModuleDeclarationRow, int) {
	if len(rows) == 0 {
		return nil, 0
	}
	clean := make([]ModuleDeclarationRow, 0, len(rows))
	dropped := 0
	for _, row := range rows {
		if hasUnresolvedModulePlaceholder(row.Source) ||
			hasUnresolvedModulePlaceholder(row.NormalizedSource) ||
			hasUnresolvedModulePlaceholder(row.RawVersion) {
			dropped++
			continue
		}
		clean = append(clean, row)
	}
	return clean, dropped
}

func hasUnresolvedModulePlaceholder(s string) bool {
	return modulePlaceholderPattern.MatchString(s)
}

func insertProviderBatch(
	ctx context.Context,
	tx db.Transaction,
	scopeID string,
	generationID string,
	rows []ProviderDeclarationRow,
) error {
	if len(rows) == 0 {
		return nil
	}
	const colsPerRow = 16
	args := make([]any, 0, len(rows)*colsPerRow)
	placeholders := make([]string, 0, len(rows))
	for i, row := range rows {
		base := i*colsPerRow + 1
		placeholders = append(placeholders, fmt.Sprintf(
			"($%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, NOW())",
			base, base+1, base+2, base+3, base+4, base+5, base+6, base+7,
			base+8, base+9, base+10, base+11, base+12, base+13, base+14, base+15,
		))
		args = append(args,
			scopeID,
			generationID,
			row.RepoID,
			row.RelativePath,
			row.LineNumber,
			row.ProviderName,
			row.ProviderSource,
			row.SourceKind,
			row.RawVersion,
			row.Constraints,
			row.SpecKind,
			nullableIntArg(row.VersionMajor),
			nullableIntArg(row.VersionMinor),
			nullableIntArg(row.VersionPatch),
			row.HashCount,
			row.ProviderAlias,
		)
	}

	query := `INSERT INTO terraform_provider_declarations (
    scope_id, generation_id, repo_id, relative_path, line_number,
    provider_name, provider_source, source_kind, raw_version, constraints,
    spec_kind, version_major, version_minor, version_patch, hash_count,
    provider_alias, updated_at
) VALUES ` + strings.Join(placeholders, ", ") + `
ON CONFLICT (scope_id, generation_id, relative_path, line_number, source_kind, provider_name, provider_alias)
DO UPDATE SET
    repo_id = EXCLUDED.repo_id,
    provider_source = EXCLUDED.provider_source,
    raw_version = EXCLUDED.raw_version,
    constraints = EXCLUDED.constraints,
    spec_kind = EXCLUDED.spec_kind,
    version_major = EXCLUDED.version_major,
    version_minor = EXCLUDED.version_minor,
    version_patch = EXCLUDED.version_patch,
    hash_count = EXCLUDED.hash_count,
    updated_at = NOW()`

	if _, err := tx.ExecContext(
		db.WithQuerySummary(ctx, "terraform_catalog.insert_provider_declarations"),
		query,
		args...,
	); err != nil {
		return fmt.Errorf("insert terraform provider declarations batch: %w", err)
	}
	return nil
}

func insertModuleBatch(
	ctx context.Context,
	tx db.Transaction,
	scopeID string,
	generationID string,
	rows []ModuleDeclarationRow,
) error {
	if len(rows) == 0 {
		return nil
	}
	const colsPerRow = 14
	args := make([]any, 0, len(rows)*colsPerRow)
	placeholders := make([]string, 0, len(rows))
	for i, row := range rows {
		base := i*colsPerRow + 1
		placeholders = append(placeholders, fmt.Sprintf(
			"($%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, NOW())",
			base, base+1, base+2, base+3, base+4, base+5, base+6,
			base+7, base+8, base+9, base+10, base+11, base+12, base+13,
		))
		args = append(args,
			scopeID,
			generationID,
			row.RepoID,
			row.RelativePath,
			row.LineNumber,
			row.ModuleName,
			row.Source,
			row.NormalizedSource,
			row.SourceKind,
			row.RawVersion,
			row.SpecKind,
			nullableIntArg(row.VersionMajor),
			nullableIntArg(row.VersionMinor),
			nullableIntArg(row.VersionPatch),
		)
	}

	query := `INSERT INTO terraform_module_declarations (
    scope_id, generation_id, repo_id, relative_path, line_number,
    module_name, source, normalized_source, source_kind, raw_version,
    spec_kind, version_major, version_minor, version_patch, updated_at
) VALUES ` + strings.Join(placeholders, ", ") + `
ON CONFLICT (scope_id, generation_id, relative_path, line_number, module_name)
DO UPDATE SET
    repo_id = EXCLUDED.repo_id,
    source = EXCLUDED.source,
    normalized_source = EXCLUDED.normalized_source,
    source_kind = EXCLUDED.source_kind,
    raw_version = EXCLUDED.raw_version,
    spec_kind = EXCLUDED.spec_kind,
    version_major = EXCLUDED.version_major,
    version_minor = EXCLUDED.version_minor,
    version_patch = EXCLUDED.version_patch,
    updated_at = NOW()`

	if _, err := tx.ExecContext(
		db.WithQuerySummary(ctx, "terraform_catalog.insert_module_declarations"),
		query,
		args...,
	); err != nil {
		return fmt.Errorf("insert terraform module declarations batch: %w", err)
	}
	return nil
}

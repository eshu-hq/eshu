// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pipeline

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"net/url"
	"os"
	"strings"
)

//go:embed roles_read.sql
var embeddedReadRoleSQL string

const (
	apiReadRoleName = "eshu_api_read"
	// #nosec G101 -- disposable local E2E Postgres test role password, never used in production.
	apiReadRolePassword = "eshu-e2e-read-only"
)

// provisionAPIReadRole creates the least-privilege non-superuser Postgres login
// role expected by eshu-api's schema-privilege probe. When rolesDocPath points
// to eshu-api's docs/reference/postgres-roles.md, its first fenced SQL block is
// applied verbatim so grants always stay aligned with the built satellite;
// otherwise the embedded grant manifest for DefaultAPIRef is applied.
func provisionAPIReadRole(ctx context.Context, adminDSN, rolesDocPath string) (string, error) {
	parsed, err := url.Parse(adminDSN)
	if err != nil {
		return "", fmt.Errorf("parse postgres DSN: %w", err)
	}

	grantSQL := embeddedReadRoleSQL
	if rolesDocPath != "" {
		if extracted, ok := readFirstSQLFence(rolesDocPath); ok {
			grantSQL = extracted
		}
	}

	db, err := sql.Open("pgx", adminDSN)
	if err != nil {
		return "", fmt.Errorf("open postgres admin connection: %w", err)
	}
	defer func() { _ = db.Close() }()

	setupStatements := []string{
		fmt.Sprintf(`DO $$ BEGIN
			IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '%s') THEN
				CREATE ROLE %s LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD '%s';
			END IF;
		END $$`, apiReadRoleName, apiReadRoleName, apiReadRolePassword),
		"REVOKE CREATE ON SCHEMA public FROM PUBLIC",
	}
	for _, stmt := range setupStatements {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return "", fmt.Errorf("exec role setup statement: %w", err)
		}
	}

	for _, rawLine := range strings.Split(grantSQL, "\n") {
		stmt := strings.TrimSpace(rawLine)
		if stmt == "" || strings.HasPrefix(stmt, "--") {
			continue
		}
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return "", fmt.Errorf("exec grant %q: %w", stmt, err)
		}
	}

	readURL := *parsed
	readURL.User = url.UserPassword(apiReadRoleName, apiReadRolePassword)
	return readURL.String(), nil
}

// readFirstSQLFence extracts the first fenced ```sql block from a markdown
// reference file (eshu-api's docs/reference/postgres-roles.md lists the read
// role grants as block 1).
func readFirstSQLFence(path string) (string, bool) {
	// #nosec G304 -- path points to cloned or local eshu-api docs/reference/postgres-roles.md.
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	content := string(raw)
	const openFence = "```sql\n"
	start := strings.Index(content, openFence)
	if start < 0 {
		return "", false
	}
	rest := content[start+len(openFence):]
	end := strings.Index(rest, "```")
	if end < 0 {
		return "", false
	}
	block := strings.TrimSpace(rest[:end])
	if block == "" {
		return "", false
	}
	return block, true
}

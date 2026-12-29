// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package content

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// guardSQLDB adapts a *sql.DB to the db contracts for the live guard
// proofs, mirroring the root package SQLDB adapter.
type guardSQLDB struct{ DB *sql.DB }

func (d guardSQLDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return d.DB.ExecContext(ctx, query, args...)
}

func (d guardSQLDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return d.DB.QueryContext(ctx, query, args...)
}

func (d guardSQLDB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return guardSQLTx{Tx: tx}, nil
}

// guardSQLTx adapts a *sql.Tx to db.Transaction.
type guardSQLTx struct{ Tx *sql.Tx }

func (t guardSQLTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.Tx.ExecContext(ctx, query, args...)
}

func (t guardSQLTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return t.Tx.QueryContext(ctx, query, args...)
}

func (t guardSQLTx) Commit() error   { return t.Tx.Commit() }
func (t guardSQLTx) Rollback() error { return t.Tx.Rollback() }

// bridgeRetentionFamilyDSN mirrors the root test helper: it bridges the
// generation-retention family DSN onto ESHU_POSTGRES_TEST_DSN.
func bridgeRetentionFamilyDSN(t *testing.T) {
	t.Helper()
	if dsn := strings.TrimSpace(os.Getenv("ESHU_GENERATION_RETENTION_PROOF_DSN")); dsn != "" {
		if os.Getenv("ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE") != "1" {
			t.Fatal("ESHU_GENERATION_RETENTION_PROOF_DSN is set without ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE=1")
		}
		t.Setenv("ESHU_POSTGRES_TEST_DSN", dsn)
	}
}

func quoteGuardIdentifier(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}

// openServiceLineageSchemaLive mirrors the root test helper: it opens a
// schema-isolated database (fresh schema first on search_path) for live
// proofs, skipping when no DSN is set.
func openServiceLineageSchemaLive(ctx context.Context, t *testing.T, prefix string) (*sql.DB, string) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	}
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN or ESHU_POSTGRES_DSN to run the live service lineage proofs")
	}
	adminDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open Postgres: %v", err)
	}
	t.Cleanup(func() { _ = adminDB.Close() })
	if _, err := adminDB.ExecContext(ctx, "CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public"); err != nil {
		t.Fatalf("install pg_trgm in public: %v", err)
	}
	schema := fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	if _, err := adminDB.ExecContext(ctx, "CREATE SCHEMA "+quoteGuardIdentifier(schema)); err != nil {
		t.Fatalf("create isolated schema: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		if _, err := adminDB.ExecContext(cleanupCtx, "DROP SCHEMA IF EXISTS "+quoteGuardIdentifier(schema)+" CASCADE"); err != nil {
			t.Errorf("drop isolated schema: %v", err)
		}
	})
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse DSN: %v", err)
	}
	query := parsed.Query()
	query.Set("search_path", schema+",public")
	parsed.RawQuery = query.Encode()
	db, err := sql.Open("pgx", parsed.String())
	if err != nil {
		t.Fatalf("open isolated schema: %v", err)
	}
	db.SetMaxOpenConns(4)
	t.Cleanup(func() { _ = db.Close() })
	return db, schema
}

// applyGuardBootstrap applies the bootstrap migration layout into the
// caller's (schema-isolated) database, skipping public-only definitions
// exactly as the root bootstrap does for isolated test schemas. Checksum
// bookkeeping is not needed by these proofs.
func applyGuardBootstrap(ctx context.Context, database *sql.DB) error {
	for _, def := range migrations.BootstrapDefinitions() {
		if def.PublicOnly {
			continue
		}
		if _, err := database.ExecContext(ctx, def.SQL); err != nil {
			return fmt.Errorf("apply %s: %w", def.Name, err)
		}
	}
	return nil
}

// secretLinesSideRows reads the secret-lines side table in canonical
// order. Copied from the root secret-lines live proofs, which stay in the
// root package.
func secretLinesSideRows(t *testing.T, ctx context.Context, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx, `
SELECT repo_id || '|' || relative_path || '|' || line_number || '|' || language || '|' || finding_kind || '|' || suppressed
FROM content_file_secret_lines ORDER BY repo_id, relative_path, line_number`)
	if err != nil {
		t.Fatalf("read side rows: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var row string
		if err := rows.Scan(&row); err != nil {
			t.Fatal(err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func secretLinesParity(ctx context.Context, db *sql.DB) (missing, extra int64, err error) {
	err = db.QueryRowContext(ctx, `
WITH derived AS (
  SELECT f.repo_id, f.relative_path, d.line_number, coalesce(f.language, '') AS language, d.finding_kind, d.line_text
  FROM content_files f CROSS JOIN LATERAL eshu_secret_line_findings(f.content) d
), side AS (
  SELECT repo_id, relative_path, line_number, language, finding_kind, line_text FROM content_file_secret_lines
)
SELECT (SELECT count(*) FROM (SELECT * FROM derived EXCEPT ALL SELECT * FROM side) a),
       (SELECT count(*) FROM (SELECT * FROM side EXCEPT ALL SELECT * FROM derived) b)`).Scan(&missing, &extra)
	return missing, extra, err
}

func requireSecretLinesParity(t *testing.T, ctx context.Context, db *sql.DB, label string) {
	t.Helper()
	missing, extra, err := secretLinesParity(ctx, db)
	if err != nil {
		t.Fatalf("%s: parity query: %v", label, err)
	}
	if missing != 0 || extra != 0 {
		t.Fatalf("%s: side table vs derivation EXCEPT ALL = missing %d, extra %d, want 0/0", label, missing, extra)
	}
}

// quoteSQLIdentifier mirrors the root adapter helper for test DDL.
func quoteSQLIdentifier(identifier string) string { return quoteGuardIdentifier(identifier) }

// medianDuration returns the median duration, mirroring the root test
// helper of the same name.
func medianDuration(input []time.Duration) time.Duration {
	if len(input) == 0 {
		return 0
	}
	sorted := make([]time.Duration, len(input))
	copy(sorted, input)
	for i := 1; i < len(sorted); i++ {
		for j := i; j > 0 && sorted[j] < sorted[j-1]; j-- {
			sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
		}
	}
	return sorted[len(sorted)/2]
}

// MigrationSQL returns the SQL payload for the named migration definition,
// mirroring the root helper over the migrations leaf.
func MigrationSQL(defName string) string {
	for _, def := range migrations.BootstrapDefinitions() {
		if def.Name == defName {
			return def.SQL
		}
	}
	panic("content test: migration not found: " + defName)
}

// Policy findings fixtures copied from the root live proofs.

const policyFindingsYarnrc = `nodeLinker: node-modules
npmAuthToken: YarnTokSeed0123456789
npmScopes:
  acme:
    npmAuthToken: AKIAABCDEFGHIJKLMNOP
    npmRegistryServer: "https://ci:YarnPassSeed99@npm.example.com/"
# old token xoxb-0123456789abYarnSlackSeed
npmAuthIdent: "YarnIdentSeed0123456789"
unsafeHttpWhitelist:
  - "*.example.com"
npmPublishRegistry: "${NPM_PUBLISH}"
shortToken:
  npmAuthToken: abcde
`

const policyFindingsTfvars = `db_password = "TfPwSeed0123456789"
app_secrets = {
  stripe = "TfStripeSeed0123456789"
  token  = "TfTokSeed0123456789"
}
user_data = <<EOT
export PASSWORD=TfHeredocSeed0123
EOT
# legacy api_key = TfCommentSeed0123
endpoint = "https://svc:TfUrlSeed0123@db.example.com/x"
instance_count = 3
`

// recordedContentPolicyFile is one recorded fixture entry.
type recordedContentPolicyFile struct {
	SourceSHA256 string `json:"source_sha256"`
	ContentBody  string `json:"content_body"`
}

// loadRecordedContentPolicyBody verifies the sha256 of rawSource against
// the recorded content fixture in the parent package testdata and returns
// the recorded body.
func loadRecordedContentPolicyBody(t *testing.T, relativePath, rawSource string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "testdata", "content_policy_redacted.recorded.json"))
	if err != nil {
		t.Fatalf("read recorded content policy fixture: %v", err)
	}
	var fixture struct {
		Files map[string]recordedContentPolicyFile `json:"files"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("unmarshal recorded content policy fixture: %v", err)
	}
	entry, ok := fixture.Files[relativePath]
	if !ok {
		t.Fatalf("recorded content policy fixture missing %q", relativePath)
	}
	sum := sha256.Sum256([]byte(rawSource))
	if got := hex.EncodeToString(sum[:]); got != entry.SourceSHA256 {
		t.Fatalf("%s sha256 = %s, recorded = %s; re-record with eshu-collector-git-satellite collect -sdk-stdio", relativePath, got, entry.SourceSHA256)
	}
	return entry.ContentBody
}

// reprojectProof is the minimal schema-isolated proof database handle the
// policy raw-rows proof needs.
type reprojectProof struct {
	db *sql.DB
}

// openReprojectProof mirrors the root reproject opener's isolation: a
// fresh schema first on search_path with the bootstrap layout applied.
func openReprojectProof(t *testing.T) *reprojectProof {
	t.Helper()
	baseDSN := strings.TrimSpace(os.Getenv("ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN"))
	if baseDSN == "" {
		t.Skip("set ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN to a disposable Postgres database")
	}
	ctx := context.Background()
	admin, err := sql.Open("pgx", baseDSN)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	postgresproof.InstallTrigramExtension(ctx, t, admin)
	schemaName := fmt.Sprintf("proof_7978_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatalf("create proof schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE")
		_ = admin.Close()
	})
	parsed, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	query := parsed.Query()
	query.Set("search_path", schemaName+",public")
	parsed.RawQuery = query.Encode()
	database, err := sql.Open("pgx", parsed.String())
	if err != nil {
		t.Fatalf("open proof schema: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := applyGuardBootstrap(ctx, database); err != nil {
		t.Fatalf("apply bootstrap: %v", err)
	}
	return &reprojectProof{db: database}
}

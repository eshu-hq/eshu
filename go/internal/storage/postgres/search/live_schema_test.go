// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package search_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// openSearchLiveSchema opens a private schema on the live test database and
// returns a handle whose search_path pins it first, so a live proof can
// bootstrap and seed without touching shared tables. It mirrors the root
// package's isolated-schema live helper the moved tests used before the
// search extraction.
func openSearchLiveSchema(ctx context.Context, t *testing.T, prefix string) (*sql.DB, string) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	}
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN or ESHU_POSTGRES_DSN to run the live search proofs")
	}
	adminDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open Postgres: %v", err)
	}
	t.Cleanup(func() { _ = adminDB.Close() })
	// The bootstrap's CREATE EXTENSION IF NOT EXISTS pg_trgm would otherwise
	// install it into this private schema (first on the search_path) and drop
	// it with the schema, leaving any schema bootstrapped concurrently
	// without gin_trgm_ops. Pin it to public, as the root helper does.
	if _, err := adminDB.ExecContext(ctx, "CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public"); err != nil {
		t.Fatalf("install pg_trgm in public: %v", err)
	}
	schema := fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	if _, err := adminDB.ExecContext(ctx, "CREATE SCHEMA "+quoteSearchLiveIdentifier(schema)); err != nil {
		t.Fatalf("create isolated schema: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		if _, err := adminDB.ExecContext(cleanupCtx, "DROP SCHEMA IF EXISTS "+quoteSearchLiveIdentifier(schema)+" CASCADE"); err != nil {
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

func quoteSearchLiveIdentifier(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}

// retentionHashID mirrors the generation-retention event id hash so live
// proofs can seed retention events with production-shaped ids.
func retentionHashID(kind string, value string) string {
	sum := sha256.Sum256([]byte(kind + "\x00" + value))
	return hex.EncodeToString(sum[:])
}

// copySearchIndexTermsToTableForTest bulk-loads term rows into a proof table
// through the PostgreSQL COPY protocol with the production column order. The
// partition live proofs copy into clone partitioned tables, which the
// production adapter (bound to the real table) cannot address from this
// package; the routing behavior under proof is the server's, driven here by
// the same pgx CopyFrom call production makes.
func copySearchIndexTermsToTableForTest(
	database *sql.DB,
	ctx context.Context,
	tableName string,
	scopeID string,
	generationID string,
	documentIDs []string,
	terms []string,
	termKeys []string,
	frequencies []int,
) (int64, error) {
	if len(documentIDs) != len(terms) || len(termKeys) != len(terms) || len(frequencies) != len(terms) {
		return 0, fmt.Errorf(
			"copy eshu search index terms requires aligned slices: docs=%d terms=%d keys=%d freqs=%d",
			len(documentIDs), len(terms), len(termKeys), len(frequencies),
		)
	}
	if len(terms) == 0 {
		return 0, nil
	}
	conn, err := database.Conn(ctx)
	if err != nil {
		return 0, fmt.Errorf("acquire search-index term copy connection: %w", err)
	}
	defer func() { _ = conn.Close() }()
	var copied int64
	if err := conn.Raw(func(driverConn any) error {
		stdlibConn, ok := driverConn.(*stdlib.Conn)
		if !ok {
			return fmt.Errorf("search-index term copy unsupported by %T", driverConn)
		}
		var copyErr error
		copied, copyErr = stdlibConn.Conn().CopyFrom(
			ctx,
			pgx.Identifier{tableName},
			[]string{"scope_id", "generation_id", "document_id", "term_key", "term", "term_frequency"},
			pgx.CopyFromSlice(len(terms), func(i int) ([]any, error) {
				return []any{scopeID, generationID, documentIDs[i], termKeys[i], terms[i], frequencies[i]}, nil
			}),
		)
		return copyErr
	}); err != nil {
		return copied, fmt.Errorf("copy eshu search index terms: %w", err)
	}
	return copied, nil
}

func planJSONSummary(t *testing.T, raw string) string {
	t.Helper()
	var result []struct {
		Plan json.RawMessage `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil || len(result) == 0 {
		return raw
	}
	pretty, err := json.MarshalIndent(result[0].Plan, "", "  ")
	if err != nil {
		return raw
	}
	return string(pretty)
}

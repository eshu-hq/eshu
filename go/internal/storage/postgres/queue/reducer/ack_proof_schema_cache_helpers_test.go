// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const (
	ackProofSchemaVariantFull   = "full"
	ackProofSchemaVariantPre529 = "pre529"
)

type ackProofSeededTable struct {
	name              string
	columns           []string
	hasAlwaysIdentity bool
}

type ackProofSequenceBaseline struct {
	name      string
	lastValue int64
	isCalled  bool
}

type ackProofFKEdge struct {
	child  string
	parent string
}

type ackProofSchemaSlot struct {
	dsn                  string
	variant              string
	workSchema           string
	baselineSchema       string
	adminDB              *sql.DB
	userTables           []string
	triggerDisableTables []string
	seededTables         []ackProofSeededTable
	sequences            []ackProofSequenceBaseline
	catalogFingerprint   string
	inUse                bool
}

type ackProofSchemaCache struct {
	mu    sync.Mutex
	slots map[string][]*ackProofSchemaSlot
}

var sharedAckProofSchemaCache = &ackProofSchemaCache{
	slots: map[string][]*ackProofSchemaSlot{},
}

func ackProofSchemaCacheKey(dsn, variant string) string {
	return dsn + "\x00" + variant
}

func ackProofRandomHex(t testing.TB) string {
	t.Helper()
	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatalf("generate ACK proof schema suffix: %v", err)
	}
	return hex.EncodeToString(buf[:])
}

// acquireAckProofSchema returns a clean, exclusively owned cached schema slot
// for (dsn, variant), bootstrapping one on demand when no idle slot exists.
// The caller's t.Cleanup closes the returned per-test *sql.DB pool before
// resetting and returning the slot so session settings and pool connections
// never leak across tests.
func (c *ackProofSchemaCache) acquire(
	t *testing.T,
	dsn string,
	variant string,
	apply func(context.Context, *sql.DB) error,
) *sql.DB {
	t.Helper()
	key := ackProofSchemaCacheKey(dsn, variant)
	slot := c.checkoutIdleSlot(key)
	if slot == nil {
		slot = createAckProofSchemaSlot(t, dsn, variant, apply)
		c.registerCheckedOutSlot(key, slot)
	}

	// Register slot reset/release BEFORE opening the test's *sql.DB so LIFO
	// t.Cleanup closes db (via openActiveOCIWarningIndexProofDB) first, leaving
	// zero active test sessions on workSchema when reset runs.
	t.Cleanup(func() {
		resetCtx, resetCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer resetCancel()
		if err := slot.reset(resetCtx); err != nil {
			c.evictAndDropSlot(key, slot)
			t.Errorf("reset cached ACK proof schema %s (%s): %v", slot.workSchema, variant, err)
			return
		}
		c.releaseSlot(slot)
	})

	return openActiveOCIWarningIndexProofDB(
		t,
		activeOCIWarningIndexSchemaDSN(t, dsn, slot.workSchema),
	)
}

func (c *ackProofSchemaCache) checkoutIdleSlot(key string) *ackProofSchemaSlot {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, slot := range c.slots[key] {
		if !slot.inUse {
			slot.inUse = true
			return slot
		}
	}
	return nil
}

func (c *ackProofSchemaCache) registerCheckedOutSlot(key string, slot *ackProofSchemaSlot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	slot.inUse = true
	c.slots[key] = append(c.slots[key], slot)
}

func (c *ackProofSchemaCache) releaseSlot(slot *ackProofSchemaSlot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	slot.inUse = false
}

func (c *ackProofSchemaCache) evictAndDropSlot(key string, target *ackProofSchemaSlot) {
	c.mu.Lock()
	list := c.slots[key]
	for i, s := range list {
		if s == target {
			c.slots[key] = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(c.slots[key]) == 0 {
		delete(c.slots, key)
	}
	c.mu.Unlock()
	_ = target.drop()
}

// TestMain runs the package's tests, then drops every process-scoped
// bootstrap template and ACK proof schema cache built during the run.
func TestMain(m *testing.M) {
	code := m.Run()
	if errs := postgresproof.DiscardBootstrapTemplates(); len(errs) > 0 {
		for _, err := range errs {
			fmt.Fprintf(os.Stderr, "discard bootstrap template: %v\n", err)
		}
		if code == 0 {
			code = 1
		}
	}
	if errs := discardAckProofSchemaCaches(); len(errs) > 0 {
		for _, err := range errs {
			fmt.Fprintf(os.Stderr, "discard ACK proof schema cache: %v\n", err)
		}
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}

// discardAckProofSchemaCaches drops every process-cached ACK proof schema and
// its baseline snapshot schema. Called from TestMain alongside
// postgresproof.DiscardBootstrapTemplates.
func discardAckProofSchemaCaches() []error {
	return sharedAckProofSchemaCache.discardAll()
}

func (c *ackProofSchemaCache) discardAll() []error {
	c.mu.Lock()
	var all []*ackProofSchemaSlot
	for _, list := range c.slots {
		all = append(all, list...)
	}
	c.slots = map[string][]*ackProofSchemaSlot{}
	c.mu.Unlock()

	var errs []error
	for _, slot := range all {
		if err := slot.drop(); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

func (s *ackProofSchemaSlot) drop() error {
	if s.adminDB == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var errs []error
	for _, schema := range []string{s.workSchema, s.baselineSchema} {
		if schema == "" {
			continue
		}
		if _, err := s.adminDB.ExecContext(ctx, "DROP SCHEMA IF EXISTS "+quoteSQLIdentifier(schema)+" CASCADE"); err != nil {
			errs = append(errs, fmt.Errorf("drop ACK proof cache schema %s: %w", schema, err))
		}
	}
	if err := s.adminDB.Close(); err != nil {
		errs = append(errs, fmt.Errorf("close ACK proof cache admin handle: %w", err))
	}
	s.adminDB = nil
	return errors.Join(errs...)
}

func createAckProofSchemaSlot(
	t *testing.T,
	dsn string,
	variant string,
	apply func(context.Context, *sql.DB) error,
) *ackProofSchemaSlot {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	adminDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open ACK proof cache admin database: %v", err)
	}
	adminDB.SetMaxOpenConns(2)
	adminDB.SetMaxIdleConns(1)
	if err := adminDB.PingContext(ctx); err != nil {
		_ = adminDB.Close()
		t.Fatalf("ping ACK proof cache admin database: %v", err)
	}

	suffix := ackProofRandomHex(t)
	slot := &ackProofSchemaSlot{
		dsn:            dsn,
		variant:        variant,
		workSchema:     fmt.Sprintf("eshu_ack_cache_%s_%s", variant, suffix),
		baselineSchema: fmt.Sprintf("eshu_ack_base_%s_%s", variant, suffix),
		adminDB:        adminDB,
	}
	cleanupOnFailure := func() {
		_ = slot.drop()
	}

	postgresproof.InstallTrigramExtension(ctx, t, adminDB)
	for _, schema := range []string{slot.workSchema, slot.baselineSchema} {
		if _, err := adminDB.ExecContext(ctx, "CREATE SCHEMA "+quoteSQLIdentifier(schema)); err != nil {
			cleanupOnFailure()
			t.Fatalf("create ACK proof cache schema %s: %v", schema, err)
		}
	}

	buildDB, err := sql.Open("pgx", activeOCIWarningIndexSchemaDSN(t, dsn, slot.workSchema))
	if err != nil {
		cleanupOnFailure()
		t.Fatalf("open ACK proof cache build handle: %v", err)
	}
	buildDB.SetMaxOpenConns(2)
	buildDB.SetMaxIdleConns(2)
	if err := buildDB.PingContext(ctx); err != nil {
		_ = buildDB.Close()
		cleanupOnFailure()
		t.Fatalf("ping ACK proof cache build handle: %v", err)
	}
	if err := apply(ctx, buildDB); err != nil {
		_ = buildDB.Close()
		cleanupOnFailure()
		t.Fatalf("bootstrap ACK proof cache schema (%s): %v", variant, err)
	}
	if err := buildDB.Close(); err != nil {
		cleanupOnFailure()
		t.Fatalf("close ACK proof cache build handle: %v", err)
	}

	if err := slot.captureBaseline(ctx); err != nil {
		cleanupOnFailure()
		t.Fatalf("capture ACK proof cache baseline (%s): %v", variant, err)
	}
	return slot
}

func (s *ackProofSchemaSlot) captureBaseline(ctx context.Context) error {
	tables, err := listAckProofSchemaUserTables(ctx, s.adminDB, s.workSchema)
	if err != nil {
		return err
	}
	s.userTables = tables

	truncateTables, err := listAckProofTruncateTriggerTables(ctx, s.adminDB, s.workSchema)
	if err != nil {
		return err
	}

	nonEmpty, err := listAckProofNonEmptyTables(ctx, s.adminDB, s.workSchema, tables)
	if err != nil {
		return err
	}
	fkEdges, err := listAckProofFKEdges(ctx, s.adminDB, s.workSchema, nonEmpty)
	if err != nil {
		return err
	}
	orderedSeededNames, err := orderAckProofSeededTables(nonEmpty, fkEdges)
	if err != nil {
		return err
	}

	seeded := make([]ackProofSeededTable, 0, len(orderedSeededNames))
	for _, tbl := range orderedSeededNames {
		cols, hasAlwaysIdentity, err := listAckProofInsertableColumns(ctx, s.adminDB, s.workSchema, tbl)
		if err != nil {
			return err
		}
		snapshotSQL := fmt.Sprintf(
			"CREATE TABLE %s.%s AS TABLE %s.%s",
			quoteSQLIdentifier(s.baselineSchema),
			quoteSQLIdentifier(tbl),
			quoteSQLIdentifier(s.workSchema),
			quoteSQLIdentifier(tbl),
		)
		if _, err := s.adminDB.ExecContext(ctx, snapshotSQL); err != nil {
			return fmt.Errorf("snapshot baseline table %s.%s: %w", s.workSchema, tbl, err)
		}
		seeded = append(seeded, ackProofSeededTable{
			name:              tbl,
			columns:           cols,
			hasAlwaysIdentity: hasAlwaysIdentity,
		})
	}
	s.seededTables = seeded

	disableSet := map[string]struct{}{}
	for _, tbl := range truncateTables {
		disableSet[tbl] = struct{}{}
	}
	for _, tbl := range orderedSeededNames {
		disableSet[tbl] = struct{}{}
	}
	disableTables := make([]string, 0, len(disableSet))
	for tbl := range disableSet {
		disableTables = append(disableTables, tbl)
	}
	sort.Strings(disableTables)
	s.triggerDisableTables = disableTables

	seqs, err := captureAckProofSequences(ctx, s.adminDB, s.workSchema)
	if err != nil {
		return err
	}
	s.sequences = seqs

	fpTx, err := s.adminDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("begin baseline catalog fingerprint tx: %w", err)
	}
	defer func() { _ = fpTx.Rollback() }()
	if _, err := fpTx.ExecContext(
		ctx,
		"SET LOCAL search_path TO "+quoteSQLIdentifier(s.workSchema)+", public",
	); err != nil {
		return fmt.Errorf("pin baseline catalog fingerprint search_path: %w", err)
	}
	fp, err := captureAckProofCatalogFingerprint(ctx, fpTx, s.workSchema)
	if err != nil {
		return err
	}
	s.catalogFingerprint = fp
	return nil
}

func (s *ackProofSchemaSlot) reset(ctx context.Context) error {
	tx, err := s.adminDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin reset transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(
		ctx,
		"SET LOCAL search_path TO "+quoteSQLIdentifier(s.workSchema)+", public",
	); err != nil {
		return fmt.Errorf("pin reset search_path: %w", err)
	}

	for _, tbl := range s.triggerDisableTables {
		if _, err := tx.ExecContext(
			ctx,
			fmt.Sprintf("ALTER TABLE %s.%s DISABLE TRIGGER USER", quoteSQLIdentifier(s.workSchema), quoteSQLIdentifier(tbl)),
		); err != nil {
			return fmt.Errorf("disable user triggers on %s: %w", tbl, err)
		}
	}

	dirtyTables, err := listAckProofNonEmptyTables(ctx, tx, s.workSchema, s.userTables)
	if err != nil {
		return fmt.Errorf("scan dirty tables: %w", err)
	}
	if len(dirtyTables) > 0 {
		quoted := make([]string, len(dirtyTables))
		for i, tbl := range dirtyTables {
			quoted[i] = quoteSQLIdentifier(s.workSchema) + "." + quoteSQLIdentifier(tbl)
		}
		if _, err := tx.ExecContext(
			ctx,
			"TRUNCATE TABLE "+strings.Join(quoted, ", ")+" RESTART IDENTITY CASCADE",
		); err != nil {
			return fmt.Errorf("truncate dirty tables: %w", err)
		}
	}

	for _, tbl := range s.seededTables {
		if _, err := tx.ExecContext(ctx, buildAckProofSeedRestoreSQL(s.workSchema, s.baselineSchema, tbl)); err != nil {
			return fmt.Errorf("restore baseline table %s: %w", tbl.name, err)
		}
	}

	for _, tbl := range s.triggerDisableTables {
		if _, err := tx.ExecContext(
			ctx,
			fmt.Sprintf("ALTER TABLE %s.%s ENABLE TRIGGER USER", quoteSQLIdentifier(s.workSchema), quoteSQLIdentifier(tbl)),
		); err != nil {
			return fmt.Errorf("re-enable user triggers on %s: %w", tbl, err)
		}
	}

	for _, seq := range s.sequences {
		qualified := quoteSQLIdentifier(s.workSchema) + "." + quoteSQLIdentifier(seq.name)
		if _, err := tx.ExecContext(ctx, "SELECT setval($1::regclass, $2, $3)", qualified, seq.lastValue, seq.isCalled); err != nil {
			return fmt.Errorf("restore sequence %s: %w", seq.name, err)
		}
	}

	gotFP, err := captureAckProofCatalogFingerprint(ctx, tx, s.workSchema)
	if err != nil {
		return fmt.Errorf("verify post-reset catalog fingerprint: %w", err)
	}
	if gotFP != s.catalogFingerprint {
		return fmt.Errorf("catalog drift detected in DML-only cached schema %s (DDL mutation requires fresh opener): got=%s want=%s", s.workSchema, gotFP, s.catalogFingerprint)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit reset transaction: %w", err)
	}
	return nil
}

// captureAckProofCatalogFingerprint hashes the schema's DDL surface (relations,
// columns and defaults, indexes, constraints, function signatures and bodies,
// triggers and enabled state, policies, enum/domain types, and sequence
// options — mirroring bootstrapTemplateCatalogSQL scoped to schema) so any
// accidental DDL mutation inside a DML-only cached slot is caught and evicted
// loudly on reset. Callers must pin search_path to "<schema>, public" before
// calling so pg_get_*def formatting is identical across baseline and reset.
func captureAckProofCatalogFingerprint(ctx context.Context, q ackProofSQLQueryer, schema string) (string, error) {
	rows, err := q.QueryContext(ctx, `
SELECT kind, entry
FROM (
	SELECT 'relation' AS kind,
	       format('%s kind=%s persist=%s rls=%s/%s opts=%s acl=%s owner=%s',
	              c.relname, c.relkind, c.relpersistence, c.relrowsecurity, c.relforcerowsecurity,
	              coalesce(c.reloptions::text, ''), coalesce(c.relacl::text, ''), pg_get_userbyid(c.relowner)) AS entry
	FROM pg_class AS c
	JOIN pg_namespace AS n ON n.oid = c.relnamespace
	WHERE n.nspname = $1
	UNION ALL
	SELECT 'column' AS kind,
	       format('%s.%s #%s %s notnull=%s default=%s ident=%s gen=%s coll=%s acl=%s opts=%s storage=%s',
	              c.relname, a.attname, a.attnum, format_type(a.atttypid, a.atttypmod), a.attnotnull,
	              coalesce(pg_get_expr(d.adbin, d.adrelid), ''), a.attidentity, a.attgenerated,
	              a.attcollation::regcollation, coalesce(a.attacl::text, ''),
	              coalesce((SELECT array_agg(opt ORDER BY opt) FROM unnest(a.attoptions) AS opt WHERE opt !~ '^pg_attver=[0-9]+$')::text, ''),
	              a.attstorage) AS entry
	FROM pg_attribute AS a
	JOIN pg_class AS c ON c.oid = a.attrelid
	JOIN pg_namespace AS n ON n.oid = c.relnamespace
	LEFT JOIN pg_attrdef AS d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
	WHERE n.nspname = $1
	  AND a.attnum > 0
	  AND NOT a.attisdropped
	UNION ALL
	SELECT 'index' AS kind,
	       format('%s valid=%s ready=%s live=%s opts=%s',
	              pg_get_indexdef(i.indexrelid), i.indisvalid, i.indisready, i.indislive,
	              coalesce(ic.reloptions::text, '')) AS entry
	FROM pg_index AS i
	JOIN pg_class AS ic ON ic.oid = i.indexrelid
	JOIN pg_namespace AS n ON n.oid = ic.relnamespace
	WHERE n.nspname = $1
	UNION ALL
	SELECT 'constraint' AS kind,
	       format('%s %s %s validated=%s',
	              coalesce(rel.relname, ''), con.conname, pg_get_constraintdef(con.oid), con.convalidated) AS entry
	FROM pg_constraint AS con
	JOIN pg_namespace AS n ON n.oid = con.connamespace
	LEFT JOIN pg_class AS rel ON rel.oid = con.conrelid
	WHERE n.nspname = $1
	UNION ALL
	SELECT 'function' AS kind,
	       format('%s(%s) md5=%s secdef=%s lang=%s config=%s acl=%s owner=%s vol=%s',
	              p.proname, pg_get_function_identity_arguments(p.oid), md5(p.prosrc), p.prosecdef,
	              l.lanname, coalesce(p.proconfig::text, ''), coalesce(p.proacl::text, ''),
	              pg_get_userbyid(p.proowner), p.provolatile) AS entry
	FROM pg_proc AS p
	JOIN pg_namespace AS n ON n.oid = p.pronamespace
	JOIN pg_language AS l ON l.oid = p.prolang
	WHERE n.nspname = $1
	UNION ALL
	SELECT 'trigger' AS kind,
	       format('%s %s enabled=%s', c.relname, pg_get_triggerdef(t.oid), t.tgenabled) AS entry
	FROM pg_trigger AS t
	JOIN pg_class AS c ON c.oid = t.tgrelid
	JOIN pg_namespace AS n ON n.oid = c.relnamespace
	WHERE n.nspname = $1
	  AND NOT t.tgisinternal
	UNION ALL
	SELECT 'policy' AS kind,
	       format('%s %s cmd=%s permissive=%s roles=%s qual=%s check=%s',
	              tablename, policyname, cmd, permissive, roles::text,
	              coalesce(qual, ''), coalesce(with_check, '')) AS entry
	FROM pg_policies
	WHERE schemaname = $1
	UNION ALL
	SELECT 'type' AS kind,
	       format('%s %s %s',
	              t.typname, t.typtype,
	              coalesce((SELECT string_agg(e.enumlabel, ',' ORDER BY e.enumsortorder) FROM pg_enum AS e WHERE e.enumtypid = t.oid), '')) AS entry
	FROM pg_type AS t
	JOIN pg_namespace AS n ON n.oid = t.typnamespace
	WHERE n.nspname = $1
	  AND t.typtype IN ('e', 'd')
	UNION ALL
	SELECT 'sequence' AS kind,
	       format('%s %s start=%s inc=%s min=%s max=%s cycle=%s cache=%s',
	              sequencename, data_type, start_value, increment_by, min_value, max_value, cycle, cache_size) AS entry
	FROM pg_sequences
	WHERE schemaname = $1
) AS catalog_surface
ORDER BY kind, entry
`, schema)
	if err != nil {
		return "", fmt.Errorf("query catalog fingerprint for %s: %w", schema, err)
	}
	defer func() { _ = rows.Close() }()

	h := sha256.New()
	for rows.Next() {
		var kind, entry string
		if err := rows.Scan(&kind, &entry); err != nil {
			return "", fmt.Errorf("scan catalog fingerprint row: %w", err)
		}
		_, _ = h.Write([]byte(kind))
		_, _ = h.Write([]byte{'\t'})
		_, _ = h.Write([]byte(entry))
		_, _ = h.Write([]byte{'\n'})
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("iterate catalog fingerprint rows: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type ackProofSQLQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func listAckProofSchemaUserTables(ctx context.Context, q ackProofSQLQueryer, schema string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `
SELECT c.relname
FROM pg_class AS c
JOIN pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = $1
  AND c.relkind IN ('r', 'p')
  AND NOT c.relispartition
  AND c.relname <> 'eshu_schema_migrations'
ORDER BY c.relname
`, schema)
	if err != nil {
		return nil, fmt.Errorf("list user tables in %s: %w", schema, err)
	}
	defer func() { _ = rows.Close() }()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan user table name: %w", err)
		}
		tables = append(tables, name)
	}
	return tables, rows.Err()
}

func listAckProofTruncateTriggerTables(ctx context.Context, q ackProofSQLQueryer, schema string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `
SELECT DISTINCT c.relname
FROM pg_trigger AS t
JOIN pg_class AS c ON c.oid = t.tgrelid
JOIN pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = $1
  AND NOT t.tgisinternal
  AND pg_get_triggerdef(t.oid) ~* '\yTRUNCATE\y'
ORDER BY c.relname
`, schema)
	if err != nil {
		return nil, fmt.Errorf("list ON TRUNCATE trigger tables in %s: %w", schema, err)
	}
	defer func() { _ = rows.Close() }()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan ON TRUNCATE trigger table: %w", err)
		}
		tables = append(tables, name)
	}
	return tables, rows.Err()
}

func listAckProofNonEmptyTables(
	ctx context.Context,
	q ackProofSQLQueryer,
	schema string,
	tables []string,
) ([]string, error) {
	if len(tables) == 0 {
		return nil, nil
	}
	// Check all tables in one round trip via UNION ALL of EXISTS probes.
	parts := make([]string, len(tables))
	for i, tbl := range tables {
		parts[i] = fmt.Sprintf(
			"SELECT %d AS ord, EXISTS (SELECT 1 FROM %s.%s LIMIT 1) AS has_rows",
			i,
			quoteSQLIdentifier(schema),
			quoteSQLIdentifier(tbl),
		)
	}
	rows, err := q.QueryContext(ctx, strings.Join(parts, " UNION ALL "))
	if err != nil {
		return nil, fmt.Errorf("probe non-empty tables in %s: %w", schema, err)
	}
	defer func() { _ = rows.Close() }()
	var nonEmpty []string
	for rows.Next() {
		var ord int
		var hasRows bool
		if err := rows.Scan(&ord, &hasRows); err != nil {
			return nil, fmt.Errorf("scan table non-empty probe: %w", err)
		}
		if hasRows {
			nonEmpty = append(nonEmpty, tables[ord])
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Strings(nonEmpty)
	return nonEmpty, nil
}

func listAckProofFKEdges(
	ctx context.Context,
	q ackProofSQLQueryer,
	schema string,
	tables []string,
) ([]ackProofFKEdge, error) {
	if len(tables) == 0 {
		return nil, nil
	}
	tableSet := make(map[string]struct{}, len(tables))
	for _, tbl := range tables {
		tableSet[tbl] = struct{}{}
	}
	rows, err := q.QueryContext(ctx, `
SELECT child.relname, parent.relname
FROM pg_constraint AS con
JOIN pg_namespace AS ns ON ns.oid = con.connamespace
JOIN pg_class AS child ON child.oid = con.conrelid
JOIN pg_class AS parent ON parent.oid = con.confrelid
JOIN pg_namespace AS parent_ns ON parent_ns.oid = parent.relnamespace
WHERE con.contype = 'f'
  AND ns.nspname = $1
  AND parent_ns.nspname = $1
ORDER BY child.relname, parent.relname
`, schema)
	if err != nil {
		return nil, fmt.Errorf("list FK edges in %s: %w", schema, err)
	}
	defer func() { _ = rows.Close() }()
	var edges []ackProofFKEdge
	for rows.Next() {
		var child, parent string
		if err := rows.Scan(&child, &parent); err != nil {
			return nil, fmt.Errorf("scan FK edge: %w", err)
		}
		if _, ok := tableSet[child]; !ok {
			continue
		}
		if _, ok := tableSet[parent]; !ok {
			continue
		}
		edges = append(edges, ackProofFKEdge{child: child, parent: parent})
	}
	return edges, rows.Err()
}

func listAckProofInsertableColumns(
	ctx context.Context,
	q ackProofSQLQueryer,
	schema string,
	table string,
) (columns []string, hasAlwaysIdentity bool, err error) {
	rows, err := q.QueryContext(ctx, `
SELECT a.attname, a.attidentity
FROM pg_attribute AS a
JOIN pg_class AS c ON c.oid = a.attrelid
JOIN pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = $1
  AND c.relname = $2
  AND a.attnum > 0
  AND NOT a.attisdropped
  AND a.attgenerated = ''
ORDER BY a.attnum
`, schema, table)
	if err != nil {
		return nil, false, fmt.Errorf("list columns for %s.%s: %w", schema, table, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var name, identity string
		if err := rows.Scan(&name, &identity); err != nil {
			return nil, false, fmt.Errorf("scan column for %s.%s: %w", schema, table, err)
		}
		columns = append(columns, name)
		if identity == "a" {
			hasAlwaysIdentity = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(columns) == 0 {
		return nil, false, fmt.Errorf("no insertable columns found for %s.%s", schema, table)
	}
	return columns, hasAlwaysIdentity, nil
}

func captureAckProofSequences(
	ctx context.Context,
	q ackProofSQLQueryer,
	schema string,
) ([]ackProofSequenceBaseline, error) {
	rows, err := q.QueryContext(ctx, `
SELECT c.relname
FROM pg_class AS c
JOIN pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = $1
  AND c.relkind = 'S'
ORDER BY c.relname
`, schema)
	if err != nil {
		return nil, fmt.Errorf("list sequences in %s: %w", schema, err)
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan sequence name: %w", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	seqs := make([]ackProofSequenceBaseline, 0, len(names))
	for _, name := range names {
		var lastVal int64
		var isCalled bool
		query := fmt.Sprintf("SELECT last_value, is_called FROM %s.%s", quoteSQLIdentifier(schema), quoteSQLIdentifier(name))
		if err := q.QueryRowContext(ctx, query).Scan(&lastVal, &isCalled); err != nil {
			return nil, fmt.Errorf("read sequence state %s.%s: %w", schema, name, err)
		}
		seqs = append(seqs, ackProofSequenceBaseline{
			name:      name,
			lastValue: lastVal,
			isCalled:  isCalled,
		})
	}
	return seqs, nil
}

// orderAckProofSeededTables returns tables sorted so every FK parent precedes
// its child, breaking ties alphabetically. Self-references are ignored. Any
// cycle returns an error so callers never attempt a broken insert order.
func orderAckProofSeededTables(tables []string, edges []ackProofFKEdge) ([]string, error) {
	unique := make([]string, 0, len(tables))
	seen := make(map[string]struct{}, len(tables))
	for _, tbl := range tables {
		if _, ok := seen[tbl]; ok {
			continue
		}
		seen[tbl] = struct{}{}
		unique = append(unique, tbl)
	}
	sort.Strings(unique)

	inDegree := make(map[string]int, len(unique))
	children := make(map[string][]string, len(unique))
	edgeSeen := map[ackProofFKEdge]struct{}{}
	for _, edge := range edges {
		if edge.child == edge.parent {
			continue
		}
		if _, ok := seen[edge.child]; !ok {
			continue
		}
		if _, ok := seen[edge.parent]; !ok {
			continue
		}
		if _, dup := edgeSeen[edge]; dup {
			continue
		}
		edgeSeen[edge] = struct{}{}
		children[edge.parent] = append(children[edge.parent], edge.child)
		inDegree[edge.child]++
	}
	for parent := range children {
		sort.Strings(children[parent])
	}

	ready := make([]string, 0, len(unique))
	for _, tbl := range unique {
		if inDegree[tbl] == 0 {
			ready = append(ready, tbl)
		}
	}

	ordered := make([]string, 0, len(unique))
	for len(ready) > 0 {
		curr := ready[0]
		ready = ready[1:]
		ordered = append(ordered, curr)
		for _, child := range children[curr] {
			inDegree[child]--
			if inDegree[child] == 0 {
				idx, _ := slices.BinarySearch(ready, child)
				ready = slices.Insert(ready, idx, child)
			}
		}
	}
	if len(ordered) != len(unique) {
		var cycle []string
		for _, tbl := range unique {
			if inDegree[tbl] > 0 {
				cycle = append(cycle, tbl)
			}
		}
		return nil, fmt.Errorf("seeded table FK cycle prevents deterministic restore: %s", strings.Join(cycle, ", "))
	}
	return ordered, nil
}

func buildAckProofSeedRestoreSQL(workSchema, baselineSchema string, tbl ackProofSeededTable) string {
	cols := make([]string, len(tbl.columns))
	for i, col := range tbl.columns {
		cols[i] = quoteSQLIdentifier(col)
	}
	colList := strings.Join(cols, ", ")
	override := ""
	if tbl.hasAlwaysIdentity {
		override = " OVERRIDING SYSTEM VALUE"
	}
	return fmt.Sprintf(
		"INSERT INTO %s.%s (%s)%s SELECT %s FROM %s.%s",
		quoteSQLIdentifier(workSchema),
		quoteSQLIdentifier(tbl.name),
		colList,
		override,
		colList,
		quoteSQLIdentifier(baselineSchema),
		quoteSQLIdentifier(tbl.name),
	)
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/security/cipher/detect"
)

// secretLines235SQL and secretLines472SQL are the frozen pre-squash
// 235/472 function-replacement statements, replayed verbatim below
// (Wave 2A folded both into the baseline; only the 472 form ships).
const secretLines138SQL = `CREATE TABLE IF NOT EXISTS content_file_secret_lines (
    repo_id TEXT NOT NULL,
    relative_path TEXT NOT NULL,
    line_number INTEGER NOT NULL,
    language TEXT NOT NULL,
    finding_kind TEXT NOT NULL,
    line_text TEXT NOT NULL,
    suppressed BOOLEAN GENERATED ALWAYS AS (
        strpos(lower(relative_path), '_test.') > 0 OR strpos(lower(relative_path), '/testdata/') > 0 OR strpos(lower(relative_path), '/fixtures/') > 0 OR strpos(lower(relative_path), '/examples/') > 0 OR strpos(lower(line_text), 'example') > 0 OR strpos(lower(line_text), 'dummy') > 0 OR strpos(lower(line_text), 'placeholder') > 0 OR strpos(lower(line_text), 'changeme') > 0
    ) STORED,
    PRIMARY KEY (repo_id, relative_path, line_number),
    FOREIGN KEY (repo_id, relative_path) REFERENCES content_files (repo_id, relative_path)
        ON DELETE CASCADE ON UPDATE CASCADE
);

-- No further index: the primary key is both the ORDER BY prefix and the
-- repo_id filter prefix. Never index line_text.

CREATE OR REPLACE FUNCTION eshu_secret_line_findings(file_content TEXT)
RETURNS TABLE (line_number INTEGER, line_text TEXT, finding_kind TEXT)
LANGUAGE sql
STABLE
PARALLEL SAFE
AS $fn$
    SELECT d.line_number, d.line_text, d.finding_kind
    FROM (
        SELECT
            lines.line_number::int AS line_number,
            lines.line_text,
            CASE
                WHEN lines.line_text ~* 'AKIA[0-9A-Z]{16}' THEN 'aws_access_key'
                WHEN lines.line_text ~* '-----BEGIN [A-Z ]*PRIVATE KEY-----' THEN 'private_key'
                WHEN lines.line_text ~* 'xox[baprs]-[A-Za-z0-9-]{10,}' THEN 'slack_token'
                WHEN lines.line_text ~* '(api[_-]?key|apikey|token)[[:space:]]*[:=]' THEN 'api_token'
                WHEN lines.line_text ~* '(password|passwd|pwd)[[:space:]]*[:=]' THEN 'password_literal'
                WHEN lines.line_text ~* '(secret|client[_-]?secret|private[_-]?key|authorization)[[:space:]]*[:=]' THEN 'secret_literal'
                ELSE ''
            END AS finding_kind
        FROM regexp_split_to_table(file_content, E'\n') WITH ORDINALITY AS lines(line_text, line_number)
        WHERE file_content ~* '(password|passwd|pwd|api[_-]?key|apikey|token|secret|client[_-]?secret|private[_-]?key|authorization)[[:space:]]*[:=][[:space:]]*[''"]?[A-Za-z0-9_./+=:@!#$%^-]{6,}|AKIA[0-9A-Z]{16}|sk_live_[A-Za-z0-9]{8,}|xox[baprs]-[A-Za-z0-9-]{10,}|-----BEGIN [A-Z ]*PRIVATE KEY-----'
          AND lines.line_text ~* '(password|passwd|pwd|api[_-]?key|apikey|token|secret|client[_-]?secret|private[_-]?key|authorization)[[:space:]]*[:=][[:space:]]*[''"]?[A-Za-z0-9_./+=:@!#$%^-]{6,}|AKIA[0-9A-Z]{16}|sk_live_[A-Za-z0-9]{8,}|xox[baprs]-[A-Za-z0-9-]{10,}|-----BEGIN [A-Z ]*PRIVATE KEY-----'
    ) AS d
    WHERE d.finding_kind <> ''
$fn$;

-- Trigger functions are plpgsql and VOLATILE (the default) on purpose: each
-- statement then takes a fresh READ COMMITTED snapshot, which the
-- concurrent-upsert interleaving relies on (the second writer blocks on the
-- content_files row lock, then derives from the content it committed over).
--
-- Both triggers are statement-level with transition tables, like migration
-- 109. INSERT ... ON CONFLICT DO UPDATE fires both: inserted rows land in the
-- INSERT trigger's new_rows and updated rows in the UPDATE trigger's. A
-- transition-table trigger cannot name UPDATE OF columns, so the UPDATE
-- trigger fires on every UPDATE and its body keeps only rows whose content or
-- language changed; an unchanged re-upsert derives nothing. A primary-key
-- moving UPDATE is cascaded by the foreign key first (RI triggers are
-- row-level and run before statement-level AFTER triggers); the body then
-- re-derives because no old row carries the new key. There is no DELETE
-- trigger: the foreign key cascade covers single, batch, and retention
-- deletes.
CREATE OR REPLACE FUNCTION content_file_secret_lines_derive_inserted()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    INSERT INTO content_file_secret_lines (repo_id, relative_path, line_number, language, finding_kind, line_text)
    SELECT n.repo_id, n.relative_path, d.line_number, coalesce(n.language, ''), d.finding_kind, d.line_text
    FROM new_rows n CROSS JOIN LATERAL eshu_secret_line_findings(n.content) d;
    RETURN NULL;
END;
$$;

CREATE OR REPLACE FUNCTION content_file_secret_lines_derive_updated()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    DELETE FROM content_file_secret_lines s USING new_rows n
    WHERE s.repo_id = n.repo_id AND s.relative_path = n.relative_path
      AND NOT EXISTS (
          SELECT 1 FROM old_rows o
          WHERE o.repo_id = n.repo_id AND o.relative_path = n.relative_path
            AND o.content IS NOT DISTINCT FROM n.content
            AND o.language IS NOT DISTINCT FROM n.language);
    -- The changed set is materialized so the planner cannot push the derivation
    -- function's inlined file-level regex below the unchanged-row anti join:
    -- without the fence an unchanged re-upsert still paid the regex on every
    -- file (#7125 profile).
    WITH changed AS MATERIALIZED (
        SELECT n.repo_id, n.relative_path, n.language, n.content
        FROM new_rows n
        WHERE NOT EXISTS (
            SELECT 1 FROM old_rows o
            WHERE o.repo_id = n.repo_id AND o.relative_path = n.relative_path
              AND o.content IS NOT DISTINCT FROM n.content
              AND o.language IS NOT DISTINCT FROM n.language)
    )
    INSERT INTO content_file_secret_lines (repo_id, relative_path, line_number, language, finding_kind, line_text)
    SELECT c.repo_id, c.relative_path, d.line_number, coalesce(c.language, ''), d.finding_kind, d.line_text
    FROM changed c CROSS JOIN LATERAL eshu_secret_line_findings(c.content) d;
    RETURN NULL;
END;
$$;

-- Bulk-load gate. A session that ran SET eshu.secret_lines_derive = 'deferred'
-- (DeferredSessionSQL in storage/postgres/secret/lines, opened by bootstrap-index only) skips both
-- triggers. Its content writes leave content_file_secret_lines behind until the
-- post-collection finalizer rebuilds it and publishes 'ready' in
-- content_file_secret_lines_state; readers use the legacy scan while the state
-- is not 'ready'. The gate is a per-session setting, not ALTER TABLE ... DISABLE
-- TRIGGER: that DDL takes ACCESS EXCLUSIVE-class locks on content_files and
-- would silence every other writer (ingester, projector, manual SQL) too. A
-- session that loses the setting (for example behind a connection pooler that
-- drops or never forwards it) simply keeps deriving, which is correct and only
-- slower. The opposite direction is not safe: a transaction-mode pooler does
-- not reset session settings between clients, so the SET can stay on a server
-- connection later handed to another binary, whose writes then skip derivation
-- while the state is 'ready'. bootstrap-index must not run through such a
-- pooler (docs/internal/evidence/6793-infra-read-model-fence.md records the same
-- leak class for eshu.infra_inventory_writer). The same
-- transition-table trade-off as migration 109's fence applies: PostgreSQL
-- still captures the transition tuples before the WHEN runs.
DROP TRIGGER IF EXISTS content_files_secret_lines_insert ON content_files;
CREATE TRIGGER content_files_secret_lines_insert
    AFTER INSERT ON content_files
    REFERENCING NEW TABLE AS new_rows
    FOR EACH STATEMENT
    WHEN (current_setting('eshu.secret_lines_derive', true) IS DISTINCT FROM 'deferred')
    EXECUTE FUNCTION content_file_secret_lines_derive_inserted();

DROP TRIGGER IF EXISTS content_files_secret_lines_update ON content_files;
CREATE TRIGGER content_files_secret_lines_update
    AFTER UPDATE ON content_files
    REFERENCING OLD TABLE AS old_rows NEW TABLE AS new_rows
    FOR EACH STATEMENT
    WHEN (current_setting('eshu.secret_lines_derive', true) IS DISTINCT FROM 'deferred')
    EXECUTE FUNCTION content_file_secret_lines_derive_updated();

-- Readiness of the side table (the content_substring_index_state precedent from
-- migration 057). 'ready' means every content_files row's findings are in
-- content_file_secret_lines. bootstrap-index moves it to 'not_built' and bumps
-- epoch before its first deferred write, the finalizer publishes 'ready' only
-- for the epoch it claimed, so a later bulk load cannot be published by an
-- earlier finalizer. A fresh install and this migration's own backfill end
-- 'ready' (below).
CREATE TABLE IF NOT EXISTS content_file_secret_lines_state (
    singleton BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    state TEXT NOT NULL CHECK (state IN ('not_built', 'building', 'ready', 'failed')),
    epoch BIGINT NOT NULL DEFAULT 1,
    build_started_at TIMESTAMPTZ NULL,
    build_completed_at TIMESTAMPTZ NULL,
    failed_at TIMESTAMPTZ NULL,
    failure_class TEXT NOT NULL DEFAULT ''
        CHECK (failure_class IN ('', 'backfill_failed')),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);

-- Backfill every existing content_files row. ON CONFLICT DO NOTHING keeps a
-- re-run of this file idempotent. The migration tracker never re-applies an
-- applied checksum, so the table is empty on the one real apply.
INSERT INTO content_file_secret_lines (repo_id, relative_path, line_number, language, finding_kind, line_text)
SELECT f.repo_id, f.relative_path, d.line_number, coalesce(f.language, ''), d.finding_kind, d.line_text
FROM content_files f CROSS JOIN LATERAL eshu_secret_line_findings(f.content) d
ON CONFLICT DO NOTHING;

-- The backfill above made the table current for every existing row, so the
-- state starts 'ready'. DO NOTHING keeps a re-run from resetting a bulk load in
-- flight.
INSERT INTO content_file_secret_lines_state (singleton, state, build_completed_at)
VALUES (TRUE, 'ready', clock_timestamp())
ON CONFLICT (singleton) DO NOTHING;`

const secretLines235SQL = `CREATE OR REPLACE FUNCTION eshu_secret_line_findings(file_content TEXT)
RETURNS TABLE (line_number INTEGER, line_text TEXT, finding_kind TEXT)
LANGUAGE sql
STABLE
PARALLEL SAFE
AS $fn$
    SELECT d.line_number, d.line_text, d.finding_kind
    FROM (
        SELECT
            lines.line_number::int AS line_number,
            lines.line_text,
            CASE
                WHEN lines.line_text ~ 'REDACTED_aws_access_key' THEN 'aws_access_key'
                WHEN lines.line_text ~ 'REDACTED_private_key' THEN 'private_key'
                WHEN lines.line_text ~ 'REDACTED_slack_token' THEN 'slack_token'
                WHEN lines.line_text ~ 'REDACTED_api_token' THEN 'api_token'
                WHEN lines.line_text ~ 'REDACTED_password_literal' THEN 'password_literal'
                WHEN lines.line_text ~ 'REDACTED_secret_literal' THEN 'secret_literal'
                WHEN lines.line_text ~* 'AKIA[0-9A-Z]{16}' THEN 'aws_access_key'
                WHEN lines.line_text ~* '-----BEGIN [A-Z ]*PRIVATE KEY-----' THEN 'private_key'
                WHEN lines.line_text ~* 'xox[baprs]-[A-Za-z0-9-]{10,}' THEN 'slack_token'
                WHEN lines.line_text ~* '(api[_-]?key|apikey|token)[[:space:]]*[:=]' THEN 'api_token'
                WHEN lines.line_text ~* '(password|passwd|pwd)[[:space:]]*[:=]' THEN 'password_literal'
                WHEN lines.line_text ~* '(secret|client[_-]?secret|private[_-]?key|authorization)[[:space:]]*[:=]' THEN 'secret_literal'
                WHEN lines.line_text ~* '(api[_-]?key|apikey|token)s?[''"]?[[:space:]]*[:=]' THEN 'api_token'
                WHEN lines.line_text ~* '(password|passwd|pwd)s?[''"]?[[:space:]]*[:=]' THEN 'password_literal'
                WHEN lines.line_text ~* '(secret|client[_-]?secret|private[_-]?key|authorization|npm[_-]?auth[_-]?ident|credential)s?[''"]?[[:space:]]*[:=]' THEN 'secret_literal'
                WHEN lines.line_text ~* '//[^/?#@[:space:]:]+:[^/?#@[:space:]]+@' THEN 'password_literal'
                ELSE ''
            END AS finding_kind
        FROM regexp_split_to_table(file_content, E'\n') WITH ORDINALITY AS lines(line_text, line_number)
        WHERE (strpos(file_content, 'REDACTED_') > 0 OR file_content ~* '(password|passwd|pwd|api[_-]?key|apikey|token|secret|client[_-]?secret|private[_-]?key|authorization|npm[_-]?auth[_-]?ident)[''"]?[[:space:]]*[:=][[:space:]]*[''"]?[A-Za-z0-9_./+=:@!#$%^-]{6,}|AKIA[0-9A-Z]{16}|sk_live_[A-Za-z0-9]{8,}|xox[baprs]-[A-Za-z0-9-]{10,}|-----BEGIN [A-Z ]*PRIVATE KEY-----|//[^/?#@[:space:]:]+:[^/?#@[:space:]]+@|(password|passwd|pwd|api[_-]?key|apikey|token|secret|credential)s?[[:space:]]*=[[:space:]]*[{][ \t]*\r?(\n|$)')
          AND (strpos(lines.line_text, 'REDACTED_') > 0 OR lines.line_text ~* '(password|passwd|pwd|api[_-]?key|apikey|token|secret|client[_-]?secret|private[_-]?key|authorization|npm[_-]?auth[_-]?ident)[''"]?[[:space:]]*[:=][[:space:]]*[''"]?[A-Za-z0-9_./+=:@!#$%^-]{6,}|AKIA[0-9A-Z]{16}|sk_live_[A-Za-z0-9]{8,}|xox[baprs]-[A-Za-z0-9-]{10,}|-----BEGIN [A-Z ]*PRIVATE KEY-----|//[^/?#@[:space:]:]+:[^/?#@[:space:]]+@|(password|passwd|pwd|api[_-]?key|apikey|token|secret|credential)s?[[:space:]]*=[[:space:]]*[{][ \t]*\r?(\n|$)')
    ) AS d
    WHERE d.finding_kind <> ''
$fn$;

UPDATE content_file_secret_lines_state
SET state = 'not_built',
    epoch = epoch + 1,
    policy_version = 235,
    build_started_at = NULL,
    build_completed_at = NULL,
    failed_at = NULL,
    failure_class = '',
    updated_at = clock_timestamp()
WHERE singleton = TRUE
  AND policy_version < 235;`

const secretLines472SQL = `CREATE OR REPLACE FUNCTION eshu_secret_line_findings(file_content TEXT)
RETURNS TABLE (line_number INTEGER, line_text TEXT, finding_kind TEXT)
LANGUAGE sql
STABLE
PARALLEL SAFE
AS $fn$
    SELECT d.line_number, d.line_text, d.finding_kind
    FROM (
        SELECT
            lines.line_number::int AS line_number,
            lines.line_text,
            CASE
                WHEN sanitized.scan_text ~ 'REDACTED_aws_access_key' THEN 'aws_access_key'
                WHEN sanitized.scan_text ~ 'REDACTED_private_key' THEN 'private_key'
                WHEN sanitized.scan_text ~ 'REDACTED_slack_token' THEN 'slack_token'
                WHEN sanitized.scan_text ~ 'REDACTED_api_token' THEN 'api_token'
                WHEN sanitized.scan_text ~ 'REDACTED_password_literal' THEN 'password_literal'
                WHEN sanitized.scan_text ~ 'REDACTED_secret_literal' THEN 'secret_literal'
                WHEN sanitized.scan_text ~* 'AKIA[0-9A-Z]{16}' THEN 'aws_access_key'
                WHEN sanitized.scan_text ~* '-----BEGIN [A-Z ]*PRIVATE KEY-----' THEN 'private_key'
                WHEN sanitized.scan_text ~* 'xox[baprs]-[A-Za-z0-9-]{10,}' THEN 'slack_token'
                WHEN sanitized.scan_text ~* '(api[_-]?key|apikey|token)[[:space:]]*[:=]' THEN 'api_token'
                WHEN sanitized.scan_text ~* '(password|passwd|pwd)[[:space:]]*[:=]' THEN 'password_literal'
                WHEN sanitized.scan_text ~* '(secret|client[_-]?secret|private[_-]?key|authorization)[[:space:]]*[:=]' THEN 'secret_literal'
                WHEN sanitized.scan_text ~* '(api[_-]?key|apikey|token)s?[''"]?[[:space:]]*[:=]' THEN 'api_token'
                WHEN sanitized.scan_text ~* '(password|passwd|pwd)s?[''"]?[[:space:]]*[:=]' THEN 'password_literal'
                WHEN sanitized.scan_text ~* '(secret|client[_-]?secret|private[_-]?key|authorization|npm[_-]?auth[_-]?ident|credential)s?[''"]?[[:space:]]*[:=]' THEN 'secret_literal'
                WHEN sanitized.scan_text ~* '//[^/?#@[:space:]:]+:[^/?#@[:space:]]+@' THEN 'password_literal'
                ELSE ''
            END AS finding_kind
        FROM regexp_split_to_table(file_content, E'\n') WITH ORDINALITY AS lines(line_text, line_number)
        CROSS JOIN LATERAL (
            SELECT CASE
                WHEN strpos(lower(lines.line_text), 'arn:') > 0
                THEN regexp_replace(lines.line_text, '((password|passwd|pwd|api[_-]?key|apikey|token|secret|client[_-]?secret|private[_-]?key|authorization|npm[_-]?auth[_-]?ident|credential)s?[''"]?[[:space:]]*[:=][[:space:]]*[''"]?)?arn:(aws(-[a-z0-9-]+)?|\$\{[A-Za-z0-9_.:-]+\}):(secretsmanager|kms):([a-z0-9*-]*|\$\{[A-Za-z0-9_.:-]+\}):([0-9*]*|\$\{[A-Za-z0-9_.:-]+\}):(secret|key|alias)[:/][A-Za-z0-9_./+=:@*-]*', ';', 'gi')
                ELSE lines.line_text
            END AS scan_text
        ) AS sanitized
        WHERE (strpos(file_content, 'REDACTED_') > 0 OR file_content ~* '(password|passwd|pwd|api[_-]?key|apikey|token|secret|client[_-]?secret|private[_-]?key|authorization|npm[_-]?auth[_-]?ident)[''"]?[[:space:]]*[:=][[:space:]]*[''"]?[A-Za-z0-9_./+=:@!#$%^-]{6,}|AKIA[0-9A-Z]{16}|sk_live_[A-Za-z0-9]{8,}|xox[baprs]-[A-Za-z0-9-]{10,}|-----BEGIN [A-Z ]*PRIVATE KEY-----|//[^/?#@[:space:]:]+:[^/?#@[:space:]]+@|(password|passwd|pwd|api[_-]?key|apikey|token|secret|credential)s?[[:space:]]*=[[:space:]]*[{][ \t]*\r?(\n|$)')
          AND (strpos(lines.line_text, 'REDACTED_') > 0 OR lines.line_text ~* '(password|passwd|pwd|api[_-]?key|apikey|token|secret|client[_-]?secret|private[_-]?key|authorization|npm[_-]?auth[_-]?ident)[''"]?[[:space:]]*[:=][[:space:]]*[''"]?[A-Za-z0-9_./+=:@!#$%^-]{6,}|AKIA[0-9A-Z]{16}|sk_live_[A-Za-z0-9]{8,}|xox[baprs]-[A-Za-z0-9-]{10,}|-----BEGIN [A-Z ]*PRIVATE KEY-----|//[^/?#@[:space:]:]+:[^/?#@[:space:]]+@|(password|passwd|pwd|api[_-]?key|apikey|token|secret|credential)s?[[:space:]]*=[[:space:]]*[{][ \t]*\r?(\n|$)')
          AND (strpos(sanitized.scan_text, 'REDACTED_') > 0 OR sanitized.scan_text ~* '(password|passwd|pwd|api[_-]?key|apikey|token|secret|client[_-]?secret|private[_-]?key|authorization|npm[_-]?auth[_-]?ident)[''"]?[[:space:]]*[:=][[:space:]]*[''"]?[A-Za-z0-9_./+=:@!#$%^-]{6,}|AKIA[0-9A-Z]{16}|sk_live_[A-Za-z0-9]{8,}|xox[baprs]-[A-Za-z0-9-]{10,}|-----BEGIN [A-Z ]*PRIVATE KEY-----|//[^/?#@[:space:]:]+:[^/?#@[:space:]]+@|(password|passwd|pwd|api[_-]?key|apikey|token|secret|credential)s?[[:space:]]*=[[:space:]]*[{][ \t]*\r?(\n|$)')
    ) AS d
    WHERE d.finding_kind <> ''
$fn$;

UPDATE content_file_secret_lines_state
SET state = 'not_built',
    epoch = epoch + 1,
    policy_version = 472,
    build_started_at = NULL,
    build_completed_at = NULL,
    failed_at = NULL,
    failure_class = '',
    updated_at = clock_timestamp()
WHERE singleton = TRUE
  AND policy_version < 472;`

func secretLinesMigrationSQLByName(t *testing.T, name string) string {
	t.Helper()
	switch name {
	case "content_file_secret_lines":
		return secretLines138SQL
	case "content_file_secret_lines_marker_policy":
		return secretLines235SQL
	case "content_file_secret_lines_arn_exclusion":
		return secretLines472SQL
	}
	t.Fatalf("migration %s not found in bootstrap definitions", name)
	return ""
}

type secretLinesPolicyState struct {
	state   string
	epoch   int64
	version int64
}

func readSecretLinesPolicyState(t *testing.T, ctx context.Context, db *sql.DB) secretLinesPolicyState {
	t.Helper()
	var s secretLinesPolicyState
	if err := db.QueryRowContext(ctx, `SELECT state, epoch, policy_version FROM content_file_secret_lines_state WHERE singleton`).Scan(&s.state, &s.epoch, &s.version); err != nil {
		t.Fatal(err)
	}
	return s
}

func secretLinesFunctionIsCaseSensitive(t *testing.T, ctx context.Context, db *sql.DB) bool {
	t.Helper()
	var definition string
	if err := db.QueryRowContext(ctx, `SELECT pg_get_functiondef('eshu_secret_line_findings(text)'::regprocedure)`).Scan(&definition); err != nil {
		t.Fatal(err)
	}
	return strings.Contains(definition, "~ 'REDACTED_aws_access_key'")
}

func TestSecretLinesPolicyMigrationFlipsReadinessOnceLive(t *testing.T) {
	ctx, db := openSecretLinesDatabase(t)
	m235 := secretLinesMigrationSQLByName(t, "content_file_secret_lines_marker_policy")
	m472 := secretLinesMigrationSQLByName(t, "content_file_secret_lines_arn_exclusion")

	// A fresh bootstrap: 138 seeds ready at epoch 1, 234 adds the column at
	// 138, 235 replaces the function and flips readiness to epoch 2 / policy 235,
	// and 472 replaces the function with ARN exclusion and flips to epoch 3 / policy 472.
	if got := readSecretLinesPolicyState(t, ctx, db); got != (secretLinesPolicyState{"not_built", 3, 472}) {
		t.Fatalf("after bootstrap state = %+v, want not_built epoch 3 policy_version 472", got)
	}
	if !secretLinesFunctionIsCaseSensitive(t, ctx, db) {
		t.Fatal("eshu_secret_line_findings does not match the marker arm with ~")
	}
	var kind string
	if err := db.QueryRowContext(ctx, `SELECT coalesce((SELECT finding_kind FROM eshu_secret_line_findings('redacted_slack_token = abcdefghij')), '')`).Scan(&kind); err != nil {
		t.Fatal(err)
	}
	if kind != "api_token" {
		t.Fatalf("a lower-case marker spelling classified as %q, want api_token (its key arm)", kind)
	}
	// Migration 472 (#12420): AWS Secrets Manager and KMS ARN references
	// produce no finding while a real secret on the same line stays flagged,
	// matching Go detect.Finding for exact engine parity.
	for _, tc := range []struct {
		line string
		want string
	}{
		{`"ParameterValue": "arn:aws:secretsmanager:us-east-1:123456789012:secret:prod/db-AbCdEf"`, ""},
		{`"SecretArn": "arn:aws:secretsmanager:us-east-1:123456789012:secret:prod/db-AbCdEf"`, ""},
		{`secret = "arn:aws-us-gov:secretsmanager:us-gov-west-1:123456789012:secret:gov/db-AbCdEf"`, ""},
		{`"KmsKeySecret": "arn:aws:kms:us-east-1:123456789012:key/12345678-1234-1234-1234-1234567890ab"`, ""},
		{`api_key = "arn:aws:kms:us-east-1:123456789012:alias/my-prod-key"`, ""},
		{`valueFrom: "arn:aws:secretsmanager:us-east-1:123456789012:secret:prod/db-AbCdEf:password::"`, ""},
		{`secret = "arn:aws:secretsmanager:us-east-1:123456789012:secret:REDACTED_foo"`, ""},
		{`secret = "arn:aws:secretsmanager:us-east-1:123456789012:secret:REDACTED_api_token"`, ""},
		{`"SecretArn": "arn:aws:secretsmanager:us-east-1:123456789012:secret:prod/db-AbCdEf", "password": "SuperSecret123!"`, "password_literal"},
		{`api_key = "arn:aws:kms:us-east-1:123456789012:alias/my-prod-key", password = "SuperSecret123!"`, "password_literal"},
		{`KmsKeySecret = "arn:aws:kms:us-east-1:123456789012:key/12345678-1234-1234-1234-1234567890ab", password = "SuperSecret123!"`, "password_literal"},
		{`secret = "arn:aws:secretsmanager:us-east-1:123456789012:secret:prod/db-AbCdEf", api_key = "sk_live_1234567890abcdef"`, "api_token"},
		{`secret_arn = "arn:aws:secretsmanager:us-east-1:123456789012:secret:prod/db-AbCdEf" # AKIAIOSFODNN7EXAMPLE`, "aws_access_key"},
	} {
		var gotKind string
		if err := db.QueryRowContext(ctx, `SELECT coalesce((SELECT finding_kind FROM eshu_secret_line_findings($1)), '')`, tc.line).Scan(&gotKind); err != nil {
			t.Fatalf("eshu_secret_line_findings(%q): %v", tc.line, err)
		}
		if gotKind != tc.want {
			t.Fatalf("eshu_secret_line_findings(%q) = %q, want %q", tc.line, gotKind, tc.want)
		}
		goKind := detect.Finding(tc.line)
		if goKind != gotKind {
			t.Fatalf("engine parity mismatch for %q: Go detect.Finding = %q, Postgres eshu_secret_line_findings = %q", tc.line, goKind, gotKind)
		}
	}

	// The local supervisor re-applies every migration at each start: 235 and 472
	// must change nothing on a second apply once policy_version is 472.
	if _, err := db.ExecContext(ctx, m472); err != nil {
		t.Fatalf("re-apply 472: %v", err)
	}
	if got := readSecretLinesPolicyState(t, ctx, db); got != (secretLinesPolicyState{"not_built", 3, 472}) {
		t.Fatalf("after re-apply 472 state = %+v, want it unchanged", got)
	}

	// An upgrade from each prior state of a 138-era database gains one epoch
	// and lands on not_built under policy 235, then upgrades cleanly to 472.
	for _, prior := range []string{"ready", "building", "failed"} {
		if _, err := db.ExecContext(ctx, `UPDATE content_file_secret_lines_state SET state = $1, epoch = 10, policy_version = 138 WHERE singleton`, prior); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, m235); err != nil {
			t.Fatalf("apply 235 over %s: %v", prior, err)
		}
		if got := readSecretLinesPolicyState(t, ctx, db); got != (secretLinesPolicyState{"not_built", 11, 235}) {
			t.Fatalf("apply 235 over %s: state = %+v, want not_built epoch 11 policy_version 235", prior, got)
		}
		if _, err := db.ExecContext(ctx, m472); err != nil {
			t.Fatalf("apply 472 over %s: %v", prior, err)
		}
		if got := readSecretLinesPolicyState(t, ctx, db); got != (secretLinesPolicyState{"not_built", 12, 472}) {
			t.Fatalf("apply 472 over %s: state = %+v, want not_built epoch 12 policy_version 472", prior, got)
		}
	}
}

// TestSecretLinesPolicyMigrationIsOneTransactionLive holds the state row so
// 235's UPDATE blocks after its CREATE OR REPLACE FUNCTION has run, then reads
// the function from a third session: it must still be the old one, because
// the runner sends 235 as one simple-protocol query, which Postgres runs as a
// single transaction.
func TestSecretLinesPolicyMigrationIsOneTransactionLive(t *testing.T) {
	ctx, db := openSecretLinesDatabase(t)
	m234 := secretLinesMigrationSQLByName(t, "content_file_secret_lines_marker_policy")
	// Put a 138-era function and state back.
	m138 := secretLinesMigrationSQLByName(t, secretLinesMigrationName)
	if _, err := db.ExecContext(ctx, m138); err != nil {
		t.Fatalf("re-apply 138: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE content_file_secret_lines_state SET state = 'ready', epoch = 3, policy_version = 138 WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	if secretLinesFunctionIsCaseSensitive(t, ctx, db) {
		t.Fatal("setup: the 138 function is still the 235 one")
	}

	holder, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := holder.ExecContext(ctx, `SELECT 1 FROM content_file_secret_lines_state WHERE singleton FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	applied := make(chan error, 1)
	go func() {
		_, err := db.ExecContext(ctx, m234)
		applied <- err
	}()
	// Wait until the apply is blocked on the row lock, past its function
	// replace. pg_stat_activity truncates the query text, so match the wait.
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database() AND pid <> pg_backend_pid()`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("235 never blocked on the held state row")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if secretLinesFunctionIsCaseSensitive(t, ctx, db) {
		t.Fatal("a reader saw the new function while 235's UPDATE had not committed: the function replace committed alone")
	}
	if got := readSecretLinesPolicyState(t, ctx, db); got != (secretLinesPolicyState{"ready", 3, 138}) {
		t.Fatalf("state during the blocked apply = %+v, want ready epoch 3 policy_version 138", got)
	}
	if err := holder.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := <-applied; err != nil {
		t.Fatalf("apply 235: %v", err)
	}
	if !secretLinesFunctionIsCaseSensitive(t, ctx, db) {
		t.Fatal("after commit the function is not the 235 one")
	}
	if got := readSecretLinesPolicyState(t, ctx, db); got != (secretLinesPolicyState{"not_built", 4, 235}) {
		t.Fatalf("after commit state = %+v, want not_built epoch 4 policy_version 235", got)
	}
}

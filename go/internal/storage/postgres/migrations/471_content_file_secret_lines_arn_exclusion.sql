-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Hardcoded-secret detector: exclude AWS Secrets Manager and KMS ARN
-- references (#12420).
--
-- Replaces eshu_secret_line_findings from migration 235 (which is never edited)
-- and moves content_file_secret_lines_state to not_built in the same
-- transaction so the reducer's secret/lines repair rebuilds the side table
-- under policy_version 471.
--
-- AWS Secrets Manager and KMS ARNs (arn:aws:secretsmanager:... and
-- arn:aws:kms:..., including alternate partitions such as aws-us-gov/aws-cn,
-- IAM wildcards, and CloudFormation/Terraform ${...} interpolation tokens) are
-- resource identifiers rather than hardcoded credential literals. Previously,
-- ":secret:<name>" inside a Secrets Manager ARN matched keyPrefixPattern even
-- without a secret-named key, and assignments such as SecretArn or KmsKeySecret
-- flagged ARN values. This function neutralizes matched AWS Secrets Manager /
-- KMS ARN references on candidate lines with an inert ';' byte before
-- re-checking SQLPattern and running the classification CASE, so pure ARN
-- references produce zero findings while any real hardcoded secret on the same
-- line remains flagged with its true finding_kind.
--
-- The file-level prefilter and raw line-level prefilter stay unchanged, and
-- lines without "arn:" (case-insensitive) bypass regexp_replace entirely via
-- strpos(lower(lines.line_text), 'arn:') > 0, avoiding regex overhead on
-- non-ARN lines.
--
-- Bound to go/internal/secret/detect (SQLPattern, AWSARNReferencePattern,
-- MarkerPrefix, ArmSources) by
-- go/internal/query/hardcoded_secret_migration_binding_test.go.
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
    policy_version = 471,
    build_started_at = NULL,
    build_completed_at = NULL,
    failed_at = NULL,
    failure_class = '',
    updated_at = clock_timestamp()
WHERE singleton = TRUE
  AND policy_version < 471;

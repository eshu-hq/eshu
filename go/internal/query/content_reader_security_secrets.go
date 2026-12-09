// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/codequery"
	"github.com/eshu-hq/eshu/go/internal/secret/detect"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	secretlines "github.com/eshu-hq/eshu/go/internal/storage/postgres/secret/lines"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// hardcodedSecretSQLPattern is the detector pattern migration 138 applies. It is
// the shared go/internal/secret/detect constant, so the collector's marker
// redactor (#8812) and this query layer cannot disagree about what a secret
// line is.
const hardcodedSecretSQLPattern = detect.SQLPattern

type hardcodedSecretReadinessHookContextKey struct{}

// The compile-time half of the #6060 interface-export tripwire for the
// source-reporting form of the secrets investigation read; the plain form is
// asserted in content_reader.go.
var _ codequery.HardcodedSecretSourceInvestigator = (*ContentReader)(nil)

// InvestigateHardcodedSecrets reads classified hardcoded-secret findings
// (AWS keys, private-key blocks, Slack tokens, and password/token/secret
// literal assignments). It is the source-blind form of
// InvestigateHardcodedSecretsWithSource, kept for callers that only need rows.
func (cr *ContentReader) InvestigateHardcodedSecrets(
	ctx context.Context,
	req codequery.HardcodedSecretInvestigationRequest,
) ([]codequery.HardcodedSecretFindingRow, error) {
	rows, _, err := cr.InvestigateHardcodedSecretsWithSource(ctx, req)
	return rows, err
}

// InvestigateHardcodedSecretsWithSource reads classified hardcoded-secret
// findings and reports which storage path served them. While
// content_file_secret_lines is published ready (migration 138, #7125) the read
// is an ordered primary-key scan of that side table that stops at LIMIT. While
// it is not (a bootstrap-index bulk load skipped the write-time derivation and
// its finalizer has not completed) the read runs the legacy content_files scan,
// returns identical rows more slowly, and says so through the returned source,
// the read-source counter, and a span attribute. It never returns a partial
// side-table answer: a ready side-table read rechecks readiness and reads rows
// through one read-only repeatable-read snapshot. A changed readiness state
// releases that snapshot before the legacy scan. The detection pattern
// (hardcodedSecretSQLPattern) and
// suppression rules (hardcodedSecretSQLSuppressionPredicate) stay the Go
// sources of truth that both paths and the migration are bound to. Suppressed
// rows are filtered unless req.IncludeSuppressed is set; Suppressions and
// Suppressed on each row are computed in Go from the row. It is the
// Postgres-backed fast path codequery.HardcodedSecretSourceInvestigator exposes
// to CodeHandler.hardcodedSecretRowsWithSource; without a satisfying store that
// caller returns errHardcodedSecretBackendUnavailable rather than a degraded
// scan.
func (cr *ContentReader) InvestigateHardcodedSecretsWithSource(
	ctx context.Context,
	req codequery.HardcodedSecretInvestigationRequest,
) ([]codequery.HardcodedSecretFindingRow, codequery.HardcodedSecretReadSource, error) {
	ctx, span := cr.tracer.Start(
		ctx, "postgres.query",
		trace.WithAttributes(
			attribute.String("db.system", "postgresql"),
			attribute.String("db.operation", "investigate_hardcoded_secrets"),
		),
	)
	defer span.End()

	source := codequery.HardcodedSecretReadSideTable
	ready, err := secretlines.ReadyWithRowQueryer(ctx, cr.db)
	if err != nil {
		span.RecordError(err)
		return nil, source, fmt.Errorf("investigate hardcoded secrets: %w", err)
	}
	if hook, _ := ctx.Value(hardcodedSecretReadinessHookContextKey{}).(func()); hook != nil {
		hook()
	}
	queryer := db.Queryer(cr.db)
	var snapshot db.ReadTransaction
	if ready {
		tx, err := cr.db.BeginReadOnlySnapshot(ctx)
		if err != nil {
			span.RecordError(err)
			return nil, source, fmt.Errorf("begin hardcoded secret read snapshot: %w", err)
		}
		defer func() { _ = tx.Rollback() }()

		ready, err = secretlines.ReadyWithRowQueryer(ctx, tx)
		if err != nil {
			span.RecordError(err)
			return nil, source, fmt.Errorf("investigate hardcoded secrets: %w", err)
		}
		if ready {
			snapshot = tx
			queryer = snapshot
		} else if err := tx.Rollback(); err != nil {
			span.RecordError(err)
			return nil, source, fmt.Errorf("rollback stale hardcoded secret read snapshot: %w", err)
		}
	}
	var (
		query string
		args  []any
		table = "content_file_secret_lines"
	)
	if ready {
		query, args = hardcodedSecretInvestigationQuery(req)
	} else {
		source = codequery.HardcodedSecretReadLegacyScan
		table = "content_files"
		query, args = hardcodedSecretLegacyScanQuery(req)
	}
	span.SetAttributes(
		attribute.String("db.sql.table", table),
		attribute.String("eshu.hardcoded_secret.read_source", string(source)),
	)
	cr.recordHardcodedSecretRead(ctx, source)
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		span.RecordError(err)
		return nil, source, fmt.Errorf("investigate hardcoded secrets: %w", err)
	}
	defer func() { _ = rows.Close() }()

	results := make([]codequery.HardcodedSecretFindingRow, 0)
	for rows.Next() {
		var row codequery.HardcodedSecretFindingRow
		if err := rows.Scan(
			&row.RepoID,
			&row.RelativePath,
			&row.Language,
			&row.LineNumber,
			&row.LineText,
			&row.FindingKind,
		); err != nil {
			span.RecordError(err)
			return nil, source, fmt.Errorf("scan hardcoded secret result: %w", err)
		}
		row.Confidence, row.Severity = hardcodedSecretRisk(row.FindingKind)
		row.Suppressions = hardcodedSecretSuppressions(row.RelativePath, row.LineText)
		row.Suppressed = len(row.Suppressions) > 0
		results = append(results, row)
	}
	if err := rows.Err(); err != nil {
		span.RecordError(err)
		return results, source, err
	}
	if err := rows.Close(); err != nil {
		span.RecordError(err)
		return results, source, fmt.Errorf("close hardcoded secret result: %w", err)
	}
	if snapshot != nil {
		if err := snapshot.Commit(); err != nil {
			span.RecordError(err)
			return results, source, fmt.Errorf("commit hardcoded secret read snapshot: %w", err)
		}
	}
	span.SetAttributes(attribute.Int("db.rows.hardcoded_secret_findings", len(results)))
	return results, source, nil
}

// WithInstruments returns cr with operator metrics wired, so reads that report
// a signal (the hardcoded-secret read source counter) record it. Nil is
// tolerated and records nothing.
func (cr *ContentReader) WithInstruments(instruments *telemetry.Instruments) *ContentReader {
	cr.instruments = instruments
	return cr
}

// recordHardcodedSecretRead counts the read by source so an operator can alert
// on legacy_scan reads (a bulk load that never published the side table).
func (cr *ContentReader) recordHardcodedSecretRead(ctx context.Context, source codequery.HardcodedSecretReadSource) {
	if cr.instruments == nil {
		return
	}
	cr.instruments.HardcodedSecretReads.Add(ctx, 1, metric.WithAttributes(telemetry.AttrSource(string(source))))
}

// hardcodedSecretInvestigationQuery builds the side-table read. Go assembles
// the WHERE per branch, so no "$n OR" clause couples the branches in a generic
// plan (pgx statement caching can reach generic plans). The ORDER BY is the
// side table's primary-key order plus an inert finding_kind tiebreak (one CASE
// value per line), so any page equals the legacy scan's page for the same
// request. Repository scope and the grant filter apply before LIMIT/OFFSET
// (#5167 filter-before-limit); language is matched against the column that
// already stores content_files.language with NULL folded to an empty string.
func hardcodedSecretInvestigationQuery(req codequery.HardcodedSecretInvestigationRequest) (string, []any) {
	filters, args, nextArg := hardcodedSecretFilters(req)
	if len(req.FindingKinds) > 0 {
		filters = append(filters, fmt.Sprintf("s.finding_kind = ANY(string_to_array($%d, E'\\x1f'))", nextArg))
		args = append(args, strings.Join(req.FindingKinds, "\x1f"))
		nextArg++
	}
	if !req.IncludeSuppressed {
		filters = append(filters, "NOT s.suppressed")
	}

	var query strings.Builder
	query.WriteString("\n\t\tSELECT s.repo_id, s.relative_path, s.language, s.line_number, s.line_text, s.finding_kind\n")
	query.WriteString("\t\tFROM content_file_secret_lines s\n")
	query.WriteString("\t\tWHERE TRUE\n")
	for _, filter := range filters {
		query.WriteString("\t\t  AND " + filter + "\n")
	}
	fmt.Fprintf(&query, "\t\tORDER BY s.repo_id, s.relative_path, s.line_number, s.finding_kind\n\t\tLIMIT $%d OFFSET $%d\n\t", nextArg, nextArg+1)
	args = append(args, req.Limit, req.Offset)
	return query.String(), args
}

// hardcodedSecretFilters returns the repository (or grant) and language
// predicates of the side-table read, their arguments, and the next free
// argument index. A named repository wins over the grant list, so a caller who
// anchored the request never gains a wider ANY() scan.
func hardcodedSecretFilters(req codequery.HardcodedSecretInvestigationRequest) ([]string, []any, int) {
	filters := make([]string, 0, 4)
	args := make([]any, 0, 6)
	nextArg := 1
	if repoID := strings.TrimSpace(req.RepoID); repoID != "" {
		filters = append(filters, fmt.Sprintf("s.repo_id = $%d", nextArg))
		args = append(args, repoID)
		nextArg++
	} else if len(req.AllowedRepositoryIDs) > 0 {
		filters = append(filters, fmt.Sprintf("s.repo_id = ANY($%d)", nextArg))
		args = append(args, array.Of(req.AllowedRepositoryIDs))
		nextArg++
	}
	if language := strings.TrimSpace(req.Language); language != "" {
		filters = append(filters, fmt.Sprintf("s.language = $%d", nextArg))
		args = append(args, language)
		nextArg++
	}
	return filters, args, nextArg
}

// hardcodedSecretLegacyScanQuery builds the corpus-scan read that served the
// investigation before migration 138 (#7125) and now serves it while
// content_file_secret_lines is not published ready. It classifies as the side
// table's derivation function does (migrations 235 and 471, #8833, #12420):
// the marker-prefix substring gate OR'd with hardcodedSecretSQLPattern,
// AWS Secrets Manager / KMS ARN neutralization via detect.AWSARNReferencePattern,
// and the CASE arms from go/internal/secret/detect.
// hardcoded_secret_legacy_golden_test.go keeps a frozen copy and a guard
// requires this query to equal it byte for byte for every request shape, and
// the live differential requires identical rows in identical order to the
// side-table read.
func hardcodedSecretLegacyScanQuery(
	req codequery.HardcodedSecretInvestigationRequest,
) (string, []any) {
	filters, args, nextArg := hardcodedSecretLegacyScanFilters(req)
	where := ""
	if len(filters) > 0 {
		where = "AND " + strings.Join(filters, " AND ")
	}
	kindFilterArg := nextArg + 1
	includeSuppressedArg := nextArg + 2
	limitArg := nextArg + 3
	offsetArg := nextArg + 4
	escapedARNPattern := strings.ReplaceAll(detect.AWSARNReferencePattern, "'", "''")
	// #nosec G201 -- interpolates integer arg indices, compile-time detect constants, and hardcodedSecretSQLSuppressionPredicate (built from compile-time suppression rules with SQL-escaped literals); no user data concatenated into SQL
	query := fmt.Sprintf(`
		WITH candidate_files AS (
		  SELECT repo_id, relative_path, coalesce(language, '') AS language, content
		  FROM content_files
		  WHERE (strpos(content, '%s') > 0 OR content ~* $%d)
		  %s
		),
		candidate_lines AS (
		  SELECT
		    f.repo_id,
		    f.relative_path,
		    f.language,
		    lines.line_number::int AS line_number,
		    lines.line_text,
		    CASE
%s		      ELSE ''
		    END AS finding_kind,
		    (%s) AS suppressed
		  FROM candidate_files f
		  CROSS JOIN LATERAL regexp_split_to_table(f.content, E'\n')
		    WITH ORDINALITY AS lines(line_text, line_number)
		  CROSS JOIN LATERAL (
		    SELECT CASE
		      WHEN strpos(lower(lines.line_text), 'arn:') > 0
		      THEN regexp_replace(lines.line_text, '%s', ';', 'gi')
		      ELSE lines.line_text
		    END AS scan_text
		  ) AS sanitized
		  WHERE (strpos(lines.line_text, '%s') > 0 OR lines.line_text ~* $%d)
		    AND (strpos(sanitized.scan_text, '%s') > 0 OR sanitized.scan_text ~* $%d)
		)
		SELECT repo_id, relative_path, language, line_number, line_text, finding_kind
		FROM candidate_lines
		WHERE finding_kind <> ''
		  AND ($%d = '' OR finding_kind = ANY(string_to_array($%d, E'\x1f')))
		  AND ($%d OR NOT suppressed)
		ORDER BY repo_id, relative_path, line_number, finding_kind
		LIMIT $%d OFFSET $%d
	`, detect.MarkerPrefix, nextArg, where, hardcodedSecretSQLCaseArms(), hardcodedSecretSQLSuppressionPredicate(),
		escapedARNPattern, detect.MarkerPrefix, nextArg, detect.MarkerPrefix, nextArg,
		kindFilterArg, kindFilterArg, includeSuppressedArg, limitArg, offsetArg)
	args = append(args, hardcodedSecretSQLPattern, strings.Join(req.FindingKinds, "\x1f"), req.IncludeSuppressed, req.Limit, req.Offset)
	return query, args
}

// hardcodedSecretSQLCaseArms renders the classification CASE arms from
// go/internal/secret/detect, in migration order, so the legacy scan classifies
// exactly as the side table's derivation function does.
func hardcodedSecretSQLCaseArms() string {
	var b strings.Builder
	for _, arm := range detect.ArmSources() {
		op := "~*"
		if arm.CaseSensitive {
			op = "~"
		}
		fmt.Fprintf(&b, "\t\t      WHEN sanitized.scan_text %s '%s' THEN '%s'\n", op, strings.ReplaceAll(arm.Regex, "'", "''"), arm.Kind)
	}
	return b.String()
}

func hardcodedSecretLegacyScanFilters(req codequery.HardcodedSecretInvestigationRequest) ([]string, []any, int) {
	filters := make([]string, 0, 2)
	args := make([]any, 0, 2)
	nextArg := 1
	if strings.TrimSpace(req.RepoID) != "" {
		filters = append(filters, fmt.Sprintf("repo_id = $%d", nextArg))
		args = append(args, strings.TrimSpace(req.RepoID))
		nextArg++
	} else {
		filters, args, nextArg = appendRepositoryGrantFilter(filters, args, nextArg, req.AllowedRepositoryIDs)
	}
	if strings.TrimSpace(req.Language) != "" {
		filters = append(filters, fmt.Sprintf("coalesce(language, '') = $%d", nextArg))
		args = append(args, strings.TrimSpace(req.Language))
		nextArg++
	}
	return filters, args, nextArg
}

func hardcodedSecretRisk(kind string) (string, string) {
	switch kind {
	case "aws_access_key", "private_key", "slack_token":
		return "high", "critical"
	case "api_token", "password_literal", "secret_literal":
		return "medium", "high"
	default:
		return "low", "medium"
	}
}

type hardcodedSecretSuppressionRule struct {
	reason        string
	pathFragments []string
	lineFragments []string
}

var hardcodedSecretSuppressionRules = []hardcodedSecretSuppressionRule{
	{
		reason:        "test_or_fixture_path",
		pathFragments: []string{"_test.", "/testdata/", "/fixtures/", "/examples/"},
	},
	{
		reason:        "placeholder_literal",
		lineFragments: []string{"example", "dummy", "placeholder", "changeme"},
	},
}

func hardcodedSecretSuppressions(relativePath, lineText string) []string {
	path := strings.ToLower(relativePath)
	line := strings.ToLower(lineText)
	suppressions := make([]string, 0, len(hardcodedSecretSuppressionRules))
	for _, rule := range hardcodedSecretSuppressionRules {
		if containsAnyFragment(path, rule.pathFragments) || containsAnyFragment(line, rule.lineFragments) {
			suppressions = append(suppressions, rule.reason)
		}
	}
	return suppressions
}

func hardcodedSecretSQLSuppressionPredicate() string {
	clauses := make([]string, 0, 8)
	for _, rule := range hardcodedSecretSuppressionRules {
		for _, fragment := range rule.pathFragments {
			clauses = append(clauses, hardcodedSecretSQLContains("f.relative_path", fragment))
		}
		for _, fragment := range rule.lineFragments {
			clauses = append(clauses, hardcodedSecretSQLContains("lines.line_text", fragment))
		}
	}
	if len(clauses) == 0 {
		return "false"
	}
	return strings.Join(clauses, " OR ")
}

func hardcodedSecretSQLContains(column, fragment string) string {
	return fmt.Sprintf("strpos(lower(%s), '%s') > 0", column, strings.ReplaceAll(fragment, "'", "''"))
}

func containsAnyFragment(value string, fragments []string) bool {
	for _, fragment := range fragments {
		if strings.Contains(value, fragment) {
			return true
		}
	}
	return false
}

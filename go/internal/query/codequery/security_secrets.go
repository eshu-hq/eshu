// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	hardcodedSecretCapability   = "security.hardcoded_secrets"
	hardcodedSecretDefaultLimit = 25
	hardcodedSecretMaxLimit     = 200
	hardcodedSecretMaxOffset    = 10000
)

var (
	errHardcodedSecretBackendUnavailable = errors.New("hardcoded secret investigation backend is unavailable")
	hardcodedSecretAllowedKinds          = []string{
		"api_token",
		"aws_access_key",
		"password_literal",
		"private_key",
		"secret_literal",
		"slack_token",
	}
	secretValuePattern       = regexp.MustCompile(`(?i)(password|passwd|pwd|api[_-]?key|apikey|token|secret|client[_-]?secret|private[_-]?key|authorization)([[:space:]]*[:=][[:space:]]*["']?)([^"',;[:space:]]{6,})`)
	secretStandalonePatterns = []*regexp.Regexp{
		regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
		regexp.MustCompile(`(?i)sk_live_[A-Za-z0-9]{8,}`),
		regexp.MustCompile(`xox[baprs]-[A-Za-z0-9-]{10,}`),
		regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	}
)

type HardcodedSecretInvestigationRequest struct {
	RepoID            string   `json:"repo_id"`
	Language          string   `json:"language"`
	FindingKinds      []string `json:"finding_kinds"`
	IncludeSuppressed bool     `json:"include_suppressed"`
	Limit             int      `json:"limit"`
	Offset            int      `json:"offset"`
	// AllowedRepositoryIDs, when set, restricts a corpus-wide (RepoID == "")
	// read to the caller's granted repositories at the SQL WHERE, before the
	// LIMIT/OFFSET page boundary (#5167 filter-before-limit). It is never
	// populated from the request body: the handler fills it from the caller's
	// AuthContext grant through codeContentGrantScope. Empty leaves the read
	// unrestricted, which is what an unscoped caller wants.
	AllowedRepositoryIDs []string `json:"-"`
}

type HardcodedSecretFindingRow struct {
	RepoID       string
	RelativePath string
	Language     string
	LineNumber   int
	LineText     string
	FindingKind  string
	Confidence   string
	Severity     string
	Suppressed   bool
	Suppressions []string
}

type HardcodedSecretInvestigator interface {
	InvestigateHardcodedSecrets(context.Context, HardcodedSecretInvestigationRequest) ([]HardcodedSecretFindingRow, error)
}

// HardcodedSecretReadSource names the storage path that served one
// investigation read (#7125).
type HardcodedSecretReadSource string

const (
	// HardcodedSecretReadSideTable is the content_file_secret_lines side table,
	// an ordered primary-key scan.
	HardcodedSecretReadSideTable HardcodedSecretReadSource = "side_table"
	// HardcodedSecretReadLegacyScan is the bounded content_files scan that runs
	// while the side table is not published ready, that is during and after a
	// bulk load until its finalizer completes. It returns identical rows and is
	// slower; the response says so.
	HardcodedSecretReadLegacyScan HardcodedSecretReadSource = "legacy_scan"
)

// HardcodedSecretSourceInvestigator is a HardcodedSecretInvestigator that also
// reports which storage path served the read, so the handler can label a
// legacy-scan answer instead of presenting it as the fast path.
type HardcodedSecretSourceInvestigator interface {
	InvestigateHardcodedSecretsWithSource(context.Context, HardcodedSecretInvestigationRequest) ([]HardcodedSecretFindingRow, HardcodedSecretReadSource, error)
}

func (h *CodeHandler) handleHardcodedSecretInvestigation(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(r, telemetry.SpanQueryHardcodedSecretInvestigation, "POST /api/v0/code/security/secrets/investigate", hardcodedSecretCapability)
	defer span.End()

	var req HardcodedSecretInvestigationRequest
	if err := querycontract.ReadJSONPositiveLimit(r, &req); err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if querycontract.CapabilityUnsupported(h.profile(), hardcodedSecretCapability) {
		WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"hardcoded secret investigation requires a supported query profile",
			ErrorCodeUnsupportedCapability,
			hardcodedSecretCapability,
			h.profile(),
			querycontract.RequiredProfile(hardcodedSecretCapability),
		)
		return
	}
	if req.Limit < 0 {
		WriteError(w, http.StatusBadRequest, "limit must be >= 1")
		return
	}
	if req.Offset < 0 {
		WriteError(w, http.StatusBadRequest, "offset must be >= 0")
		return
	}
	if req.Offset > hardcodedSecretMaxOffset {
		WriteError(w, http.StatusBadRequest, "offset must be <= 10000")
		return
	}
	if !h.applyRepositorySelectorForCapability(w, r, &req.RepoID, hardcodedSecretCapability) {
		return
	}
	var err error
	req.FindingKinds, err = normalizeHardcodedSecretKinds(req.FindingKinds)
	if err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.Limit = normalizeHardcodedSecretLimit(req.Limit)

	rows, source, err := h.hardcodedSecretRowsWithSource(r.Context(), req)
	if err != nil {
		if writeCodeUnavailable(w, r, err, errHardcodedSecretBackendUnavailable, hardcodedSecretCapability) {
			return
		}
		writeCodeReadFailure(w, r, err, hardcodedSecretCapability, hardcodedSecretFailedMessage)
		return
	}

	data := hardcodedSecretResponse(req, rows)
	reason := "resolved from bounded content-index hardcoded secret investigation with redacted findings"
	if source == HardcodedSecretReadLegacyScan {
		annotateHardcodedSecretLegacyScan(data)
		reason += "; served by the legacy content scan because the secret-line index is not published ready"
	}
	WriteSuccess(
		w,
		r,
		http.StatusOK,
		data,
		BuildTruthEnvelope(h.profile(), hardcodedSecretCapability, TruthBasisContentIndex, reason),
	)
}

func (h *CodeHandler) hardcodedSecretRows(ctx context.Context, req HardcodedSecretInvestigationRequest) ([]HardcodedSecretFindingRow, error) {
	rows, _, err := h.hardcodedSecretRowsWithSource(ctx, req)
	return rows, err
}

// hardcodedSecretRowsWithSource is hardcodedSecretRows plus the storage path
// that served the read. A store that cannot say (a HardcodedSecretInvestigator
// without the source method) is reported as the side table, its only path.
func (h *CodeHandler) hardcodedSecretRowsWithSource(
	ctx context.Context, req HardcodedSecretInvestigationRequest,
) ([]HardcodedSecretFindingRow, HardcodedSecretReadSource, error) {
	if h == nil || h.Content == nil {
		return nil, HardcodedSecretReadSideTable, errHardcodedSecretBackendUnavailable
	}
	investigate := func(ctx context.Context, probe HardcodedSecretInvestigationRequest) ([]HardcodedSecretFindingRow, HardcodedSecretReadSource, error) {
		if withSource, ok := h.Content.(HardcodedSecretSourceInvestigator); ok {
			return withSource.InvestigateHardcodedSecretsWithSource(ctx, probe)
		}
		if plain, ok := h.Content.(HardcodedSecretInvestigator); ok {
			rows, err := plain.InvestigateHardcodedSecrets(ctx, probe)
			return rows, HardcodedSecretReadSideTable, err
		}
		return nil, HardcodedSecretReadSideTable, errHardcodedSecretBackendUnavailable
	}
	// #5167 code family: without this the else branch of hardcodedSecretFilters
	// was empty, so a scoped caller who omitted repo_id read every tenant's
	// redacted secret line text.
	allowedRepositoryIDs, blocked := codeContentGrantScope(ctx, req.RepoID)
	if blocked {
		return nil, HardcodedSecretReadSideTable, nil
	}
	probeReq := req
	probeReq.Limit = req.Limit + 1
	probeReq.AllowedRepositoryIDs = allowedRepositoryIDs
	rows, source, err := investigate(ctx, probeReq)
	if err != nil {
		return nil, source, fmt.Errorf("investigate hardcoded secrets: %w", err)
	}
	return rows, source, nil
}

// annotateHardcodedSecretLegacyScan labels a response the legacy scan served:
// the rows are identical to the side table's, only slower to produce, and the
// caller sees that explicitly instead of a silent slow path.
func annotateHardcodedSecretLegacyScan(data map[string]any) {
	coverage, _ := data["coverage"].(map[string]any)
	if coverage == nil {
		return
	}
	coverage["read_path"] = string(HardcodedSecretReadLegacyScan)
	coverage["limitations"] = []string{
		"the secret-line index is not published ready (a bulk load is in progress or its finalizer has not completed); this read scanned content_files and is slower, with identical findings",
	}
}

func normalizeHardcodedSecretLimit(limit int) int {
	switch {
	case limit <= 0:
		return hardcodedSecretDefaultLimit
	case limit > hardcodedSecretMaxLimit:
		return hardcodedSecretMaxLimit
	default:
		return limit
	}
}

func normalizeHardcodedSecretKinds(kinds []string) ([]string, error) {
	normalized := make([]string, 0, len(kinds))
	seen := map[string]struct{}{}
	for _, kind := range kinds {
		kind = strings.TrimSpace(strings.ToLower(kind))
		if kind == "" {
			continue
		}
		if !slices.Contains(hardcodedSecretAllowedKinds, kind) {
			return nil, fmt.Errorf("unsupported finding_kind %q", kind)
		}
		if _, exists := seen[kind]; exists {
			continue
		}
		seen[kind] = struct{}{}
		normalized = append(normalized, kind)
	}
	return normalized, nil
}

func hardcodedSecretResponse(req HardcodedSecretInvestigationRequest, rows []HardcodedSecretFindingRow) map[string]any {
	suppressedCount := 0
	for _, row := range rows {
		if row.Suppressed {
			suppressedCount++
		}
	}
	visibleRows := rows
	truncated := len(visibleRows) > req.Limit
	if truncated {
		visibleRows = visibleRows[:req.Limit]
	}

	findings := make([]map[string]any, 0, len(visibleRows))
	for index, row := range visibleRows {
		findings = append(findings, hardcodedSecretFinding(row, index+1))
	}
	return map[string]any{
		"scope":                  hardcodedSecretScope(req),
		"finding_kinds":          req.FindingKinds,
		"findings":               findings,
		"recommended_next_calls": hardcodedSecretRecommendedNextCalls(visibleRows),
		"count":                  len(findings),
		"limit":                  req.Limit,
		"offset":                 req.Offset,
		"truncated":              truncated,
		"pagination":             pagination.OffsetLowerBound(len(findings), req.Limit, req.Offset, truncated, ""),
		"source_backend":         "postgres_content_store",
		"coverage": map[string]any{
			"query_shape":         "content_secret_investigation",
			"returned_count":      len(findings),
			"suppressed_count":    suppressedCount,
			"include_suppressed":  req.IncludeSuppressed,
			"limit":               req.Limit,
			"offset":              req.Offset,
			"truncated":           truncated,
			"redaction":           "secret_values_replaced_with_redacted_marker",
			"empty":               len(findings) == 0,
			"searched_all_kinds":  len(req.FindingKinds) == 0,
			"requires_repo_scope": false,
			"read_path":           string(HardcodedSecretReadSideTable),
		},
	}
}

func hardcodedSecretFinding(row HardcodedSecretFindingRow, rank int) map[string]any {
	return map[string]any{
		"rank":              rank,
		"repo_id":           row.RepoID,
		"relative_path":     row.RelativePath,
		"language":          row.Language,
		"line_number":       row.LineNumber,
		"finding_kind":      row.FindingKind,
		"confidence":        row.Confidence,
		"severity":          row.Severity,
		"redacted_excerpt":  RedactHardcodedSecretLine(row.LineText),
		"suppressed":        row.Suppressed,
		"suppression_notes": row.Suppressions,
		"source_handle": map[string]any{
			"repo_id":       row.RepoID,
			"relative_path": row.RelativePath,
			"start_line":    row.LineNumber,
			"end_line":      row.LineNumber,
		},
	}
}

func hardcodedSecretScope(req HardcodedSecretInvestigationRequest) map[string]any {
	return map[string]any{
		"repo_id":  strings.TrimSpace(req.RepoID),
		"language": strings.TrimSpace(req.Language),
	}
}

func hardcodedSecretRecommendedNextCalls(rows []HardcodedSecretFindingRow) []map[string]any {
	if len(rows) == 0 {
		return []map[string]any{
			{"tool": "investigate_code_topic", "reason": "broaden the security investigation when no redacted secret candidates were found"},
		}
	}
	first := rows[0]
	return []map[string]any{
		{
			"tool":   "build_evidence_citation_packet",
			"reason": "hydrate exact redacted source context for selected findings",
			"args": map[string]any{
				"handles": []map[string]any{
					{
						"kind":            "file",
						"repo_id":         first.RepoID,
						"relative_path":   first.RelativePath,
						"start_line":      first.LineNumber,
						"end_line":        first.LineNumber,
						"evidence_family": "security",
						"reason":          "hardcoded secret candidate",
					},
				},
			},
		},
	}
}

// RedactHardcodedSecretLine replaces a detected secret literal with
// [REDACTED]. It stays exported because the root golden-fixture test pins the
// detection-to-redaction pipeline whose other stages still live in root
// package query.
func RedactHardcodedSecretLine(line string) string {
	redacted := secretValuePattern.ReplaceAllString(line, `${1}${2}[REDACTED]`)
	for _, pattern := range secretStandalonePatterns {
		redacted = pattern.ReplaceAllString(redacted, "[REDACTED]")
	}
	return redacted
}

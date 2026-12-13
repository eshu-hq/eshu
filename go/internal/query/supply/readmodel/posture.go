// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"database/sql"
	"fmt"
	"sort"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	postureStatusPresent    = "present"
	postureStatusEmpty      = "empty"
	postureStatusReadFailed = "read_failed"
	posturePreviewLimit     = 10
)

// PostureEnricher loads bounded supply-chain and security posture summaries for
// get_service_story. The zero value is safe and attaches nothing.
type PostureEnricher struct {
	reader db.ReadStore
}

// NewPostureEnricher returns a PostureEnricher backed by reader.
func NewPostureEnricher(reader db.ReadStore) PostureEnricher {
	return PostureEnricher{reader: reader}
}

// Enabled reports whether a Postgres read store is wired.
func (e PostureEnricher) Enabled() bool {
	return e.reader != nil
}

// PostureSection holds the bounded supply-chain and security posture summary
// attached to a service story. Secret scanning is strictly metadata-only:
// never contains raw secrets, snippets, SARIF messages, or dismissal comments.
type PostureSection struct {
	Status         string
	Dependabot     DependabotPostureSummary
	CodeScanning   CodeScanningPostureSummary
	SecretScanning SecretScanningPostureSummary
	CVEImpact      CVEImpactPostureSummary
	PackageSummary PackagePostureSummary
	ReadErrors     []string
}

// DependabotPostureSummary summarizes provider Dependabot alerts for a repository.
type DependabotPostureSummary struct {
	Total      int            `json:"total"`
	Open       int            `json:"open"`
	BySeverity map[string]int `json:"by_severity,omitempty"`
}

// CodeScanningPostureSummary summarizes code scanning alerts from
// security_scanning_alerts_current (metadata only).
type CodeScanningPostureSummary struct {
	Total      int            `json:"total"`
	Open       int            `json:"open"`
	BySeverity map[string]int `json:"by_severity,omitempty"`
	TopRules   []string       `json:"top_rules,omitempty"`
}

// SecretScanningPostureSummary summarizes secret scanning alerts from
// security_scanning_alerts_current. Strictly metadata-only: never carries raw
// secrets, matched snippets, SARIF messages, or free-text dismissal comments.
type SecretScanningPostureSummary struct {
	MetadataOnly bool           `json:"metadata_only"`
	Total        int            `json:"total"`
	Open         int            `json:"open"`
	ByValidity   map[string]int `json:"by_validity,omitempty"`
	BySecretType map[string]int `json:"by_secret_type,omitempty"`
}

// CVEImpactPostureSummary summarizes KEV and reachable CVE impact findings.
type CVEImpactPostureSummary struct {
	TotalFindings     int            `json:"total_findings"`
	AffectedFindings  int            `json:"affected_findings"`
	KEVFindings       int            `json:"kev_findings"`
	ReachableFindings int            `json:"reachable_findings"`
	BySeverity        map[string]int `json:"by_severity,omitempty"`
}

// PackagePostureSummary summarizes SBOM package dependencies for a service.
type PackagePostureSummary struct {
	TotalComponents int                  `json:"total_components"`
	ByEcosystem     map[string]int       `json:"by_ecosystem,omitempty"`
	SamplePackages  []PackagePostureItem `json:"sample_packages,omitempty"`
	Truncated       bool                 `json:"truncated"`
}

// PackagePostureItem is one bounded SBOM component handle in a service story.
type PackagePostureItem struct {
	PURL        string   `json:"purl,omitempty"`
	PackageName string   `json:"package_name,omitempty"`
	Ecosystem   string   `json:"ecosystem,omitempty"`
	Version     string   `json:"version,omitempty"`
	Licenses    []string `json:"licenses,omitempty"`
}

// HasData reports whether any supply-chain or security posture signal was observed.
func (s PostureSection) HasData() bool {
	return s.Dependabot.Total > 0 ||
		s.CodeScanning.Total > 0 ||
		s.SecretScanning.Total > 0 ||
		s.CVEImpact.TotalFindings > 0 ||
		s.PackageSummary.TotalComponents > 0 ||
		s.Status == postureStatusReadFailed
}

// Map converts PostureSection into a deterministic JSON-serializable map for
// service-story dossiers.
func (s PostureSection) Map() map[string]any {
	out := map[string]any{
		"status":               s.Status,
		"dependabot_alerts":    s.Dependabot,
		"code_scanning_alerts": s.CodeScanning,
		"secret_scanning_alerts": SecretScanningPostureSummary{
			MetadataOnly: true,
			Total:        s.SecretScanning.Total,
			Open:         s.SecretScanning.Open,
			ByValidity:   s.SecretScanning.ByValidity,
			BySecretType: s.SecretScanning.BySecretType,
		},
		"cve_impact":           s.CVEImpact,
		"package_dependencies": s.PackageSummary,
	}
	if len(s.ReadErrors) > 0 {
		out["read_errors"] = s.ReadErrors
	}
	return out
}

// ForService gathers bounded supply-chain & security posture summaries for one
// service (identified by repoID and optional workloadID) under grant.
func (e PostureEnricher) ForService(ctx context.Context, repoID, workloadID string, grant Grant) (PostureSection, error) {
	sec := PostureSection{
		Status:         postureStatusEmpty,
		SecretScanning: SecretScanningPostureSummary{MetadataOnly: true},
	}
	if !e.Enabled() || grant.Empty() || (repoID == "" && workloadID == "") {
		return sec, nil
	}
	var firstErr error
	recordErr := func(name string, err error) {
		if err == nil {
			return
		}
		if firstErr == nil {
			firstErr = err
		}
		sec.ReadErrors = append(sec.ReadErrors, name)
	}

	if repoID != "" {
		if err := e.loadCodeScanningSummary(ctx, repoID, grant, &sec.CodeScanning); err != nil {
			recordErr("code_scanning_alerts", err)
		}
		if err := e.loadSecretScanningSummary(ctx, repoID, grant, &sec.SecretScanning); err != nil {
			recordErr("secret_scanning_alerts", err)
		}
		if err := e.loadDependabotSummary(ctx, repoID, grant, &sec.Dependabot); err != nil {
			recordErr("dependabot_alerts", err)
		}
		if err := e.loadCVEImpactSummary(ctx, repoID, grant, &sec.CVEImpact); err != nil {
			recordErr("cve_impact", err)
		}
	}
	if err := e.loadPackageSummary(ctx, repoID, workloadID, grant, &sec.PackageSummary); err != nil {
		recordErr("package_dependencies", err)
	}

	switch {
	case firstErr != nil && !sec.hasAnyCount():
		sec.Status = postureStatusReadFailed
	case sec.hasAnyCount():
		sec.Status = postureStatusPresent
	default:
		sec.Status = postureStatusEmpty
	}
	return sec, firstErr
}

func (s PostureSection) hasAnyCount() bool {
	return s.Dependabot.Total > 0 ||
		s.CodeScanning.Total > 0 ||
		s.SecretScanning.Total > 0 ||
		s.CVEImpact.TotalFindings > 0 ||
		s.PackageSummary.TotalComponents > 0
}

func (e PostureEnricher) loadCodeScanningSummary(ctx context.Context, repoID string, grant Grant, dst *CodeScanningPostureSummary) error {
	args := &sqlArgs{}
	preds := []string{
		"repository_id = " + args.add(repoID),
		"alert_kind = " + args.add(AlertKindCodeScanning),
	}
	if gp := alertGrantPredicate(grant, args); gp != "" {
		preds = append(preds, gp)
	}
	query := `SELECT state, severity, rule_id
FROM security_scanning_alerts_current` + whereClause(preds) + `
ORDER BY provider_updated_at DESC, alert_key ASC
LIMIT 200`
	rows, err := e.reader.QueryContext(ctx, query, args.values...)
	if err != nil {
		return fmt.Errorf("code scanning posture summary: %w", err)
	}
	defer func() { _ = rows.Close() }()

	bySeverity := map[string]int{}
	ruleSet := map[string]struct{}{}
	for rows.Next() {
		var state, sev, ruleID string
		if err := rows.Scan(&state, &sev, &ruleID); err != nil {
			return fmt.Errorf("scan code scanning posture row: %w", err)
		}
		dst.Total++
		if state == "open" {
			dst.Open++
		}
		if sev != "" {
			bySeverity[sev]++
		}
		if ruleID != "" && len(ruleSet) < posturePreviewLimit {
			ruleSet[ruleID] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(bySeverity) > 0 {
		dst.BySeverity = bySeverity
	}
	if len(ruleSet) > 0 {
		rules := make([]string, 0, len(ruleSet))
		for r := range ruleSet {
			rules = append(rules, r)
		}
		sort.Strings(rules)
		dst.TopRules = rules
	}
	return nil
}

func (e PostureEnricher) loadSecretScanningSummary(ctx context.Context, repoID string, grant Grant, dst *SecretScanningPostureSummary) error {
	args := &sqlArgs{}
	preds := []string{
		"repository_id = " + args.add(repoID),
		"alert_kind = " + args.add(AlertKindSecretScanning),
	}
	if gp := alertGrantPredicate(grant, args); gp != "" {
		preds = append(preds, gp)
	}
	// Security invariant: only state, validity, and secret_type pattern name are selected.
	query := `SELECT state, validity, secret_type
FROM security_scanning_alerts_current` + whereClause(preds) + `
ORDER BY provider_updated_at DESC, alert_key ASC
LIMIT 200`
	rows, err := e.reader.QueryContext(ctx, query, args.values...)
	if err != nil {
		return fmt.Errorf("secret scanning posture summary: %w", err)
	}
	defer func() { _ = rows.Close() }()

	byValidity := map[string]int{}
	byType := map[string]int{}
	for rows.Next() {
		var state, validity, secretType string
		if err := rows.Scan(&state, &validity, &secretType); err != nil {
			return fmt.Errorf("scan secret scanning posture row: %w", err)
		}
		dst.Total++
		if state == "open" {
			dst.Open++
		}
		if validity != "" {
			byValidity[validity]++
		}
		if secretType != "" {
			byType[secretType]++
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(byValidity) > 0 {
		dst.ByValidity = byValidity
	}
	if len(byType) > 0 {
		dst.BySecretType = byType
	}
	return nil
}

func (e PostureEnricher) loadDependabotSummary(ctx context.Context, repoID string, grant Grant, dst *DependabotPostureSummary) error {
	args := &sqlArgs{}
	scopePred := ""
	repoArg := args.add(repoID)
	if !grant.AllScopes && len(grant.AllowedScopeIDs) > 0 {
		scopePred = "\n  AND f.scope_id = ANY(" + args.add(array.Of(grant.AllowedScopeIDs)) + ")"
	}
	query := `SELECT COALESCE(f.payload->'provider_alert'->>'provider_state', ''),
       COALESCE(f.payload->'provider_alert'->>'severity', '')
FROM fact_records AS f
JOIN ingestion_scopes AS s ON s.scope_id = f.scope_id AND s.active_generation_id = f.generation_id
WHERE f.fact_kind = 'reducer_security_alert_reconciliation'
  AND f.is_tombstone = FALSE
  AND f.payload->'provider_alert'->>'repository_id' = ` + repoArg + scopePred + `
LIMIT 200`
	rows, err := e.reader.QueryContext(ctx, query, args.values...)
	if err != nil {
		return fmt.Errorf("dependabot posture summary: %w", err)
	}
	defer func() { _ = rows.Close() }()

	bySev := map[string]int{}
	for rows.Next() {
		var state, sev string
		if err := rows.Scan(&state, &sev); err != nil {
			return fmt.Errorf("scan dependabot posture row: %w", err)
		}
		dst.Total++
		if state == "open" {
			dst.Open++
		}
		if sev != "" {
			bySev[sev]++
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(bySev) > 0 {
		dst.BySeverity = bySev
	}
	return nil
}

func (e PostureEnricher) loadCVEImpactSummary(ctx context.Context, repoID string, grant Grant, dst *CVEImpactPostureSummary) error {
	args := &sqlArgs{}
	preds := []string{
		"repository_id = " + args.add(repoID),
	}
	if !grant.AllScopes && len(grant.AllowedScopeIDs) > 0 {
		preds = append(preds, "scope_id = ANY("+args.add(array.Of(grant.AllowedScopeIDs))+")")
	}
	query := `SELECT impact_status, severity,
       (COALESCE(payload->>'known_exploited', 'false') = 'true') AS known_exploited,
       COALESCE(payload->'reachability'->>'state', '') AS reachability_state
FROM supply_chain_impact_finding_supports` + whereClause(preds) + `
LIMIT 500`
	rows, err := e.reader.QueryContext(ctx, query, args.values...)
	if err != nil {
		return fmt.Errorf("cve impact posture summary: %w", err)
	}
	defer func() { _ = rows.Close() }()

	bySev := map[string]int{}
	for rows.Next() {
		var status, sev, reach string
		var kev sql.NullBool
		if err := rows.Scan(&status, &sev, &kev, &reach); err != nil {
			return fmt.Errorf("scan cve impact posture row: %w", err)
		}
		dst.TotalFindings++
		if status == "affected_exact" || status == "affected_derived" {
			dst.AffectedFindings++
		}
		if kev.Valid && kev.Bool {
			dst.KEVFindings++
		}
		if reach == "reachable" {
			dst.ReachableFindings++
		}
		if sev != "" {
			bySev[sev]++
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(bySev) > 0 {
		dst.BySeverity = bySev
	}
	return nil
}

func (e PostureEnricher) loadPackageSummary(ctx context.Context, repoID, workloadID string, grant Grant, dst *PackagePostureSummary) error {
	args := &sqlArgs{}
	var anchorArms []string
	if repoID != "" {
		anchorArms = append(anchorArms, "repository_ids @> ARRAY["+args.add(repoID)+"]::text[]")
	}
	if workloadID != "" {
		anchorArms = append(anchorArms, "workload_ids @> ARRAY["+args.add(workloadID)+"]::text[]")
	}
	preds := []string{"(" + joinOr(anchorArms) + ")"}
	if gp := sbomGrantPredicate(grant, args); gp != "" {
		preds = append(preds, gp)
	}
	query := `SELECT purl, package_name, ecosystem, version, licenses
FROM sbom_components_current` + whereClause(preds) + `
ORDER BY scope_id ASC, document_id ASC, component_key ASC
LIMIT 201`
	rows, err := e.reader.QueryContext(ctx, query, args.values...)
	if err != nil {
		return fmt.Errorf("package posture summary: %w", err)
	}
	defer func() { _ = rows.Close() }()

	byEco := map[string]int{}
	for rows.Next() {
		var purl, pkgName, eco, ver string
		var licenses array.StringArray
		if err := rows.Scan(&purl, &pkgName, &eco, &ver, &licenses); err != nil {
			return fmt.Errorf("scan package posture row: %w", err)
		}
		if dst.TotalComponents >= 200 {
			dst.Truncated = true
			break
		}
		dst.TotalComponents++
		if eco != "" {
			byEco[eco]++
		}
		if len(dst.SamplePackages) < posturePreviewLimit {
			dst.SamplePackages = append(dst.SamplePackages, PackagePostureItem{
				PURL:        purl,
				PackageName: pkgName,
				Ecosystem:   eco,
				Version:     ver,
				Licenses:    []string(licenses),
			})
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(byEco) > 0 {
		dst.ByEcosystem = byEco
	}
	return nil
}

func joinOr(arms []string) string {
	if len(arms) == 1 {
		return arms[0]
	}
	out := arms[0]
	for _, a := range arms[1:] {
		out += " OR " + a
	}
	return out
}

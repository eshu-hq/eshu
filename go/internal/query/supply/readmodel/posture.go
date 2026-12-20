// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"fmt"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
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
	Truncated  bool           `json:"truncated"`
	// CoverageIncomplete reports the repository's latest code scanning
	// generation was a bounded (page-capped or partial) collection, so the
	// counts may omit out-of-window alerts (#12785).
	CoverageIncomplete bool `json:"coverage_incomplete,omitempty"`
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
	// CoverageIncomplete reports the repository's latest secret scanning
	// generation was a bounded collection (#12785).
	CoverageIncomplete bool `json:"coverage_incomplete,omitempty"`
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
		s.CodeScanning.CoverageIncomplete ||
		s.SecretScanning.CoverageIncomplete ||
		s.CVEImpact.TotalFindings > 0 ||
		s.PackageSummary.TotalComponents > 0 ||
		s.Status == postureStatusReadFailed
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
		if err := e.loadScanningCoverage(ctx, repoID, grant, &sec); err != nil {
			recordErr("scanning_alert_coverage", err)
		}
	}
	if err := e.loadPackageSummary(ctx, repoID, workloadID, grant, &sec.PackageSummary); err != nil {
		recordErr("package_dependencies", err)
	}

	switch {
	case firstErr != nil && !sec.hasAnySignal():
		sec.Status = postureStatusReadFailed
	case sec.hasAnySignal():
		sec.Status = postureStatusPresent
	default:
		sec.Status = postureStatusEmpty
	}
	return sec, firstErr
}

func (s PostureSection) hasAnySignal() bool {
	return s.Dependabot.Total > 0 ||
		s.CodeScanning.Total > 0 ||
		s.SecretScanning.Total > 0 ||
		s.CodeScanning.CoverageIncomplete ||
		s.SecretScanning.CoverageIncomplete ||
		s.CVEImpact.TotalFindings > 0 ||
		s.PackageSummary.TotalComponents > 0
}

func (e PostureEnricher) loadCodeScanningSummary(ctx context.Context, repoID string, grant Grant, dst *CodeScanningPostureSummary) error {
	countQuery, countArgs := buildCodeScanningPostureCountQuery(repoID, grant)
	rows, err := e.reader.QueryContext(ctx, countQuery, countArgs...)
	if err != nil {
		return fmt.Errorf("code scanning posture summary: %w", err)
	}
	defer func() { _ = rows.Close() }()

	bySeverity := map[string]int{}
	for rows.Next() {
		var sev string
		var total, open int
		if err := rows.Scan(&sev, &total, &open); err != nil {
			return fmt.Errorf("scan code scanning posture row: %w", err)
		}
		dst.Total += total
		dst.Open += open
		if sev != "" && total > 0 {
			bySeverity[sev] += total
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(bySeverity) > 0 {
		dst.BySeverity = bySeverity
	}
	if dst.Total == 0 {
		return nil
	}

	rulesQuery, rulesArgs := buildCodeScanningPostureTopRulesQuery(repoID, grant, posturePreviewLimit)
	ruleRows, err := e.reader.QueryContext(ctx, rulesQuery, rulesArgs...)
	if err != nil {
		return fmt.Errorf("code scanning posture top rules: %w", err)
	}
	defer func() { _ = ruleRows.Close() }()

	var rules []string
	for ruleRows.Next() {
		var ruleID string
		var cnt int
		if err := ruleRows.Scan(&ruleID, &cnt); err != nil {
			return fmt.Errorf("scan code scanning posture rule row: %w", err)
		}
		if len(rules) >= posturePreviewLimit {
			dst.Truncated = true
			break
		}
		if ruleID != "" {
			rules = append(rules, ruleID)
		}
	}
	if err := ruleRows.Err(); err != nil {
		return err
	}
	if len(rules) > 0 {
		dst.TopRules = rules
	}
	return nil
}

func (e PostureEnricher) loadSecretScanningSummary(ctx context.Context, repoID string, grant Grant, dst *SecretScanningPostureSummary) error {
	// Security invariant: only state, validity, and secret_type pattern name are selected.
	query, args := buildSecretScanningPostureQuery(repoID, grant)
	rows, err := e.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("secret scanning posture summary: %w", err)
	}
	defer func() { _ = rows.Close() }()

	byValidity := map[string]int{}
	byType := map[string]int{}
	for rows.Next() {
		var validity, secretType string
		var total, open int
		if err := rows.Scan(&validity, &secretType, &total, &open); err != nil {
			return fmt.Errorf("scan secret scanning posture row: %w", err)
		}
		dst.Total += total
		dst.Open += open
		if validity != "" && total > 0 {
			byValidity[validity] += total
		}
		if secretType != "" && total > 0 {
			byType[secretType] += total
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
	query, args := buildDependabotPostureQuery(repoID, grant)
	rows, err := e.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("dependabot posture summary: %w", err)
	}
	defer func() { _ = rows.Close() }()

	bySev := map[string]int{}
	for rows.Next() {
		var sev string
		var total, open int
		if err := rows.Scan(&sev, &total, &open); err != nil {
			return fmt.Errorf("scan dependabot posture row: %w", err)
		}
		dst.Total += total
		dst.Open += open
		if sev != "" && total > 0 {
			bySev[sev] += total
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
	ready, err := storagepostgres.SupplyChainImpactSupportsReady(ctx, e.reader)
	if err != nil {
		return fmt.Errorf("cve impact posture supports readiness: %w", err)
	}
	if !ready {
		return fmt.Errorf("cve impact posture summary: supply_chain_impact_finding_supports backfill is not ready")
	}

	query, args := buildCVEImpactPostureQuery(repoID, grant)
	rows, err := e.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("cve impact posture summary: %w", err)
	}
	defer func() { _ = rows.Close() }()

	bySev := map[string]int{}
	for rows.Next() {
		var sev string
		var total, affected, kev, reachable int
		if err := rows.Scan(&sev, &total, &affected, &kev, &reachable); err != nil {
			return fmt.Errorf("scan cve impact posture row: %w", err)
		}
		dst.TotalFindings += total
		dst.AffectedFindings += affected
		dst.KEVFindings += kev
		dst.ReachableFindings += reachable
		if sev != "" && total > 0 {
			bySev[sev] += total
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
	countQuery, countArgs := buildPackagePostureCountQuery(repoID, workloadID, grant)
	countRows, err := e.reader.QueryContext(ctx, countQuery, countArgs...)
	if err != nil {
		return fmt.Errorf("package posture summary count: %w", err)
	}
	defer func() { _ = countRows.Close() }()

	byEco := map[string]int{}
	for countRows.Next() {
		var eco string
		var cnt int
		if err := countRows.Scan(&eco, &cnt); err != nil {
			return fmt.Errorf("scan package posture count row: %w", err)
		}
		dst.TotalComponents += cnt
		if eco != "" && cnt > 0 {
			byEco[eco] += cnt
		}
	}
	if err := countRows.Err(); err != nil {
		return err
	}
	if len(byEco) > 0 {
		dst.ByEcosystem = byEco
	}
	if dst.TotalComponents == 0 {
		return nil
	}

	sampleQuery, sampleArgs := buildPackagePostureSampleQuery(repoID, workloadID, grant, posturePreviewLimit)
	rows, err := e.reader.QueryContext(ctx, sampleQuery, sampleArgs...)
	if err != nil {
		return fmt.Errorf("package posture summary sample: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var purl, pkgName, eco, ver string
		var licenses array.StringArray
		if err := rows.Scan(&purl, &pkgName, &eco, &ver, &licenses); err != nil {
			return fmt.Errorf("scan package posture row: %w", err)
		}
		if len(dst.SamplePackages) >= posturePreviewLimit {
			dst.Truncated = true
			break
		}
		dst.SamplePackages = append(dst.SamplePackages, PackagePostureItem{
			PURL:        purl,
			PackageName: pkgName,
			Ecosystem:   eco,
			Version:     ver,
			Licenses:    []string(licenses),
		})
	}
	return rows.Err()
}

// loadScanningCoverage marks each scanning summary whose latest generation
// covering repoID was an incomplete (bounded) collection (#12785), so the
// service story never presents page-capped counts as complete.
func (e PostureEnricher) loadScanningCoverage(ctx context.Context, repoID string, grant Grant, sec *PostureSection) error {
	query, args := buildPostureCoverageQuery(repoID, grant)
	rows, err := e.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("scanning alert coverage posture: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var kind string
		if err := rows.Scan(&kind); err != nil {
			return fmt.Errorf("scan scanning alert coverage posture row: %w", err)
		}
		switch kind {
		case AlertKindCodeScanning:
			sec.CodeScanning.CoverageIncomplete = true
		case AlertKindSecretScanning:
			sec.SecretScanning.CoverageIncomplete = true
		}
	}
	return rows.Err()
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

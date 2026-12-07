// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	// EvidenceDetailSummary omits heavy nested arrays in favor of counts and
	// compact rollups.
	EvidenceDetailSummary = "summary"
	// EvidenceDetailHandles keeps summary fields plus full EPSS/KEV and
	// projected, bounded handle lists.
	EvidenceDetailHandles = "handles"
	// EvidenceDetailFull returns unmodified EvidenceRow records.
	EvidenceDetailFull = "full"

	// EvidenceHandlesMaxItems caps per-row affected_packages, affected_products,
	// references, and evidence_fact_ids lists under detail=handles.
	EvidenceHandlesMaxItems = 20
)

// EvidenceDetailInvalidMessage is the fixed 400 error message returned when
// the detail query parameter is outside summary|handles|full.
const EvidenceDetailInvalidMessage = "detail must be one of: summary, handles, full"

// SourceSummary is a compact per-source severity and withdrawal rollup for
// detail=summary and detail=handles rows.
type SourceSummary struct {
	Source        string  `json:"source"`
	ID            string  `json:"advisory_id,omitempty"`
	SeverityLabel string  `json:"severity_label,omitempty"`
	CVSSScore     float64 `json:"cvss_score,omitempty"`
	WithdrawnAt   string  `json:"withdrawn_at,omitempty"`
}

// EPSSSummary is the latest EPSS observation rollup for detail=summary and
// detail=handles rows.
type EPSSSummary struct {
	Source      string `json:"source"`
	Probability string `json:"probability"`
	Percentile  string `json:"percentile"`
	ScoreDate   string `json:"score_date"`
}

// KEVSummary is the CISA KEV known-exploited rollup for detail=summary and
// detail=handles rows.
type KEVSummary struct {
	KnownExploited             bool   `json:"known_exploited"`
	DateAdded                  string `json:"date_added"`
	DueDate                    string `json:"due_date,omitempty"`
	RequiredAction             string `json:"required_action,omitempty"`
	KnownRansomwareCampaignUse string `json:"known_ransomware_campaign_use,omitempty"`
}

// EvidenceSummaryRow is the detail=summary projection of EvidenceRow.
type EvidenceSummaryRow struct {
	Key                 string               `json:"advisory_key"`
	CanonicalID         string               `json:"canonical_id"`
	CVEIDs              []string             `json:"cve_ids,omitempty"`
	GHSAIDs             []string             `json:"ghsa_ids,omitempty"`
	OSVIDs              []string             `json:"osv_ids,omitempty"`
	SourceIDs           []string             `json:"source_ids,omitempty"`
	SourceDisagreements []SourceDisagreement `json:"source_disagreements,omitempty"`
	LatestObservedAt    string               `json:"latest_observed_at,omitempty"`
	SourceFreshness     string               `json:"source_freshness,omitempty"`
	SourceConfidence    string               `json:"source_confidence,omitempty"`

	SourceCount          int `json:"source_count"`
	AffectedPackageCount int `json:"affected_package_count"`
	AffectedProductCount int `json:"affected_product_count"`
	EPSSCount            int `json:"epss_count"`
	KEVCount             int `json:"kev_count"`
	ReferenceCount       int `json:"reference_count"`
	EvidenceFactCount    int `json:"evidence_fact_count"`

	SourceSummaries        []SourceSummary `json:"source_summaries,omitempty"`
	EPSSSummary            *EPSSSummary    `json:"epss_summary,omitempty"`
	KEVSummary             *KEVSummary     `json:"kev_summary,omitempty"`
	AffectedEcosystems     []string        `json:"affected_ecosystems,omitempty"`
	FixedVersionsAvailable bool            `json:"fixed_versions_available"`
}

// SourceHandle is the projected per-source item under detail=handles.
type SourceHandle struct {
	Source            string   `json:"source"`
	ID                string   `json:"advisory_id,omitempty"`
	CVEID             string   `json:"cve_id,omitempty"`
	GHSAID            string   `json:"ghsa_id,omitempty"`
	SeverityLabel     string   `json:"severity_label,omitempty"`
	CVSSScore         float64  `json:"cvss_score,omitempty"`
	WithdrawnAt       string   `json:"withdrawn_at,omitempty"`
	CWEs              []string `json:"cwes,omitempty"`
	SourceFactIDCount int      `json:"source_fact_id_count"`
}

// AffectedPackageHandle is the projected affected-package item under
// detail=handles.
type AffectedPackageHandle struct {
	Source        string   `json:"source"`
	ID            string   `json:"advisory_id,omitempty"`
	Ecosystem     string   `json:"ecosystem,omitempty"`
	PackageID     string   `json:"package_id,omitempty"`
	PURL          string   `json:"purl,omitempty"`
	FixedVersions []string `json:"fixed_versions,omitempty"`
	SourceFactID  string   `json:"source_fact_id,omitempty"`
}

// AffectedProductHandle is the projected affected-product item under
// detail=handles.
type AffectedProductHandle struct {
	Source          string `json:"source"`
	Criteria        string `json:"criteria,omitempty"`
	MatchCriteriaID string `json:"match_criteria_id,omitempty"`
	Vulnerable      bool   `json:"vulnerable"`
	SourceFactID    string `json:"source_fact_id,omitempty"`
}

// ReferenceHandle is the projected reference item under detail=handles.
type ReferenceHandle struct {
	Source        string `json:"source"`
	ReferenceType string `json:"reference_type,omitempty"`
	URL           string `json:"url,omitempty"`
}

// EvidenceHandleRow is the detail=handles projection of EvidenceRow.
type EvidenceHandleRow struct {
	EvidenceSummaryRow

	Sources                   []SourceHandle          `json:"sources,omitempty"`
	AffectedPackages          []AffectedPackageHandle `json:"affected_packages,omitempty"`
	AffectedPackagesTruncated bool                    `json:"affected_packages_truncated,omitempty"`
	AffectedProducts          []AffectedProductHandle `json:"affected_products,omitempty"`
	AffectedProductsTruncated bool                    `json:"affected_products_truncated,omitempty"`
	EPSS                      []EPSSObservation       `json:"epss,omitempty"`
	KEV                       []KEVObservation        `json:"kev,omitempty"`
	References                []ReferenceHandle       `json:"references,omitempty"`
	ReferencesTruncated       bool                    `json:"references_truncated,omitempty"`
	EvidenceFactIDs           []string                `json:"evidence_fact_ids,omitempty"`
	EvidenceFactIDsTruncated  bool                    `json:"evidence_fact_ids_truncated,omitempty"`
}

// ParseEvidenceDetail validates the trimmed exact lowercase detail query param.
// An omitted or empty value defaults to EvidenceDetailFull for HTTP callers.
func ParseEvidenceDetail(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return EvidenceDetailFull, true
	}
	switch trimmed {
	case EvidenceDetailSummary, EvidenceDetailHandles, EvidenceDetailFull:
		return trimmed, true
	default:
		return "", false
	}
}

// EvidenceDetailDrilldown returns the drilldown hint included on non-full
// responses when omissions were applied.
func EvidenceDetailDrilldown() map[string]string {
	return map[string]string{
		"http": "GET /api/v0/supply-chain/advisories/evidence (detail=full)",
		"mcp":  "list_advisory_evidence (detail=handles or detail=full)",
	}
}

// ProjectEvidenceRows shapes one already-paged slice of EvidenceRow values for
// the requested detail mode and computes the canonical truth.omissions entries
// across the returned page.
func ProjectEvidenceRows(rows []EvidenceRow, detail string) (any, []querycontract.TruthOmission) {
	if detail == EvidenceDetailFull {
		return rows, nil
	}

	var (
		sourcesTotal         int
		packagesTotal        int
		productsTotal        int
		epssTotal            int
		kevTotal             int
		referencesTotal      int
		evidenceFactIDsTotal int
		anyFactIDsTruncated  bool
	)
	for _, row := range rows {
		sourcesTotal += len(row.Sources)
		packagesTotal += len(row.AffectedPackages)
		productsTotal += len(row.AffectedProducts)
		epssTotal += len(row.EPSS)
		kevTotal += len(row.KEV)
		referencesTotal += len(row.References)
		evidenceFactIDsTotal += len(row.EvidenceFactIDs)
		if len(row.EvidenceFactIDs) > EvidenceHandlesMaxItems {
			anyFactIDsTruncated = true
		}
	}

	if detail == EvidenceDetailSummary {
		projected := make([]EvidenceSummaryRow, 0, len(rows))
		for _, row := range rows {
			projected = append(projected, summarizeEvidenceRow(row))
		}
		omissions := buildSummaryOmissions(
			sourcesTotal, packagesTotal, productsTotal,
			epssTotal, kevTotal, referencesTotal, evidenceFactIDsTotal,
		)
		return projected, omissions
	}

	projected := make([]EvidenceHandleRow, 0, len(rows))
	for _, row := range rows {
		projected = append(projected, projectEvidenceHandleRow(row))
	}
	omissions := buildHandlesOmissions(
		sourcesTotal, packagesTotal, productsTotal,
		referencesTotal, evidenceFactIDsTotal, anyFactIDsTruncated,
	)
	return projected, omissions
}

func summarizeEvidenceRow(row EvidenceRow) EvidenceSummaryRow {
	var sourceSummaries []SourceSummary
	if len(row.Sources) > 0 {
		sourceSummaries = make([]SourceSummary, 0, len(row.Sources))
		for _, src := range row.Sources {
			sourceSummaries = append(sourceSummaries, SourceSummary{
				Source:        src.Source,
				ID:            src.ID,
				SeverityLabel: src.SeverityLabel,
				CVSSScore:     src.CVSSScore,
				WithdrawnAt:   src.WithdrawnAt,
			})
		}
	}

	ecosystems := map[string]struct{}{}
	fixedAvailable := false
	for _, pkg := range row.AffectedPackages {
		addSet(ecosystems, pkg.Ecosystem)
		if !fixedAvailable {
			for _, v := range pkg.FixedVersions {
				if strings.TrimSpace(v) != "" {
					fixedAvailable = true
					break
				}
			}
		}
	}

	return EvidenceSummaryRow{
		Key:                    row.Key,
		CanonicalID:            row.CanonicalID,
		CVEIDs:                 slices.Clone(row.CVEIDs),
		GHSAIDs:                slices.Clone(row.GHSAIDs),
		OSVIDs:                 slices.Clone(row.OSVIDs),
		SourceIDs:              slices.Clone(row.SourceIDs),
		SourceDisagreements:    slices.Clone(row.SourceDisagreements),
		LatestObservedAt:       row.LatestObservedAt,
		SourceFreshness:        row.SourceFreshness,
		SourceConfidence:       row.SourceConfidence,
		SourceCount:            len(row.Sources),
		AffectedPackageCount:   len(row.AffectedPackages),
		AffectedProductCount:   len(row.AffectedProducts),
		EPSSCount:              len(row.EPSS),
		KEVCount:               len(row.KEV),
		ReferenceCount:         len(row.References),
		EvidenceFactCount:      len(row.EvidenceFactIDs),
		SourceSummaries:        sourceSummaries,
		EPSSSummary:            latestEPSSSummary(row.EPSS),
		KEVSummary:             latestKEVSummary(row.KEV),
		AffectedEcosystems:     SetToSortedSlice(ecosystems),
		FixedVersionsAvailable: fixedAvailable,
	}
}

func projectEvidenceHandleRow(row EvidenceRow) EvidenceHandleRow {
	out := EvidenceHandleRow{
		EvidenceSummaryRow: summarizeEvidenceRow(row),
		EPSS:               slices.Clone(row.EPSS),
		KEV:                slices.Clone(row.KEV),
	}

	if len(row.Sources) > 0 {
		out.Sources = make([]SourceHandle, 0, len(row.Sources))
		for _, src := range row.Sources {
			out.Sources = append(out.Sources, SourceHandle{
				Source:            src.Source,
				ID:                src.ID,
				CVEID:             src.CVEID,
				GHSAID:            src.GHSAID,
				SeverityLabel:     src.SeverityLabel,
				CVSSScore:         src.CVSSScore,
				WithdrawnAt:       src.WithdrawnAt,
				CWEs:              slices.Clone(src.CWEs),
				SourceFactIDCount: len(src.SourceFactIDs),
			})
		}
	}

	if len(row.AffectedPackages) > 0 {
		limit := min(len(row.AffectedPackages), EvidenceHandlesMaxItems)
		out.AffectedPackagesTruncated = len(row.AffectedPackages) > EvidenceHandlesMaxItems
		out.AffectedPackages = make([]AffectedPackageHandle, 0, limit)
		for _, pkg := range row.AffectedPackages[:limit] {
			out.AffectedPackages = append(out.AffectedPackages, AffectedPackageHandle{
				Source:        pkg.Source,
				ID:            pkg.ID,
				Ecosystem:     pkg.Ecosystem,
				PackageID:     pkg.PackageID,
				PURL:          pkg.PURL,
				FixedVersions: slices.Clone(pkg.FixedVersions),
				SourceFactID:  pkg.SourceFactID,
			})
		}
	}

	if len(row.AffectedProducts) > 0 {
		limit := min(len(row.AffectedProducts), EvidenceHandlesMaxItems)
		out.AffectedProductsTruncated = len(row.AffectedProducts) > EvidenceHandlesMaxItems
		out.AffectedProducts = make([]AffectedProductHandle, 0, limit)
		for _, prod := range row.AffectedProducts[:limit] {
			out.AffectedProducts = append(out.AffectedProducts, AffectedProductHandle{
				Source:          prod.Source,
				Criteria:        prod.Criteria,
				MatchCriteriaID: prod.MatchCriteriaID,
				Vulnerable:      prod.Vulnerable,
				SourceFactID:    prod.SourceFactID,
			})
		}
	}

	if len(row.References) > 0 {
		limit := min(len(row.References), EvidenceHandlesMaxItems)
		out.ReferencesTruncated = len(row.References) > EvidenceHandlesMaxItems
		out.References = make([]ReferenceHandle, 0, limit)
		for _, ref := range row.References[:limit] {
			out.References = append(out.References, ReferenceHandle{
				Source:        ref.Source,
				ReferenceType: ref.ReferenceType,
				URL:           ref.URL,
			})
		}
	}

	if len(row.EvidenceFactIDs) > 0 {
		limit := min(len(row.EvidenceFactIDs), EvidenceHandlesMaxItems)
		out.EvidenceFactIDsTruncated = len(row.EvidenceFactIDs) > EvidenceHandlesMaxItems
		out.EvidenceFactIDs = slices.Clone(row.EvidenceFactIDs[:limit])
	}

	return out
}

func latestEPSSSummary(observations []EPSSObservation) *EPSSSummary {
	if len(observations) == 0 {
		return nil
	}
	latest := observations[0]
	for _, obs := range observations[1:] {
		if obs.ScoreDate >= latest.ScoreDate {
			latest = obs
		}
	}
	return &EPSSSummary{
		Source:      latest.Source,
		Probability: latest.Probability,
		Percentile:  latest.Percentile,
		ScoreDate:   latest.ScoreDate,
	}
}

func latestKEVSummary(observations []KEVObservation) *KEVSummary {
	if len(observations) == 0 {
		return nil
	}
	latest := observations[0]
	for _, obs := range observations[1:] {
		if obs.DateAdded >= latest.DateAdded {
			latest = obs
		}
	}
	return &KEVSummary{
		KnownExploited:             true,
		DateAdded:                  latest.DateAdded,
		DueDate:                    latest.DueDate,
		RequiredAction:             latest.RequiredAction,
		KnownRansomwareCampaignUse: latest.KnownRansomwareCampaignUse,
	}
}

func buildSummaryOmissions(
	sourcesTotal, packagesTotal, productsTotal, epssTotal, kevTotal, referencesTotal, evidenceFactIDsTotal int,
) []querycontract.TruthOmission {
	candidates := []struct {
		section string
		total   int
	}{
		{"advisories.sources", sourcesTotal},
		{"advisories.affected_packages", packagesTotal},
		{"advisories.affected_products", productsTotal},
		{"advisories.epss", epssTotal},
		{"advisories.kev", kevTotal},
		{"advisories.references", referencesTotal},
		{"advisories.evidence_fact_ids", evidenceFactIDsTotal},
	}
	var omissions []querycontract.TruthOmission
	for _, item := range candidates {
		if item.total > 0 {
			omissions = append(omissions, querycontract.TruthOmission{
				Section: item.section,
				Detail:  "omitted",
				Total:   item.total,
			})
		}
	}
	return omissions
}

func buildHandlesOmissions(
	sourcesTotal, packagesTotal, productsTotal, referencesTotal, evidenceFactIDsTotal int,
	anyFactIDsTruncated bool,
) []querycontract.TruthOmission {
	candidates := []struct {
		section string
		total   int
		emit    bool
	}{
		{"advisories.sources", sourcesTotal, sourcesTotal > 0},
		{"advisories.affected_packages", packagesTotal, packagesTotal > 0},
		{"advisories.affected_products", productsTotal, productsTotal > 0},
		{"advisories.references", referencesTotal, referencesTotal > 0},
		{"advisories.evidence_fact_ids", evidenceFactIDsTotal, anyFactIDsTruncated && evidenceFactIDsTotal > 0},
	}
	var omissions []querycontract.TruthOmission
	for _, item := range candidates {
		if item.emit {
			omissions = append(omissions, querycontract.TruthOmission{
				Section: item.section,
				Detail:  "handles",
				Total:   item.total,
			})
		}
	}
	return omissions
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

const (
	// DefaultLimit is the default page size for GET /api/v0/security/toxic-combinations.
	DefaultLimit = 25
	// MaxLimit is the maximum allowed page size for toxic-combinations reads.
	MaxLimit = 100
	// MinFactorsMin is the inclusive lower bound for min_factors.
	MinFactorsMin = 1
	// MinFactorsMax is the inclusive upper bound for min_factors.
	MinFactorsMax = 20
	// MaxResponseBytes is the strict serialized envelope ceiling (256 KiB).
	MaxResponseBytes = 256 * 1024

	routeToxicCombinations = "/api/v0/security/toxic-combinations"
	maxFilterValueLength   = 128
	maxOffset              = 100000
	maxFactorsPerFinding   = 16
	maxEvidenceIDsShown    = 24
	maxSummaryBytes        = 240
)

// Filters holds the validated query filters and pagination bounds.
type Filters struct {
	Account     string `json:"account,omitempty"`
	Environment string `json:"environment,omitempty"`
	MinFactors  *int   `json:"min_factors,omitempty"`
	Severity    string `json:"severity,omitempty"`
}

// HostSummary identifies the EC2 host described by a toxic finding.
type HostSummary struct {
	UID         string `json:"uid"`
	ARN         string `json:"arn,omitempty"`
	ResourceID  string `json:"resource_id,omitempty"`
	Name        string `json:"name,omitempty"`
	AccountID   string `json:"account_id,omitempty"`
	Region      string `json:"region,omitempty"`
	Environment string `json:"environment,omitempty"`
}

// ToxicFactor represents one active risk factor inside a toxic combination finding.
type ToxicFactor struct {
	FactorID    string   `json:"factor_id"`
	Category    string   `json:"category,omitempty"`
	Weight      int      `json:"weight"`
	Summary     string   `json:"summary"`
	EvidenceIDs []string `json:"evidence_ids"`
	Provenance  string   `json:"provenance,omitempty"`
}

// Finding represents one pre-computed :ToxicCombinationFinding graph node.
type Finding struct {
	UID               string        `json:"uid"`
	RuleID            string        `json:"rule_id"`
	Title             string        `json:"title"`
	Severity          string        `json:"severity"`
	RiskScore         int           `json:"risk_score"`
	FactorCount       int           `json:"factor_count"`
	Factors           []ToxicFactor `json:"factors"`
	EvidenceIDs       []string      `json:"evidence_ids"`
	OmittedCollectors []string      `json:"omitted_collectors"`
	Host              HostSummary   `json:"host"`
}

// ListResponse is the response payload returned under data for
// GET /api/v0/security/toxic-combinations.
type ListResponse struct {
	Findings  []Finding `json:"findings"`
	Count     int       `json:"count"`
	Limit     int       `json:"limit"`
	Offset    int       `json:"offset"`
	Truncated bool      `json:"truncated"`
	Filters   Filters   `json:"filters"`
	Scoped    bool      `json:"scoped,omitempty"`
}

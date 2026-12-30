// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/scalars"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// AWSCloudRuntimeDriftFindingFactKind is the durable reducer fact emitted for
// AWS runtime drift findings.
const AWSCloudRuntimeDriftFindingFactKind = "reducer_aws_cloud_runtime_drift_finding"

const (
	awsCloudRuntimeDriftFindingDefaultLimit = 100
	awsCloudRuntimeDriftFindingMaxLimit     = 500
)

// AWSCloudRuntimeDriftFindingFilter bounds active AWS drift finding reads. The
// store rejects filters without ScopeID or AccountID and caps list pages.
//
// Scoped and AllowedScopeIDs bind the read to a scoped-token or
// browser-session caller's exact AWS collector-scope grant (#5167 W4). The
// zero value (Scoped false) is the pre-existing admin/shared-key/all-scopes
// behavior every caller before this field existed relied on -- the query
// text is unchanged, and every direct construction of this filter across the
// package's existing tests stays correct without updating them. When Scoped
// is true, ListActiveFindings and CountActiveFindings intersect every row
// with AllowedScopeIDs via `fact.scope_id = ANY(...)`, and return zero rows
// WITHOUT querying Postgres at all when AllowedScopeIDs is empty -- a scoped
// caller with no granted AWS collector scope must never observe another
// tenant's cloud drift findings (existence, volume, or identity), the same
// defense-in-depth double guard LiveActivityStore.ReadLiveActivity uses
// (allScopes there is this field's inverse; see buildLiveActivityQuery in
// go/internal/storage/postgres/status/store/operations.go).
type AWSCloudRuntimeDriftFindingFilter struct {
	ScopeID         string
	AccountID       string
	Region          string
	ARN             string
	FindingKinds    []string
	Limit           int
	Offset          int
	Scoped          bool
	AllowedScopeIDs []string
}

// AWSCloudRuntimeDriftFindingRow is one active reducer finding loaded from
// fact_records.
type AWSCloudRuntimeDriftFindingRow struct {
	FactID                       string
	ScopeID                      string
	GenerationID                 string
	SourceSystem                 string
	ObservedAt                   time.Time
	CanonicalID                  string
	CandidateID                  string
	CandidateKind                string
	ARN                          string
	FindingKind                  string
	ManagementStatus             string
	Confidence                   float64
	MatchedTerraformStateAddress string
	MatchedTerraformConfigFile   string
	MatchedTerraformModulePath   string
	MatchedOtherIaCSource        string
	ServiceCandidates            []string
	EnvironmentCandidates        []string
	DependencyPaths              []string
	MissingEvidence              []string
	WarningFlags                 []string
	RecommendedAction            string
	Evidence                     []AWSCloudRuntimeDriftEvidenceRow
}

// AWSCloudRuntimeDriftEvidenceRow preserves the reducer evidence atoms used to
// explain an AWS management finding.
type AWSCloudRuntimeDriftEvidenceRow struct {
	ID           string  `json:"id"`
	SourceSystem string  `json:"source_system"`
	EvidenceType string  `json:"evidence_type"`
	ScopeID      string  `json:"scope_id"`
	Key          string  `json:"key"`
	Value        string  `json:"value"`
	Confidence   float64 `json:"confidence"`
}

// AWSCloudRuntimeDriftFindingStore reads active AWS runtime drift reducer facts.
type AWSCloudRuntimeDriftFindingStore struct {
	database db.Queryer
}

// NewAWSCloudRuntimeDriftFindingStore constructs an AWS runtime drift finding
// reader over the provided database adapter.
func NewAWSCloudRuntimeDriftFindingStore(database db.ExecQueryer) AWSCloudRuntimeDriftFindingStore {
	return AWSCloudRuntimeDriftFindingStore{database: database}
}

// NewAWSCloudRuntimeDriftFindingReader constructs a query-only reader for
// active AWS drift findings and replatforming scope inventory.
func NewAWSCloudRuntimeDriftFindingReader(reader db.Queryer) AWSCloudRuntimeDriftFindingStore {
	return AWSCloudRuntimeDriftFindingStore{database: reader}
}

// ListActiveFindings returns one page of active AWS runtime drift findings for
// the caller's bounded scope.
func (s AWSCloudRuntimeDriftFindingStore) ListActiveFindings(
	ctx context.Context,
	filter AWSCloudRuntimeDriftFindingFilter,
) ([]AWSCloudRuntimeDriftFindingRow, error) {
	if s.database == nil {
		return nil, fmt.Errorf("aws cloud runtime drift finding store database is required")
	}
	if filter.Scoped && len(filter.AllowedScopeIDs) == 0 {
		return nil, nil
	}
	filter = normalizeAWSCloudRuntimeDriftFindingFilter(filter)
	if err := validateAWSCloudRuntimeDriftFindingFilter(filter); err != nil {
		return nil, err
	}
	query, args := BuildAWSCloudRuntimeDriftFindingQuery(false, filter)
	rows, err := s.database.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list active AWS runtime drift findings: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var findings []AWSCloudRuntimeDriftFindingRow
	for rows.Next() {
		var row AWSCloudRuntimeDriftFindingRow
		var payload []byte
		if err := rows.Scan(
			&row.FactID,
			&row.ScopeID,
			&row.GenerationID,
			&row.SourceSystem,
			&row.ObservedAt,
			&payload,
		); err != nil {
			return nil, fmt.Errorf("scan active AWS runtime drift finding: %w", err)
		}
		if err := DecodeAWSCloudRuntimeDriftFindingPayload(payload, &row); err != nil {
			return nil, err
		}
		findings = append(findings, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active AWS runtime drift findings: %w", err)
	}
	return findings, nil
}

// CountActiveFindings returns the total active finding count for the same
// bounded filters used by ListActiveFindings.
func (s AWSCloudRuntimeDriftFindingStore) CountActiveFindings(
	ctx context.Context,
	filter AWSCloudRuntimeDriftFindingFilter,
) (int, error) {
	if s.database == nil {
		return 0, fmt.Errorf("aws cloud runtime drift finding store database is required")
	}
	if filter.Scoped && len(filter.AllowedScopeIDs) == 0 {
		return 0, nil
	}
	filter = normalizeAWSCloudRuntimeDriftFindingFilter(filter)
	if err := validateAWSCloudRuntimeDriftFindingFilter(filter); err != nil {
		return 0, err
	}
	query, args := BuildAWSCloudRuntimeDriftFindingQuery(true, filter)
	rows, err := s.database.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("count active AWS runtime drift findings: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return 0, nil
	}
	var count int
	if err := rows.Scan(&count); err != nil {
		return 0, fmt.Errorf("scan active AWS runtime drift finding count: %w", err)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("iterate active AWS runtime drift finding count: %w", err)
	}
	return count, nil
}

type awsCloudRuntimeDriftFindingPayload struct {
	CanonicalID                  string                            `json:"canonical_id"`
	CandidateID                  string                            `json:"candidate_id"`
	CandidateKind                string                            `json:"candidate_kind"`
	ARN                          string                            `json:"arn"`
	FindingKind                  string                            `json:"finding_kind"`
	ManagementStatus             string                            `json:"management_status"`
	Confidence                   float64                           `json:"confidence"`
	MatchedTerraformStateAddress string                            `json:"matched_terraform_state_address"`
	MatchedTerraformConfigFile   string                            `json:"matched_terraform_config_file"`
	MatchedTerraformModulePath   string                            `json:"matched_terraform_module_path"`
	MatchedOtherIaCSource        string                            `json:"matched_other_iac_source"`
	ServiceCandidates            []string                          `json:"service_candidates"`
	EnvironmentCandidates        []string                          `json:"environment_candidates"`
	DependencyPaths              []string                          `json:"dependency_paths"`
	MissingEvidence              []string                          `json:"missing_evidence"`
	WarningFlags                 []string                          `json:"warning_flags"`
	RecommendedAction            string                            `json:"recommended_action"`
	Evidence                     []AWSCloudRuntimeDriftEvidenceRow `json:"evidence"`
}

// DecodeAWSCloudRuntimeDriftFindingPayload decodes one stored AWS runtime
// drift finding payload into row. The aggregate findings reader shares it so
// stored rows and freshly loaded evidence decode identically.
func DecodeAWSCloudRuntimeDriftFindingPayload(
	payload []byte,
	row *AWSCloudRuntimeDriftFindingRow,
) error {
	var decoded awsCloudRuntimeDriftFindingPayload
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return fmt.Errorf("decode AWS runtime drift finding payload: %w", err)
	}
	row.CanonicalID = decoded.CanonicalID
	row.CandidateID = decoded.CandidateID
	row.CandidateKind = decoded.CandidateKind
	row.ARN = decoded.ARN
	row.FindingKind = decoded.FindingKind
	row.ManagementStatus = decoded.ManagementStatus
	row.Confidence = decoded.Confidence
	row.MatchedTerraformStateAddress = decoded.MatchedTerraformStateAddress
	row.MatchedTerraformConfigFile = decoded.MatchedTerraformConfigFile
	row.MatchedTerraformModulePath = decoded.MatchedTerraformModulePath
	row.MatchedOtherIaCSource = decoded.MatchedOtherIaCSource
	row.ServiceCandidates = append([]string(nil), decoded.ServiceCandidates...)
	row.EnvironmentCandidates = append([]string(nil), decoded.EnvironmentCandidates...)
	row.DependencyPaths = append([]string(nil), decoded.DependencyPaths...)
	row.MissingEvidence = append([]string(nil), decoded.MissingEvidence...)
	row.WarningFlags = append([]string(nil), decoded.WarningFlags...)
	row.RecommendedAction = decoded.RecommendedAction
	row.Evidence = append([]AWSCloudRuntimeDriftEvidenceRow(nil), decoded.Evidence...)
	return nil
}

// BuildAWSCloudRuntimeDriftFindingQuery builds the parameterized SELECT or
// COUNT query for active AWS cloud-runtime drift findings matching filter.
func BuildAWSCloudRuntimeDriftFindingQuery(
	countOnly bool,
	filter AWSCloudRuntimeDriftFindingFilter,
) (string, []any) {
	selectClause := strings.Join([]string{
		"fact.fact_id",
		"fact.scope_id",
		"fact.generation_id",
		"fact.source_system",
		"fact.observed_at",
		"fact.payload",
	}, ",\n    ")
	if countOnly {
		selectClause = "COUNT(*)"
	}

	args := []any{AWSCloudRuntimeDriftFindingFactKind}
	conditions := []string{
		"fact.domain_family = 'reducer_derived'",
		"fact.fact_kind = $1",
		"fact.is_tombstone = false",
	}
	addArg := func(value any) string {
		args = append(args, value)
		return fmt.Sprintf("$%d", len(args))
	}
	if filter.ScopeID != "" {
		conditions = append(conditions, "fact.scope_id = "+addArg(filter.ScopeID))
	} else if filter.AccountID != "" {
		if filter.Region != "" {
			// Match both 3-part regional scopes (aws:<account>:<region>) and
			// 4-part per-service slices (aws:<account>:<region>:<service>)
			// without colliding on region prefixes such as us-east-1 vs
			// us-east-10. Strictly parenthesized so downstream AND predicates
			// (including Scoped tenant isolation `fact.scope_id = ANY(...)`)
			// bind across the full disjunction.
			exact := addArg(awsRegionalScopeID(filter.AccountID, filter.Region))
			prefix := addArg(awsScopePrefix(filter.AccountID, filter.Region))
			conditions = append(conditions, fmt.Sprintf("(fact.scope_id = %s OR fact.scope_id LIKE %s)", exact, prefix))
		} else {
			conditions = append(conditions, "fact.scope_id LIKE "+addArg(awsScopePrefix(filter.AccountID, "")))
		}
	}
	if filter.ARN != "" {
		conditions = append(conditions, "fact.payload->>'arn' = "+addArg(filter.ARN))
	}
	if len(filter.FindingKinds) > 0 {
		placeholders := make([]string, 0, len(filter.FindingKinds))
		for _, kind := range filter.FindingKinds {
			placeholders = append(placeholders, addArg(kind))
		}
		conditions = append(conditions, "fact.payload->>'finding_kind' IN ("+strings.Join(placeholders, ", ")+")")
	}
	if filter.Scoped {
		// #5167 W4: intersect with the caller's exact granted AWS collector
		// scopes. ListActiveFindings/CountActiveFindings never reach this
		// builder with Scoped true and an empty AllowedScopeIDs (they
		// short-circuit to zero rows first), but binding
		// `= ANY(allowed_scope_ids)` here even against an empty array is a
		// safe no-op (matches zero rows), not a leak, so this stays
		// unconditional on Scoped rather than also checking length.
		conditions = append(conditions, "fact.scope_id = ANY("+addArg(array.StringArray(filter.AllowedScopeIDs))+")")
	}

	var builder strings.Builder
	_, _ = fmt.Fprintf(&builder, "SELECT\n    %s\n", selectClause)
	builder.WriteString("FROM fact_records AS fact\n")
	builder.WriteString("JOIN ingestion_scopes AS scope\n")
	builder.WriteString("  ON scope.scope_id = fact.scope_id\n")
	builder.WriteString(" AND scope.active_generation_id = fact.generation_id\n")
	builder.WriteString("WHERE ")
	builder.WriteString(strings.Join(conditions, "\n  AND "))
	builder.WriteString("\n")
	if !countOnly {
		limit := addArg(filter.Limit)
		offset := addArg(filter.Offset)
		builder.WriteString("ORDER BY fact.observed_at DESC, fact.fact_id ASC\n")
		_, _ = fmt.Fprintf(&builder, "LIMIT %s OFFSET %s\n", limit, offset)
	}
	return builder.String(), args
}

func normalizeAWSCloudRuntimeDriftFindingFilter(
	filter AWSCloudRuntimeDriftFindingFilter,
) AWSCloudRuntimeDriftFindingFilter {
	filter.ScopeID = strings.TrimSpace(filter.ScopeID)
	filter.AccountID = strings.TrimSpace(filter.AccountID)
	filter.Region = strings.TrimSpace(filter.Region)
	filter.ARN = strings.TrimSpace(filter.ARN)
	filter.FindingKinds = scalars.CleanStringSet(filter.FindingKinds)
	if filter.Limit <= 0 {
		filter.Limit = awsCloudRuntimeDriftFindingDefaultLimit
	}
	if filter.Limit > awsCloudRuntimeDriftFindingMaxLimit {
		filter.Limit = awsCloudRuntimeDriftFindingMaxLimit
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	return filter
}

func validateAWSCloudRuntimeDriftFindingFilter(
	filter AWSCloudRuntimeDriftFindingFilter,
) error {
	if filter.ScopeID == "" && filter.AccountID == "" {
		return fmt.Errorf("aws cloud runtime drift finding filter requires scope_id or account_id")
	}
	if filter.AccountID != "" && !ValidAWSCloudRuntimeDriftAccountID(filter.AccountID) {
		return fmt.Errorf("aws cloud runtime drift finding filter account_id must be a 12-digit AWS account ID")
	}
	if filter.Region != "" && !ValidAWSCloudRuntimeDriftRegion(filter.Region) {
		return fmt.Errorf("aws cloud runtime drift finding filter region must contain only lowercase letters, digits, and hyphens")
	}
	return nil
}

// ValidAWSCloudRuntimeDriftAccountID reports whether accountID is a 12-digit
// AWS account ID. It is the single account rule for the drift finding store
// and for the query handlers that build its filter, so a handler cannot accept
// an account the store then rejects.
func ValidAWSCloudRuntimeDriftAccountID(accountID string) bool {
	if len(accountID) != 12 {
		return false
	}
	for _, r := range accountID {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ValidAWSCloudRuntimeDriftRegion reports whether region is a non-empty string
// of lowercase letters, digits, and hyphens. It is the single region rule for
// the drift finding store and for the query handlers that build its filter: a
// handler that accepts a region this rejects turns caller input into a store
// error and an HTTP 500 (#11850).
func ValidAWSCloudRuntimeDriftRegion(region string) bool {
	if region == "" {
		return false
	}
	for _, r := range region {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			continue
		}
		return false
	}
	return true
}

func awsRegionalScopeID(accountID string, region string) string {
	return "aws:" + accountID + ":" + region
}

func awsScopePrefix(accountID string, region string) string {
	prefix := "aws:" + accountID + ":"
	if region != "" {
		prefix += region + ":"
	}
	return prefix + "%"
}

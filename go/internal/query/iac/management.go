// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"

	"go.opentelemetry.io/otel"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	FindingKindUnmanagedCloudResource = "unmanaged_cloud_resource"
	FindingKindOrphanedCloudResource  = "orphaned_cloud_resource"
	FindingKindUnknownCloudResource   = "unknown_cloud_resource"
	FindingKindAmbiguousCloudResource = "ambiguous_cloud_resource"
	// FindingKindImageVersionDrift is cloudruntime.FindingKindImageVersionDrift
	// (#5453) restated as a query-package string constant: this package must
	// not import the correlation/drift/cloudruntime package (it is a lower
	// layer's classifier, not a query-facing type), so the literal is kept in
	// lockstep by hand and by TestNormalizeIaCManagementFindingKindsAcceptsImageVersionDrift.
	FindingKindImageVersionDrift = "image_version_drift"
	// FindingKindValueComparisonInconclusive is
	// cloudruntime.FindingKindValueComparisonInconclusive (#5837), restated here
	// for the same layering reason as the constant above. It is the value axis's
	// degraded-evidence outcome: cloud, state, and config all agree the resource
	// is Terraform-managed, but not one comparable value could be compared, so
	// the finding asserts uncertainty rather than convergence.
	FindingKindValueComparisonInconclusive = "value_comparison_inconclusive"
)

// ManagementStore reads reducer-materialized cloud management findings.
type ManagementStore interface {
	ListUnmanagedCloudResources(ctx context.Context, filter ManagementFilter) ([]ManagementFindingRow, error)
	CountUnmanagedCloudResources(ctx context.Context, filter ManagementFilter) (int, error)
}

// ReplatformingSelectorStore reads the bounded collector-scope inventory used
// to populate replatforming controls. It is a separate optional port so the
// existing management-plan test stores do not accidentally claim selector
// support.
type ReplatformingSelectorStore interface {
	ListReplatformingSelectors(context.Context, int, []string) (ReplatformingSelectorPage, error)
}

// ReplatformingSelectorOffsetStore is an optional extension of
// ReplatformingSelectorStore supporting bounded zero-based offset pagination
// without changing the frozen ReplatformingSelectorStore / IaCReadAdmission v0
// method set.
type ReplatformingSelectorOffsetStore interface {
	ReplatformingSelectorStore
	ListReplatformingSelectorsPage(ctx context.Context, limit int, offset int, allowedScopeIDs []string) (ReplatformingSelectorPage, error)
}

// ReplatformingSelectorScope is one active, selectable AWS collector scope.
type ReplatformingSelectorScope struct {
	ScopeID      string
	AccountID    string
	Region       string
	Service      string
	FindingCount int
}

// ReplatformingSelectorPage is one bounded selector inventory page.
type ReplatformingSelectorPage struct {
	Scopes    []ReplatformingSelectorScope
	Truncated bool
}

// ManagementFilter bounds cloud management reads to one AWS scope or account.
//
// Scoped and AllowedScopeIDs carry the caller's exact AWS collector-scope
// grant (#5167 W4, bindIaCManagementFilterAccess) through to
// PostgresIaCManagementStore -> postgres.AWSCloudRuntimeDriftFindingFilter,
// the same double-guard shape LiveActivityStore.ReadLiveActivity uses: a
// scoped caller with no granted AWS scope gets zero rows without a query, and
// a scoped caller with grants only ever sees rows whose scope_id is in the
// grant, regardless of what scope_id/account_id the request body asks for.
// The zero value (Scoped false) preserves the pre-#5167 all-scopes behavior,
// so every existing fakeIaCManagementStore test that builds this struct
// without setting Scoped stays correct.
type ManagementFilter struct {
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

// ManagementFindingRow is one query-facing unmanaged cloud resource finding.
type ManagementFindingRow struct {
	ID                           string                      `json:"id"`
	Provider                     string                      `json:"provider"`
	AccountID                    string                      `json:"account_id,omitempty"`
	Region                       string                      `json:"region,omitempty"`
	ResourceType                 string                      `json:"resource_type,omitempty"`
	ResourceID                   string                      `json:"resource_id,omitempty"`
	ARN                          string                      `json:"arn,omitempty"`
	Tags                         map[string]string           `json:"tags,omitempty"`
	FindingKind                  string                      `json:"finding_kind"`
	ManagementStatus             string                      `json:"management_status"`
	Confidence                   float64                     `json:"confidence"`
	ScopeID                      string                      `json:"scope_id"`
	GenerationID                 string                      `json:"generation_id"`
	SourceSystem                 string                      `json:"source_system"`
	CandidateID                  string                      `json:"candidate_id,omitempty"`
	MatchedTerraformStateAddress string                      `json:"matched_terraform_state_address,omitempty"`
	MatchedTerraformConfigFile   string                      `json:"matched_terraform_config_file,omitempty"`
	MatchedTerraformModulePath   string                      `json:"matched_terraform_module_path,omitempty"`
	MatchedOtherIaCSource        string                      `json:"matched_other_iac_source,omitempty"`
	ServiceCandidates            []string                    `json:"service_candidates,omitempty"`
	EnvironmentCandidates        []string                    `json:"environment_candidates,omitempty"`
	DependencyPaths              []string                    `json:"dependency_paths,omitempty"`
	RecommendedAction            string                      `json:"recommended_action"`
	MissingEvidence              []string                    `json:"missing_evidence,omitempty"`
	WarningFlags                 []string                    `json:"warning_flags,omitempty"`
	SafetyGate                   packet.ManagementSafetyGate `json:"safety_gate"`
	Evidence                     []ManagementEvidenceRow     `json:"evidence"`
	// DriftedAttributes carries the bounded declared/observed value pairs for
	// an image_version_drift finding (#5453), the same narrow projection
	// MultiCloudRuntimeDriftFindingRow.DriftedAttributes carries. Empty for
	// every other finding kind.
	DriftedAttributes []querycontract.DriftedAttributeView `json:"drifted_attributes,omitempty"`
}

// ManagementEvidenceRow is one evidence atom explaining a cloud management
// finding.
type ManagementEvidenceRow struct {
	ID             string  `json:"id"`
	SourceSystem   string  `json:"source_system"`
	EvidenceType   string  `json:"evidence_type"`
	ScopeID        string  `json:"scope_id"`
	Key            string  `json:"key"`
	Value          string  `json:"value"`
	Confidence     float64 `json:"confidence"`
	ProvenanceOnly bool    `json:"provenance_only"`
}

type managementRequest struct {
	ScopeID      string   `json:"scope_id"`
	AccountID    string   `json:"account_id"`
	Region       string   `json:"region"`
	ARN          string   `json:"arn"`
	ResourceID   string   `json:"resource_id"`
	FindingKinds []string `json:"finding_kinds"`
	Limit        int      `json:"limit"`
	Offset       int      `json:"offset"`
}

// PostgresIaCManagementStore adapts active AWS runtime drift facts to the
// query package's stable IaC management response contract.
type PostgresIaCManagementStore struct {
	store postgres.AWSCloudRuntimeDriftFindingStore
}

// NewPostgresIaCManagementStore creates a query adapter over AWS runtime drift
// reducer facts in Postgres.
func NewPostgresIaCManagementStore(db *sql.DB) *PostgresIaCManagementStore {
	storeDB := &postgres.InstrumentedDB{
		Inner:     postgres.SQLDB{DB: db},
		Tracer:    otel.Tracer(telemetry.DefaultSignalName),
		StoreName: "iac_management",
	}
	return &PostgresIaCManagementStore{store: postgres.NewAWSCloudRuntimeDriftFindingStore(storeDB)}
}

// NewPostgresIaCManagementStoreWithReadStore reads runtime drift and
// replatforming scope inventory through a guarded query-only connection.
func NewPostgresIaCManagementStoreWithReadStore(reader db.Queryer) *PostgresIaCManagementStore {
	instrumented := &postgres.InstrumentedQueryer{
		Inner: reader, Tracer: otel.Tracer(telemetry.DefaultSignalName), StoreName: "iac_management",
	}
	return &PostgresIaCManagementStore{store: postgres.NewAWSCloudRuntimeDriftFindingReader(instrumented)}
}

// ListReplatformingSelectors maps the Postgres active AWS scope inventory onto
// the query-layer selector contract.
func (s *PostgresIaCManagementStore) ListReplatformingSelectors(
	ctx context.Context,
	limit int,
	allowedScopeIDs []string,
) (ReplatformingSelectorPage, error) {
	return s.ListReplatformingSelectorsPage(ctx, limit, 0, allowedScopeIDs)
}

// ListReplatformingSelectorsPage maps one bounded offset/limit page of the
// Postgres active AWS scope inventory onto the query-layer selector contract.
func (s *PostgresIaCManagementStore) ListReplatformingSelectorsPage(
	ctx context.Context,
	limit int,
	offset int,
	allowedScopeIDs []string,
) (ReplatformingSelectorPage, error) {
	if s == nil {
		return ReplatformingSelectorPage{}, nil
	}
	page, err := s.store.ListActiveReplatformingScopesPage(ctx, limit, offset, allowedScopeIDs)
	if err != nil {
		return ReplatformingSelectorPage{}, err
	}
	scopes := make([]ReplatformingSelectorScope, 0, len(page.Scopes))
	for _, row := range page.Scopes {
		scopes = append(scopes, ReplatformingSelectorScope{
			ScopeID:      row.ScopeID,
			AccountID:    row.AccountID,
			Region:       row.Region,
			Service:      row.Service,
			FindingCount: row.FindingCount,
		})
	}
	return ReplatformingSelectorPage{Scopes: scopes, Truncated: page.Truncated}, nil
}

// ListUnmanagedCloudResources returns the active reducer findings matching the
// bounded IaC management filter.
func (s *PostgresIaCManagementStore) ListUnmanagedCloudResources(
	ctx context.Context,
	filter ManagementFilter,
) ([]ManagementFindingRow, error) {
	if s == nil {
		return nil, nil
	}
	rows, err := s.store.ListActiveFindings(ctx, postgres.AWSCloudRuntimeDriftFindingFilter{
		ScopeID:         filter.ScopeID,
		AccountID:       filter.AccountID,
		Region:          filter.Region,
		ARN:             filter.ARN,
		FindingKinds:    filter.FindingKinds,
		Limit:           filter.Limit,
		Offset:          filter.Offset,
		Scoped:          filter.Scoped,
		AllowedScopeIDs: filter.AllowedScopeIDs,
	})
	if err != nil {
		return nil, err
	}
	findings := make([]ManagementFindingRow, 0, len(rows))
	for _, row := range rows {
		findings = append(findings, AWSRuntimeDriftRowToManagement(row))
	}
	return findings, nil
}

// CountUnmanagedCloudResources returns the total active reducer findings count
// for the same filters used by ListUnmanagedCloudResources.
func (s *PostgresIaCManagementStore) CountUnmanagedCloudResources(
	ctx context.Context,
	filter ManagementFilter,
) (int, error) {
	if s == nil {
		return 0, nil
	}
	return s.store.CountActiveFindings(ctx, postgres.AWSCloudRuntimeDriftFindingFilter{
		ScopeID:         filter.ScopeID,
		AccountID:       filter.AccountID,
		Region:          filter.Region,
		ARN:             filter.ARN,
		FindingKinds:    filter.FindingKinds,
		Scoped:          filter.Scoped,
		AllowedScopeIDs: filter.AllowedScopeIDs,
	})
}

// Fixed bodies for a failed unmanaged cloud resource read. The store error is
// recorded on the request span, never written to the client (#7674).
const (
	unmanagedResourcesCountFailedMessage = "count unmanaged cloud resources failed"
	unmanagedResourcesListFailedMessage  = "list unmanaged cloud resources failed"
)

func (h *Handler) handleUnmanagedCloudResources(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryIaCUnmanagedResources,
		"POST /api/v0/iac/unmanaged-resources",
		ManagementCapability,
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), ManagementCapability) {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"unmanaged cloud resource analysis requires reducer-materialized AWS runtime drift findings",
			querycontract.ErrorCodeUnsupportedCapability,
			ManagementCapability,
			h.profile(),
			querycontract.RequiredProfile(ManagementCapability),
		)
		return
	}

	var req managementRequest
	if err := querycontract.ReadJSONPositiveLimit(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	filter, err := normalizeIaCManagementRequest(req)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	filter = bindIaCManagementFilterAccess(r.Context(), filter)
	if h == nil || h.Management == nil {
		querycontract.WriteError(w, http.StatusServiceUnavailable, "IaC management store is required")
		return
	}

	totalFindings, err := h.Management.CountUnmanagedCloudResources(r.Context(), filter)
	if err != nil {
		writeIaCReadFailure(w, r, err, ManagementCapability, unmanagedResourcesCountFailedMessage)
		return
	}
	findings, err := h.Management.ListUnmanagedCloudResources(r.Context(), filter)
	if err != nil {
		writeIaCReadFailure(w, r, err, ManagementCapability, unmanagedResourcesListFailedMessage)
		return
	}
	findings = normalizeIaCManagementFindingsSafety(findings)

	truncated := ManagementTruncated(filter.Offset, len(findings), totalFindings)
	querycontract.WriteSuccess(w, r, http.StatusOK, map[string]any{
		"scope_id":              filter.ScopeID,
		"account_id":            filter.AccountID,
		"region":                filter.Region,
		"arn":                   filter.ARN,
		"story":                 managementListStory(filter, findings, totalFindings),
		"finding_groups":        managementFindingGroups(findings),
		"safety_summary":        managementSafetySummary(findings),
		"finding_kinds":         filter.FindingKinds,
		"findings":              findings,
		"findings_count":        len(findings),
		"total_findings_count":  totalFindings,
		"limit":                 filter.Limit,
		"offset":                filter.Offset,
		"truncated":             truncated,
		"next_offset":           ManagementNextOffset(filter.Offset, len(findings), totalFindings),
		"pagination":            pagination.OffsetExact(len(findings), filter.Limit, filter.Offset, totalFindings, truncated, ""),
		"truth_basis":           "materialized_reducer_rows",
		"analysis_status":       "materialized_aws_runtime_drift",
		"graph_projection_note": "fact-backed read model; graph nodes remain a later ADR-shaped projection",
		"limitations": []string{
			"bounded to active AWS runtime drift reducer facts for the requested scope or account",
			"raw tags remain provenance evidence and do not infer environment or ownership truth",
			"cloud mutation and Terraform import generation are intentionally out of scope",
		},
	}, querycontract.BuildTruthEnvelope(
		h.profile(),
		ManagementCapability,
		querycontract.TruthBasisSemanticFacts,
		"resolved from reducer-materialized AWS runtime drift findings",
	))
}

func normalizeIaCManagementRequest(req managementRequest) (ManagementFilter, error) {
	filter := ManagementFilter{
		ScopeID:   strings.TrimSpace(req.ScopeID),
		AccountID: strings.TrimSpace(req.AccountID),
		Region:    strings.TrimSpace(req.Region),
		ARN:       strings.TrimSpace(firstNonEmpty(req.ARN, req.ResourceID)),
		Limit:     req.Limit,
		Offset:    req.Offset,
	}
	kinds, err := NormalizeManagementFindingKinds(req.FindingKinds)
	if err != nil {
		return ManagementFilter{}, err
	}
	filter.FindingKinds = kinds
	if filter.ScopeID == "" && filter.AccountID == "" {
		return ManagementFilter{}, fmt.Errorf("scope_id or account_id is required")
	}
	if filter.AccountID != "" && !postgres.ValidAWSCloudRuntimeDriftAccountID(filter.AccountID) {
		return ManagementFilter{}, fmt.Errorf("account_id must be a 12-digit AWS account ID")
	}
	if filter.Region != "" && filter.AccountID == "" && filter.ScopeID == "" {
		return ManagementFilter{}, fmt.Errorf("region requires account_id or scope_id")
	}
	// The region rule is the drift store's own, applied whenever a region is
	// set: the store rejects a malformed region for any filter, and a store
	// rejection would answer HTTP 500 for the caller's bad input (#11850).
	if filter.Region != "" && !postgres.ValidAWSCloudRuntimeDriftRegion(filter.Region) {
		return ManagementFilter{}, fmt.Errorf("region must contain only lowercase letters, digits, and hyphens")
	}
	if filter.Limit < 0 {
		return ManagementFilter{}, fmt.Errorf("limit must be >= 1")
	}
	if filter.Limit == 0 {
		filter.Limit = managementDefaultLimit
	}
	if filter.Limit > managementMaxLimit {
		filter.Limit = managementMaxLimit
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	if len(filter.FindingKinds) == 0 {
		filter.FindingKinds = []string{
			FindingKindAmbiguousCloudResource,
			FindingKindOrphanedCloudResource,
			FindingKindUnmanagedCloudResource,
			FindingKindUnknownCloudResource,
		}
	}
	return filter, nil
}

func NormalizeManagementFindingKinds(raw []string) ([]string, error) {
	allowed := map[string]bool{
		FindingKindAmbiguousCloudResource: true,
		FindingKindOrphanedCloudResource:  true,
		FindingKindUnmanagedCloudResource: true,
		FindingKindUnknownCloudResource:   true,
		FindingKindImageVersionDrift:      true,
		// #5837: a caller must be able to ASK for the degraded-evidence rows,
		// otherwise the only way to see them is to widen a page that also
		// carries real drift.
		FindingKindValueComparisonInconclusive: true,
	}
	seen := map[string]struct{}{}
	var kinds []string
	for _, kind := range raw {
		kind = strings.ToLower(strings.TrimSpace(kind))
		if kind == "" {
			continue
		}
		if !allowed[kind] {
			return nil, fmt.Errorf("unsupported finding_kind %q", kind)
		}
		if _, ok := seen[kind]; ok {
			continue
		}
		seen[kind] = struct{}{}
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	return kinds, nil
}

func ManagementTruncated(offset int, returned int, total int) bool {
	return offset+returned < total
}

func ManagementNextOffset(offset int, returned int, total int) *int {
	if !ManagementTruncated(offset, returned, total) {
		return nil
	}
	next := offset + returned
	return &next
}

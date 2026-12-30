// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"errors"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/retirement"
	"github.com/eshu-hq/eshu/go/internal/scope"
	cypherretirement "github.com/eshu-hq/eshu/go/internal/storage/cypher/retirement"
	retirementstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement/store"
)

func TestIsRepositoryScope(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		scopeID       string
		scopeKind     string
		collectorKind string
		want          bool
	}{
		{"git default branch", "git-repository-scope:repository:r_123", "repository", "git", true},
		{"git ref scope", "git-repository-scope:repository:r_123@main", "repository_ref", "git", true},
		{"go reachability derived", "go-reachability://repository:r_123", "scanner_worker", "scanner_worker", true},
		{"scope_kind repository", "custom:r_123", "repository", "oci_registry", true},
		{"collector_kind git", "custom:r_123", "cluster", "git", true},
		{"standalone oci registry", "oci-registry://ghcr.io/org/app", "container_registry_repository", "oci_registry", false},
		{"standalone package registry", "pkg-registry://npm/lodash", "package_registry", "package_registry", false},
		{"standalone sbom", "sbom://ghcr.io/org/app@sha256:abc", "sbom_attestation", "sbom_attestation", false},
		{"standalone aws region", "aws://123456789012/us-east-1", "region", "aws", false},
		{"standalone k8s cluster", "k8s://prod-us-east-1", "cluster", "kubernetes_live", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := IsRepositoryScope(tc.scopeID, tc.scopeKind, tc.collectorKind); got != tc.want {
				t.Fatalf("IsRepositoryScope(%q, %q, %q) = %v, want %v", tc.scopeID, tc.scopeKind, tc.collectorKind, got, tc.want)
			}
		})
	}
}

func TestStandalonePurgeStatementsMatchCensusExplicitTables(t *testing.T) {
	t.Parallel()

	var stmtTables []string
	for _, s := range standalonePurgeBeforeScopeStatements {
		stmtTables = append(stmtTables, s.table)
	}
	for _, s := range standalonePurgeByGenerationBeforeScopeStatements {
		stmtTables = append(stmtTables, s.table)
	}
	for _, s := range standalonePurgeAfterScopeStatements {
		stmtTables = append(stmtTables, s.table)
	}
	sort.Strings(stmtTables)

	censusTables := retirement.StandaloneExplicitDeleteTables()
	if !slices.Equal(stmtTables, censusTables) {
		t.Fatalf("standalone purge explicit tables drift from census:\npurge:  %v\ncensus: %v", stmtTables, censusTables)
	}
}

func TestValidateAndSortFenceItems(t *testing.T) {
	t.Parallel()

	if _, err := validateAndSortFenceItems(ScopeRetirementFenceRequest{
		ReasonCode:         retirementstore.RetirementReasonOperatorRetired,
		IdempotencyKeyHash: "k",
	}); err == nil {
		t.Fatal("empty items: got nil error, want error")
	}
	if _, err := validateAndSortFenceItems(ScopeRetirementFenceRequest{
		Items: []ScopeRetirementMarkItem{
			{RetirementID: "sr_1", ScopeID: "s_b"},
			{RetirementID: "sr_2", ScopeID: "s_b"},
		},
		ReasonCode:         retirementstore.RetirementReasonOperatorRetired,
		IdempotencyKeyHash: "k",
	}); err == nil {
		t.Fatal("duplicate scope_id: got nil error, want error")
	}
	ordered, err := validateAndSortFenceItems(ScopeRetirementFenceRequest{
		Items: []ScopeRetirementMarkItem{
			{RetirementID: "sr_2", ScopeID: "s_z"},
			{RetirementID: "sr_1", ScopeID: "s_a"},
		},
		ReasonCode:         retirementstore.RetirementReasonOperatorRetired,
		IdempotencyKeyHash: "k",
	})
	if err != nil {
		t.Fatalf("valid items: %v", err)
	}
	if ordered[0].ScopeID != "s_a" || ordered[1].ScopeID != "s_z" {
		t.Fatalf("ordered = %+v, want [s_a, s_z]", ordered)
	}
}

func TestSupportedStandaloneCollectorKindsCoveredByGraphRetractLabels(t *testing.T) {
	t.Parallel()

	retractSet := make(map[string]struct{})
	for _, label := range cypherretirement.ScopeRetirementRetractLabels() {
		retractSet[label] = struct{}{}
	}
	kindLabels := supportedStandaloneCollectorKindLabels
	if len(kindLabels) == 0 {
		t.Fatal("supportedStandaloneCollectorKindLabels is empty")
	}
	for kind, labels := range kindLabels {
		if !IsSupportedStandaloneCollectorKind(string(kind)) {
			t.Errorf("allowlisted kind %q rejected by IsSupportedStandaloneCollectorKind", kind)
		}
		for _, label := range labels {
			if _, ok := retractSet[label]; !ok {
				t.Errorf("allowlisted collector_kind %q writes label %q missing from ScopeRetirementRetractLabels", kind, label)
			}
		}
	}
	for _, unsupported := range []scope.CollectorKind{
		scope.CollectorGit,
		scope.CollectorTerraformState,
		scope.CollectorAWS,
		scope.CollectorAzure,
		scope.CollectorGCP,
		scope.CollectorKubernetesLive,
		scope.CollectorDocumentation,
		scope.CollectorCloudflare,
		scope.CollectorPagerDuty,
		scope.CollectorScannerWorker,
		scope.CollectorSemanticExtraction,
		scope.CollectorCICDRun,
		scope.CollectorWebhook,
		"",
	} {
		if IsSupportedStandaloneCollectorKind(string(unsupported)) {
			t.Errorf("unsupported collector_kind %q was erroneously allowlisted", unsupported)
		}
	}
}

func TestStandaloneRetirementLiveWorkSQLIncludesRetrying(t *testing.T) {
	t.Parallel()

	wantStatuses := []string{"'pending'", "'retrying'", "'claimed'", "'running'"}
	for _, tc := range []struct {
		name string
		sql  string
	}{
		{"fact_work_items", scopeRetirementHasLiveFactWorkSQL},
		{"workflow_work_items", scopeRetirementHasLiveWorkflowWorkSQL},
	} {
		for _, st := range wantStatuses {
			if !strings.Contains(tc.sql, st) {
				t.Errorf("%s liveness SQL missing status %s: %s", tc.name, st, tc.sql)
			}
		}
	}
	foundWorkflowPurge := false
	for _, stmt := range standalonePurgeBeforeScopeStatements {
		if stmt.table == "workflow_work_items" {
			foundWorkflowPurge = true
			for _, st := range wantStatuses {
				if !strings.Contains(stmt.query, st) {
					t.Errorf("workflow_work_items purge guard missing status %s: %s", st, stmt.query)
				}
			}
		}
	}
	if !foundWorkflowPurge {
		t.Fatal("workflow_work_items purge statement not found")
	}
}

func TestScopeRetirementRefusalErrorFormattingAndUnwrap(t *testing.T) {
	t.Parallel()

	var nilErr *ScopeRetirementRefusalError
	if got := nilErr.Error(); got != "scope retirement refused" {
		t.Fatalf("nil.Error() = %q, want %q", got, "scope retirement refused")
	}
	if nilErr.Unwrap() != nil {
		t.Fatalf("nil.Unwrap() = %v, want nil", nilErr.Unwrap())
	}

	withDetail := &ScopeRetirementRefusalError{
		ScopeID: "oci-registry://ghcr.io/org/app",
		Detail:  "active fact work",
		Err:     ErrScopeRetirementLiveWork,
	}
	if !strings.Contains(withDetail.Error(), "active fact work") || !errors.Is(withDetail, ErrScopeRetirementLiveWork) {
		t.Fatalf("withDetail = %q / unwrap=%v", withDetail.Error(), withDetail.Unwrap())
	}

	noDetail := &ScopeRetirementRefusalError{
		ScopeID: "oci-registry://ghcr.io/org/app",
		Err:     ErrScopeRetirementNotFound,
	}
	if strings.Contains(noDetail.Error(), ": :") || !errors.Is(noDetail, ErrScopeRetirementNotFound) {
		t.Fatalf("noDetail = %q / unwrap=%v", noDetail.Error(), noDetail.Unwrap())
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql/driver"
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/incident/model"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
)

func scopedRuntimeContext(repositories, scopes []string) context.Context {
	return auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "workspace-a",
		AllowedRepositoryIDs: repositories,
		AllowedScopeIDs:      scopes,
	})
}

// TestIncidentRuntimeFiltersBindRepositoryGrant pins the three sub-store
// filters (#11848 review F1): scoped grants are copied onto the filter the
// way the sibling list handlers bind them; unscoped callers are unchanged.
func TestIncidentRuntimeFiltersBindRepositoryGrant(t *testing.T) {
	t.Parallel()

	scoped := querycontract.RepositoryAccessFilterFromContext(scopedRuntimeContext([]string{"repo-a"}, []string{"scope-a"}))
	unscoped := querycontract.RepositoryAccessFilterFromContext(context.Background())

	catalog := catalogFilterWithAccess(querycontract.ServiceCatalogCorrelationFilter{EntityRef: "e"}, scoped)
	if !reflect.DeepEqual(catalog.AllowedRepositoryIDs, []string{"repo-a"}) ||
		!reflect.DeepEqual(catalog.AllowedScopeIDs, []string{"scope-a"}) {
		t.Errorf("scoped catalog filter = %+v, want grant bound", catalog)
	}
	if got := catalogFilterWithAccess(querycontract.ServiceCatalogCorrelationFilter{}, unscoped); got.AllowedRepositoryIDs != nil || got.AllowedScopeIDs != nil {
		t.Errorf("unscoped catalog filter = %+v, want no grant", got)
	}
	cicd := cicdFilterWithAccess(querycontract.CICDRunCorrelationFilter{ArtifactDigest: "d"}, scoped)
	if !reflect.DeepEqual(cicd.AllowedRepositoryIDs, []string{"repo-a"}) ||
		!reflect.DeepEqual(cicd.AllowedScopeIDs, []string{"scope-a"}) {
		t.Errorf("scoped cicd filter = %+v, want grant bound", cicd)
	}
	if got := cicdFilterWithAccess(querycontract.CICDRunCorrelationFilter{}, unscoped); got.AllowedRepositoryIDs != nil || got.AllowedScopeIDs != nil {
		t.Errorf("unscoped cicd filter = %+v, want no grant", got)
	}
	image := imageFilterWithAccess(supplychain.ContainerImageIdentityFilter{RepositoryID: "r"}, scoped)
	if !reflect.DeepEqual(image.AllowedSourceRepositoryIDs, []string{"repo-a", "scope-a"}) {
		t.Errorf("scoped image filter = %+v, want grant bound", image)
	}
	if got := imageFilterWithAccess(supplychain.ContainerImageIdentityFilter{}, unscoped); got.AllowedSourceRepositoryIDs != nil {
		t.Errorf("unscoped image filter = %+v, want no grant", got)
	}
}

// TestIncidentRuntimeCICDByImageRefDropsUngrantedRows covers the image-ref
// CI/CD read's Go defense-in-depth check (the SQL binds the grant before the
// limit): a scoped caller keeps only rows whose repository or scope it holds.
func TestIncidentRuntimeCICDByImageRefDropsUngrantedRows(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	rows := [][]driver.Value{
		{"run-a", "ci:scope-a", "g", "derived", "u", "run-a", observedAt, "1.0.0", []byte(`{"repository_id":"repo-a","commit_sha":"aaa"}`)},
		{"run-b", "ci:scope-b", "g", "derived", "u", "run-b", observedAt, "1.0.0", []byte(`{"repository_id":"repo-b","commit_sha":"bbb"}`)},
		{"run-c", "ci:scope-c", "g", "derived", "u", "run-c", observedAt, "1.0.0", []byte(`{"repository_id":"repo-c","commit_sha":"ccc"}`)},
	}
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want []string
	}{
		{name: "unscoped", ctx: context.Background(), want: []string{"run-a", "run-b", "run-c"}},
		{name: "repository grant", ctx: scopedRuntimeContext([]string{"repo-a"}, nil), want: []string{"run-a"}},
		{name: "scope grant", ctx: scopedRuntimeContext(nil, []string{"ci:scope-c"}), want: []string{"run-c"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, _ := openIncidentContextStoreTestDB(t, []incidentContextStoreQueryResult{{
				match: "reducer_ci_cd_run_correlation", columns: incidentContextFactColumns(), rows: rows,
			}})
			got, err := NewStore(db).readIncidentCICDRunCorrelations(tc.ctx, incidentContainerImageIdentity{ImageRef: "registry.example/app:1"})
			if err != nil {
				t.Fatalf("readIncidentCICDRunCorrelations() error = %v", err)
			}
			ids := make([]string, 0, len(got))
			for _, correlation := range got {
				ids = append(ids, correlation.FactID)
			}
			if !reflect.DeepEqual(ids, tc.want) {
				t.Fatalf("correlations = %v, want %v", ids, tc.want)
			}
		})
	}
}

// TestIncidentRuntimeEmptyScopedGrantReadsNothing proves a scoped caller
// with no grant reaches no runtime read, since empty grant arrays read as
// unscoped in the sub-store SQL.
func TestIncidentRuntimeEmptyScopedGrantReadsNothing(t *testing.T) {
	t.Parallel()

	db, recorder := openIncidentContextStoreTestDB(t, nil)
	incident := model.IncidentContextIncident{}
	incident.Service.URL = "https://example.pagerduty.com/services/P1"
	got, err := NewStore(db).readIncidentRuntimeEvidence(scopedRuntimeContext(nil, nil), model.IncidentContextFilter{}, incident)
	if err != nil || got != nil {
		t.Fatalf("runtime evidence = %v, %v; want nil, nil", got, err)
	}
	if len(recorder.queries) != 0 {
		t.Fatalf("queries = %d, want 0", len(recorder.queries))
	}
}

// TestIncidentDeclaredRoutingEmptyScopedGrantReadsNothing proves a scoped
// caller with no grant never reaches the declared-routing read, whose SQL
// matches declarations in every repository.
func TestIncidentDeclaredRoutingEmptyScopedGrantReadsNothing(t *testing.T) {
	t.Parallel()

	db, recorder := openIncidentContextStoreTestDB(t, nil)
	incident := model.IncidentContextIncident{}
	incident.Service.Summary = "checkout-api"
	got, err := NewStore(db).readIncidentDeclaredPagerDutyRouting(scopedRuntimeContext(nil, nil), incident)
	if err != nil || got != nil {
		t.Fatalf("declared routing = %v, %v; want nil, nil", got, err)
	}
	if len(recorder.queries) != 0 {
		t.Fatalf("queries = %d, want 0", len(recorder.queries))
	}
}

// TestIncidentObservedRoutingStaysInAnchorScope covers review F6 at the
// store: a scoped caller keeps only observed PagerDuty facts from the
// incident anchor's scope, and an anchor with no scope reads nothing.
func TestIncidentObservedRoutingStaysInAnchorScope(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	payload := []byte(`{"provider":"pagerduty","source_class":"observed","source_kind":"pagerduty_api","outcome":"exact",` +
		`"resource_class":"service","provider_object_id":"PSVC1","scope_id":"x","declared_match_state":"matched",` +
		`"redaction_state":"none","service_id":"PSVC1"}`)
	rows := [][]driver.Value{
		{"observed-own", "pd:own", "g", "observed", "u", "observed-own", observedAt, "1.0.0", payload},
		{"observed-other", "pd:other", "g", "observed", "u", "observed-other", observedAt, "1.0.0", payload},
	}
	for _, tc := range []struct {
		name        string
		ctx         context.Context
		anchorScope string
		want        []string
		wantQueries int
	}{
		{name: "unscoped", ctx: context.Background(), anchorScope: "pd:own", want: []string{"observed-own", "observed-other"}, wantQueries: 1},
		{name: "scoped", ctx: scopedRuntimeContext([]string{"repo-a"}, nil), anchorScope: "pd:own", want: []string{"observed-own"}, wantQueries: 1},
		{name: "scoped without anchor scope", ctx: scopedRuntimeContext([]string{"repo-a"}, nil), want: []string{}, wantQueries: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, recorder := openIncidentContextStoreTestDB(t, []incidentContextStoreQueryResult{{
				match: "incident_routing.observed_pagerduty_service", columns: incidentContextFactColumns(), rows: rows,
			}})
			incident := model.IncidentContextIncident{ScopeID: tc.anchorScope}
			incident.Service.ID = "PSVC1"
			got, err := NewStore(db).readIncidentObservedPagerDutyRouting(tc.ctx, incident)
			if err != nil {
				t.Fatalf("readIncidentObservedPagerDutyRouting() error = %v", err)
			}
			ids := make([]string, 0, len(got))
			for _, item := range got {
				ids = append(ids, item.FactID)
			}
			if !reflect.DeepEqual(ids, tc.want) {
				t.Fatalf("observed = %v, want %v", ids, tc.want)
			}
			if len(recorder.queries) != tc.wantQueries {
				t.Fatalf("queries = %d, want %d", len(recorder.queries), tc.wantQueries)
			}
		})
	}
}

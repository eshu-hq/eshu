// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query_test

import (
	"context"
	"database/sql/driver"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/incident/model"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
)

// scopedIncidentAnswers prepends the durable owning-repository edge the
// scoped authorizer resolves to the incident runtime fixture.
func scopedIncidentAnswers(owningRepository string, opts testutil.IncidentRuntimeOptions) []testutil.RoutedQueryAnswer {
	return append([]testutil.RoutedQueryAnswer{{
		QueryContains: "SELECT DISTINCT correlation.payload->>'repository_id'",
		Columns:       []string{"repository_id"},
		Rows:          [][]driver.Value{{owningRepository}},
	}}, testutil.IncidentRuntimeAnswers(1, opts)...)
}

// scopedIncidentContext is a scoped caller granted repositories and scopes.
func scopedIncidentContext(repositories, scopes []string) context.Context {
	return auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "workspace-a",
		AllowedRepositoryIDs: repositories,
		AllowedScopeIDs:      scopes,
	})
}

// requireGrantBound fails unless every dispatched read selected by match
// bound grantID in the array at argIndex, and at least one such read ran.
func requireGrantBound(
	t *testing.T,
	recorder *testutil.ScopeQueryerRecorder,
	name string,
	match func(query string, args []driver.Value) bool,
	argIndex int,
	grantID string,
) {
	t.Helper()
	queries := recorder.Queries()
	seen := 0
	for i, args := range recorder.Args() {
		if !match(queries[i], args) {
			continue
		}
		seen++
		if len(args) <= argIndex {
			t.Fatalf("%s read has %d args, want a grant at index %d", name, len(args), argIndex)
		}
		if contains, _ := testutil.GrantArrayContains(args[argIndex], grantID); !contains {
			t.Fatalf("%s read grant arg = %v, want it bound to %q", name, args[argIndex], grantID)
		}
	}
	if seen == 0 {
		t.Fatalf("%s read was not issued", name)
	}
}

func firstArgIs(kind string) func(string, []driver.Value) bool {
	return func(_ string, args []driver.Value) bool {
		if len(args) == 0 {
			return false
		}
		first, ok := args[0].(string)
		return ok && first == kind
	}
}

func queryContains(fragment string) func(string, []driver.Value) bool {
	return func(query string, _ []driver.Value) bool { return strings.Contains(query, fragment) }
}

func requireBodyOmits(t *testing.T, body string, values ...string) {
	t.Helper()
	for _, value := range values {
		if strings.Contains(body, value) {
			t.Fatalf("body leaks %q: %s", value, body)
		}
	}
}

const scopedIncidentQuery = "provider=pagerduty&scope_id=" + testutil.IncidentAnchorScopeID

// TestCoreRouterIncidentContextScopedRuntimeDoesNotLeakOtherRepository is the
// #11848 review F1 regression: a scoped caller granted only the incident's
// owning repository must not see the evidence chain of the repository the
// catalog link points at. The catalog read binds the grant and the
// out-of-grant slots report missing.
func TestCoreRouterIncidentContextScopedRuntimeDoesNotLeakOtherRepository(t *testing.T) {
	t.Parallel()

	rec, recorder := coreIncidentRoute(t,
		scopedIncidentAnswers("repo-a", testutil.IncidentRuntimeOptions{}),
		scopedIncidentContext([]string{"repo-a"}, nil),
		scopedIncidentQuery,
	)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	requireBodyOmits(t, rec.Body.String(),
		testutil.IncidentRuntimeRepositoryID, testutil.IncidentRuntimeDigest,
		testutil.IncidentRuntimeCommitSHA, testutil.IncidentRuntimeWorkloadName,
	)
	response := decodeIncidentEnvelope(t, rec)
	for _, slot := range []model.IncidentEvidenceSlot{
		model.IncidentSlotDeployable, model.IncidentSlotImage,
		model.IncidentSlotBuildDeploy, model.IncidentSlotRuntimeArtifact,
	} {
		requireIncidentEdgeMissing(t, response, slot)
	}
	requireGrantBound(t, recorder, "catalog",
		firstArgIs(testutil.IncidentCatalogCorrelationFactKind),
		testutil.IncidentCorrelationGrantArgIndex, "repo-a")
}

// TestCoreRouterIncidentContextScopedRuntimeInGrant proves an in-grant
// scoped caller still gets the runtime chain, every sub-store read binds the
// grant, and the Kubernetes slot follows the cluster scope grant.
func TestCoreRouterIncidentContextScopedRuntimeInGrant(t *testing.T) {
	t.Parallel()

	repo := testutil.IncidentRuntimeRepositoryID
	for _, tc := range []struct {
		name        string
		scopes      []string
		wantRuntime bool
	}{
		{name: "cluster not granted", wantRuntime: false},
		{name: "cluster granted", scopes: []string{testutil.IncidentRuntimeClusterScopeID}, wantRuntime: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec, recorder := coreIncidentRoute(t,
				scopedIncidentAnswers(repo, testutil.IncidentRuntimeOptions{}),
				scopedIncidentContext([]string{repo}, tc.scopes),
				scopedIncidentQuery,
			)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
			}
			response := decodeIncidentEnvelope(t, rec)
			testutil.AssertIncidentEdge(t, response.EvidencePath, model.IncidentSlotDeployable, model.IncidentTruthExact)
			testutil.AssertIncidentEdge(t, response.EvidencePath, model.IncidentSlotImage, model.IncidentTruthExact)
			requireIncidentEdgePresent(t, response, model.IncidentSlotBuildDeploy)
			if tc.wantRuntime {
				requireIncidentEdgePresent(t, response, model.IncidentSlotRuntimeArtifact)
			} else {
				requireIncidentEdgeMissing(t, response, model.IncidentSlotRuntimeArtifact)
				requireBodyOmits(t, rec.Body.String(), testutil.IncidentRuntimeWorkloadName)
			}
			requireGrantBound(t, recorder, "catalog", firstArgIs(testutil.IncidentCatalogCorrelationFactKind),
				testutil.IncidentCorrelationGrantArgIndex, repo)
			requireGrantBound(t, recorder, "image", queryContains(testutil.IncidentContainerImageQueryFragment),
				testutil.IncidentImageGrantArgIndex, repo)
			requireGrantBound(t, recorder, "cicd", firstArgIs(testutil.IncidentCICDRunCorrelationFactKind),
				testutil.IncidentCorrelationGrantArgIndex, repo)
		})
	}
}

// TestCoreRouterIncidentContextScopedRuntimeSubStoreOutOfGrant isolates the
// image and CI/CD grant bindings: an in-grant catalog link whose image or
// CI/CD run belongs to an ungranted repository reports that slot missing.
func TestCoreRouterIncidentContextScopedRuntimeSubStoreOutOfGrant(t *testing.T) {
	t.Parallel()

	repo := testutil.IncidentRuntimeRepositoryID
	for _, tc := range []struct {
		name    string
		opts    testutil.IncidentRuntimeOptions
		missing model.IncidentEvidenceSlot
		omit    string
	}{
		{
			name:    "image source repository",
			opts:    testutil.IncidentRuntimeOptions{ImageSourceRepositoryID: "repo-builder"},
			missing: model.IncidentSlotImage,
			omit:    testutil.IncidentRuntimeDigest,
		},
		{
			name:    "ci/cd repository",
			opts:    testutil.IncidentRuntimeOptions{CICDRepositoryID: "repo-ci"},
			missing: model.IncidentSlotBuildDeploy,
			omit:    testutil.IncidentRuntimeCommitSHA,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec, _ := coreIncidentRoute(t,
				scopedIncidentAnswers(repo, tc.opts),
				scopedIncidentContext([]string{repo}, nil),
				scopedIncidentQuery,
			)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
			}
			requireIncidentEdgeMissing(t, decodeIncidentEnvelope(t, rec), tc.missing)
			requireBodyOmits(t, rec.Body.String(), tc.omit)
		})
	}
}

// TestCoreRouterIncidentContextScopedOutOfAuthorizerGrant keeps the
// authorizer in front of every read: an incident owned outside the grant is
// 404 with no catalog read.
func TestCoreRouterIncidentContextScopedOutOfAuthorizerGrant(t *testing.T) {
	t.Parallel()

	rec, recorder := coreIncidentRoute(t,
		scopedIncidentAnswers(testutil.IncidentRuntimeRepositoryID, testutil.IncidentRuntimeOptions{}),
		scopedIncidentContext([]string{"repo-other"}, nil),
		scopedIncidentQuery,
	)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body = %s", rec.Code, rec.Body.String())
	}
	if got := incidentQueriesWithFirstArg(recorder, testutil.IncidentCatalogCorrelationFactKind); got != 0 {
		t.Fatalf("catalog read count = %d, want 0", got)
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
)

// TestHandleRejectsNilManifestConsumptionExtractor covers the fail-closed guard
// in Handle directly, by constructing the handler with a nil
// ExtractManifestConsumptions rather than reading the registered production
// handler's field.
//
// The distinction is the whole point of this test. The reducer root's
// TestSecurityAlertReconciliationRegistrationCarriesTheManifestConsumptionSeam
// guards the WIRING -- that the registered handler carries a non-nil seam -- and
// so it only ever calls Handle with the field already populated. Deleting the
// guard leaves that test green, because the branch it protects is never taken.
// A guard whose removal no test notices is not covered.
//
// Both assertions matter. The error proves the call is rejected; the untouched
// writer proves it is rejected BEFORE anything durable is written, which is the
// property "fail closed" actually names. A nil seam is a forgotten wire, not an
// absence of manifest evidence: without the guard every lockfile-only alert
// reconciles as provider_only and commits that wrong decision as truth.
func TestHandleRejectsNilManifestConsumptionExtractor(t *testing.T) {
	writer := &recordingSecurityAlertReconciliationWriter{}
	handler := SecurityAlertReconciliationHandler{
		FactLoader:                  &recordingSecurityAlertReconciliationFactLoader{},
		Writer:                      writer,
		ExtractManifestConsumptions: nil,
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-nil-extractor",
		ScopeID:      "repo-guard",
		GenerationID: "generation-1",
		SourceSystem: "security_alert",
		Domain:       reducercontract.DomainSecurityAlertReconciliation,
	})

	if err == nil {
		t.Fatalf("Handle accepted a nil ExtractManifestConsumptions; want the fail-closed error. result=%+v", result)
	}
	if !strings.Contains(err.Error(), "manifest consumption extractor is required") {
		t.Fatalf("Handle error = %q, want it to name the missing manifest consumption extractor", err.Error())
	}
	if result.Status != "" {
		t.Fatalf("Handle returned status %q on the fail-closed path; want the zero Result", result.Status)
	}
	if writer.calls != 0 {
		t.Fatalf("Handle wrote %d batch(es) before failing closed; want 0 -- the guard must reject before any durable write", writer.calls)
	}
}

// TestSecurityAlertReconciliationFilterResolvesCanonicalRepoByRepoSlugAndRepoName
// reproduces #12420 (F-5): real git repository facts (RepositoryFactEnvelope)
// carry "name": "api" and "repo_slug": "acme/api" (not "full_name"), while
// Dependabot alerts carry "repository_name": "acme/api". Extracting repo_slug
// and repo_name alongside name and full_name resolves the canonical
// repository:r_<hash> ID into filter.RepositoryIDs without admitting unrelated
// repositories.
func TestSecurityAlertReconciliationFilterResolvesCanonicalRepoByRepoSlugAndRepoName(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactID:   "repo-api",
			ScopeID:  "scope:git:acme/api",
			FactKind: factload.FactKindRepository,
			Payload: map[string]any{
				"graph_id":   "repository:r_api12345",
				"graph_kind": "repository",
				"repo_id":    "repository:r_api12345",
				"name":       "api",
				"repo_slug":  "acme/api",
			},
		},
		{
			FactID:   "repo-worker",
			ScopeID:  "scope:git:acme/worker",
			FactKind: factload.FactKindRepository,
			Payload: map[string]any{
				"graph_id":  "repository:r_worker6789",
				"repo_id":   "repository:r_worker6789",
				"name":      "worker",
				"repo_name": "acme/worker",
			},
		},
		{
			FactID:   "repo-other",
			ScopeID:  "scope:git:acme/other",
			FactKind: factload.FactKindRepository,
			Payload: map[string]any{
				"graph_id":  "repository:r_other9999",
				"repo_id":   "repository:r_other9999",
				"name":      "other",
				"repo_slug": "acme/other",
			},
		},
		{
			FactID:   "alert-api",
			ScopeID:  "security-alert:github:acme/api",
			FactKind: facts.SecurityAlertRepositoryAlertFactKind,
			Payload: map[string]any{
				"provider":        "github_dependabot",
				"repository_id":   "security-alert:github:acme/api",
				"repository_name": "acme/api",
				"package_id":      "pkg:npm/lodash",
				"cve_ids":         []string{"CVE-2021-23337"},
			},
		},
		{
			FactID:   "alert-worker",
			ScopeID:  "security-alert:github:acme/worker",
			FactKind: facts.SecurityAlertRepositoryAlertFactKind,
			Payload: map[string]any{
				"provider":        "github_dependabot",
				"repository_id":   "security-alert:github:acme/worker",
				"repository_name": "acme/worker",
				"package_id":      "pkg:npm/semver",
				"cve_ids":         []string{"CVE-2022-25883"},
			},
		},
	}

	filter := securityAlertReconciliationFilter(envelopes)
	for _, want := range []string{"repository:r_api12345", "repository:r_worker6789"} {
		if !slices.Contains(filter.RepositoryIDs, want) {
			t.Fatalf("filter.RepositoryIDs = %v, want canonical repository id %q", filter.RepositoryIDs, want)
		}
	}
	if slices.Contains(filter.RepositoryIDs, "repository:r_other9999") {
		t.Fatalf("filter.RepositoryIDs = %v, must not include unrelated repository:r_other9999", filter.RepositoryIDs)
	}
}

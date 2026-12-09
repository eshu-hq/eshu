// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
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
	for _, wantPkg := range []string{
		"pkg:npm/lodash",
		"npm://registry.npmjs.org/lodash",
		"pkg:npm/semver",
		"npm://registry.npmjs.org/semver",
	} {
		if !slices.Contains(filter.PackageIDs, wantPkg) {
			t.Fatalf("filter.PackageIDs = %v, want %q", filter.PackageIDs, wantPkg)
		}
	}
}

// TestExtractActiveSecurityAlertRepositoriesHandlesTombstonesAndNamelessRepos
// pins extractActiveSecurityAlertRepositories edge cases: non-repository facts
// and tombstoned repository facts are excluded, named repos emit one entry per
// unique normalized name without a spurious blank-name entry, and a repository
// with no name fields still emits one ID-only entry.
func TestExtractActiveSecurityAlertRepositoriesHandlesTombstonesAndNamelessRepos(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{
			FactID:      "repo-tombstone",
			ScopeID:     "scope:git:acme/api",
			FactKind:    factload.FactKindRepository,
			IsTombstone: true,
			Payload: map[string]any{
				"graph_id":  "repository:r_tombstoned",
				"repo_slug": "acme/api",
			},
		},
		{
			FactID:   "alert-ignored",
			ScopeID:  "security-alert:github:acme/api",
			FactKind: facts.SecurityAlertRepositoryAlertFactKind,
			Payload: map[string]any{
				"repository_id":   "security-alert:github:acme/api",
				"repository_name": "acme/api",
			},
		},
		{
			FactID:   "repo-named",
			ScopeID:  "scope:git:acme/api",
			FactKind: factload.FactKindRepository,
			Payload: map[string]any{
				"graph_id":  "repository:r_api",
				"name":      "api",
				"repo_slug": "acme/api",
			},
		},
		{
			FactID:   "repo-nameless",
			ScopeID:  "scope:git:acme/nameless",
			FactKind: factload.FactKindRepository,
			Payload: map[string]any{
				"graph_id": "repository:r_nameless",
			},
		},
	}

	got := extractActiveSecurityAlertRepositories(envelopes)
	want := []SecurityAlertConsumption{
		{RepositoryID: "repository:r_api", RepositoryName: "api"},
		{RepositoryID: "repository:r_api", RepositoryName: "acme/api"},
		{RepositoryID: "repository:r_nameless", RepositoryName: ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("extractActiveSecurityAlertRepositories() = %#v, want %#v", got, want)
	}

	// Verify the filter also excludes the tombstoned repository when matching
	// an alert for acme/api.
	filter := securityAlertReconciliationFilter(envelopes)
	if slices.Contains(filter.RepositoryIDs, "repository:r_tombstoned") {
		t.Fatalf("filter.RepositoryIDs = %v, must not include tombstoned repository:r_tombstoned", filter.RepositoryIDs)
	}
	if !slices.Contains(filter.RepositoryIDs, "repository:r_api") {
		t.Fatalf("filter.RepositoryIDs = %v, want active repository:r_api", filter.RepositoryIDs)
	}
}

// TestHandleRepositoryLoadingOrderAndErrorWrapping verifies all repository-fact
// loading paths in SecurityAlertReconciliationHandler.Handle (#12420):
//  1. Alert trigger pre-loads active repository facts BEFORE loadActiveEvidence
//     so canonical repository IDs reach filter.RepositoryIDs, and calls the
//     repository loader only once (even when the repository catalog is empty).
//  2. Non-alert trigger (package_registry.package) loads active repository
//     facts AFTER loadActiveEvidence when active evidence introduces alerts,
//     and skips loading when no alerts exist anywhere.
//  3. Repository load errors on both pre-load and post-load paths preserve the
//     underlying error chain via %w (errors.Is).
//  4. A loader implementing activeRepositoryFactLoader +
//     activeSecurityAlertReconciliationFactLoader (without
//     activePackageManifestDependencyFactLoader) still loads repositories,
//     while a bare repository-only loader without either downstream loader does
//     not.
func TestHandleRepositoryLoadingOrderAndErrorWrapping(t *testing.T) {
	t.Parallel()

	noopExtractor := func([]ProviderSecurityAlert, []facts.Envelope) []SecurityAlertConsumption {
		return nil
	}
	providerAlert := securityAlertEnvelope("alert-1", "security-alert:github:acme/api", map[string]any{
		"provider":              "github_dependabot",
		"provider_alert_number": int64(1),
		"provider_state":        "open",
		"repository_name":       "acme/api",
		"package_id":            "pkg:npm/lodash",
		"cve_ids":               []string{"CVE-2021-23337"},
	})
	repoFact := facts.Envelope{
		FactID:   "repo-api",
		ScopeID:  "scope:git:acme/api",
		FactKind: factload.FactKindRepository,
		Payload: map[string]any{
			"graph_id":  "repository:r_api",
			"name":      "api",
			"repo_slug": "acme/api",
		},
	}
	pkgTrigger := facts.Envelope{
		FactID:   "pkg-lodash",
		ScopeID:  "npm://registry.npmjs.org/lodash",
		FactKind: chain.PackageRegistryPackageFactKind,
		Payload: map[string]any{
			"package_id": "npm://registry.npmjs.org/lodash",
		},
	}
	baseIntent := reducercontract.Intent{
		IntentID:     "intent-repo-order",
		ScopeID:      "security-alert:github:acme/api",
		GenerationID: "gen-1",
		SourceSystem: "security_alert",
		Domain:       reducercontract.DomainSecurityAlertReconciliation,
		AttemptCount: 3,
	}

	t.Run("alert trigger pre-loads repos before active evidence into filter", func(t *testing.T) {
		t.Parallel()
		loader := &repoAwareSecurityAlertReconciliationFactLoader{
			scopeFacts:      []facts.Envelope{providerAlert},
			repositoryFacts: []facts.Envelope{repoFact},
		}
		writer := &recordingSecurityAlertReconciliationWriter{}
		handler := SecurityAlertReconciliationHandler{
			FactLoader:                  loader,
			Writer:                      writer,
			ExtractManifestConsumptions: noopExtractor,
		}
		if _, err := handler.Handle(context.Background(), baseIntent); err != nil {
			t.Fatalf("Handle() error = %v, want nil", err)
		}
		if loader.repositoryCalls != 1 {
			t.Fatalf("repositoryCalls = %d, want 1", loader.repositoryCalls)
		}
		wantOrder := []string{"repositories", "active"}
		if !reflect.DeepEqual(loader.callOrder, wantOrder) {
			t.Fatalf("callOrder = %v, want %v", loader.callOrder, wantOrder)
		}
		if !slices.Contains(loader.lastFilter.RepositoryIDs, "repository:r_api") {
			t.Fatalf("lastFilter.RepositoryIDs = %v, want canonical repository:r_api", loader.lastFilter.RepositoryIDs)
		}
	})

	t.Run("alert trigger with empty repo catalog does not load repositories twice", func(t *testing.T) {
		t.Parallel()
		loader := &repoAwareSecurityAlertReconciliationFactLoader{
			scopeFacts:      []facts.Envelope{providerAlert},
			repositoryFacts: nil,
		}
		handler := SecurityAlertReconciliationHandler{
			FactLoader:                  loader,
			Writer:                      &recordingSecurityAlertReconciliationWriter{},
			ExtractManifestConsumptions: noopExtractor,
		}
		if _, err := handler.Handle(context.Background(), baseIntent); err != nil {
			t.Fatalf("Handle() error = %v, want nil", err)
		}
		if loader.repositoryCalls != 1 {
			t.Fatalf("repositoryCalls = %d, want 1 (must not re-query empty repository catalog)", loader.repositoryCalls)
		}
	})

	t.Run("alert trigger wraps pre-load repository error", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("repo pre-load failed")
		loader := &repoAwareSecurityAlertReconciliationFactLoader{
			scopeFacts:    []facts.Envelope{providerAlert},
			repositoryErr: sentinel,
		}
		writer := &recordingSecurityAlertReconciliationWriter{}
		handler := SecurityAlertReconciliationHandler{
			FactLoader:                  loader,
			Writer:                      writer,
			ExtractManifestConsumptions: noopExtractor,
		}
		_, err := handler.Handle(context.Background(), baseIntent)
		if !errors.Is(err, sentinel) {
			t.Fatalf("Handle() error = %v, want errors.Is(_, %v)", err, sentinel)
		}
		if writer.calls != 0 {
			t.Fatalf("writer.calls = %d, want 0 on pre-load error", writer.calls)
		}
	})

	t.Run("package trigger loads repositories after active alerts arrive", func(t *testing.T) {
		t.Parallel()
		loader := &repoAwareSecurityAlertReconciliationFactLoader{
			scopeFacts:      []facts.Envelope{pkgTrigger},
			activeFacts:     []facts.Envelope{providerAlert},
			repositoryFacts: []facts.Envelope{repoFact},
		}
		var sawRepoFact bool
		handler := SecurityAlertReconciliationHandler{
			FactLoader: loader,
			Writer:     &recordingSecurityAlertReconciliationWriter{},
			ExtractManifestConsumptions: func(_ []ProviderSecurityAlert, envs []facts.Envelope) []SecurityAlertConsumption {
				for _, env := range envs {
					if env.FactKind == factload.FactKindRepository && env.FactID == "repo-api" {
						sawRepoFact = true
					}
				}
				return nil
			},
		}
		pkgIntent := baseIntent
		pkgIntent.ScopeID = "npm://registry.npmjs.org/lodash"
		pkgIntent.SourceSystem = "package_registry"
		if _, err := handler.Handle(context.Background(), pkgIntent); err != nil {
			t.Fatalf("Handle() error = %v, want nil", err)
		}
		if loader.repositoryCalls != 1 {
			t.Fatalf("repositoryCalls = %d, want 1", loader.repositoryCalls)
		}
		wantOrder := []string{"active", "repositories"}
		if !reflect.DeepEqual(loader.callOrder, wantOrder) {
			t.Fatalf("callOrder = %v, want %v", loader.callOrder, wantOrder)
		}
		if !sawRepoFact {
			t.Fatal("ExtractManifestConsumptions did not receive post-loaded repository fact")
		}
	})

	t.Run("package trigger with no alerts skips repository load", func(t *testing.T) {
		t.Parallel()
		loader := &repoAwareSecurityAlertReconciliationFactLoader{
			scopeFacts:      []facts.Envelope{pkgTrigger},
			activeFacts:     nil,
			repositoryFacts: []facts.Envelope{repoFact},
		}
		handler := SecurityAlertReconciliationHandler{
			FactLoader:                  loader,
			Writer:                      &recordingSecurityAlertReconciliationWriter{},
			ExtractManifestConsumptions: noopExtractor,
		}
		pkgIntent := baseIntent
		pkgIntent.ScopeID = "npm://registry.npmjs.org/lodash"
		pkgIntent.SourceSystem = "package_registry"
		if _, err := handler.Handle(context.Background(), pkgIntent); err != nil {
			t.Fatalf("Handle() error = %v, want nil", err)
		}
		if loader.repositoryCalls != 0 {
			t.Fatalf("repositoryCalls = %d, want 0 when no provider alerts exist", loader.repositoryCalls)
		}
	})

	t.Run("package trigger wraps post-load repository error", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("repo post-load failed")
		loader := &repoAwareSecurityAlertReconciliationFactLoader{
			scopeFacts:    []facts.Envelope{pkgTrigger},
			activeFacts:   []facts.Envelope{providerAlert},
			repositoryErr: sentinel,
		}
		writer := &recordingSecurityAlertReconciliationWriter{}
		handler := SecurityAlertReconciliationHandler{
			FactLoader:                  loader,
			Writer:                      writer,
			ExtractManifestConsumptions: noopExtractor,
		}
		pkgIntent := baseIntent
		pkgIntent.ScopeID = "npm://registry.npmjs.org/lodash"
		pkgIntent.SourceSystem = "package_registry"
		_, err := handler.Handle(context.Background(), pkgIntent)
		if !errors.Is(err, sentinel) {
			t.Fatalf("Handle() error = %v, want errors.Is(_, %v)", err, sentinel)
		}
		if writer.calls != 0 {
			t.Fatalf("writer.calls = %d, want 0 on post-load error", writer.calls)
		}
	})

	t.Run("bare repository-only loader without reconciliation or manifest loader skips repo load", func(t *testing.T) {
		t.Parallel()
		loader := &bareRepoOnlyFactLoader{
			scopeFacts: []facts.Envelope{providerAlert},
		}
		handler := SecurityAlertReconciliationHandler{
			FactLoader:                  loader,
			Writer:                      &recordingSecurityAlertReconciliationWriter{},
			ExtractManifestConsumptions: noopExtractor,
		}
		if _, err := handler.Handle(context.Background(), baseIntent); err != nil {
			t.Fatalf("Handle() error = %v, want nil", err)
		}
		if loader.repositoryCalls != 0 {
			t.Fatalf("repositoryCalls = %d, want 0 when neither active reconciliation nor manifest loader is implemented", loader.repositoryCalls)
		}
	})
}

type repoAwareSecurityAlertReconciliationFactLoader struct {
	scopeFacts      []facts.Envelope
	activeFacts     []facts.Envelope
	repositoryFacts []facts.Envelope
	repositoryErr   error
	repositoryCalls int
	lastFilter      SecurityAlertReconciliationFactFilter
	callOrder       []string
}

func (l *repoAwareSecurityAlertReconciliationFactLoader) ListFacts(
	context.Context,
	string,
	string,
) ([]facts.Envelope, error) {
	return append([]facts.Envelope(nil), l.scopeFacts...), nil
}

func (l *repoAwareSecurityAlertReconciliationFactLoader) ListFactsByKind(
	context.Context,
	string,
	string,
	[]string,
) ([]facts.Envelope, error) {
	return append([]facts.Envelope(nil), l.scopeFacts...), nil
}

func (l *repoAwareSecurityAlertReconciliationFactLoader) ListActiveSecurityAlertReconciliationFacts(
	_ context.Context,
	filter SecurityAlertReconciliationFactFilter,
) ([]facts.Envelope, error) {
	l.callOrder = append(l.callOrder, "active")
	l.lastFilter = filter
	return append([]facts.Envelope(nil), l.activeFacts...), nil
}

func (l *repoAwareSecurityAlertReconciliationFactLoader) ListActiveRepositoryFacts(
	context.Context,
) ([]facts.Envelope, error) {
	l.callOrder = append(l.callOrder, "repositories")
	l.repositoryCalls++
	if l.repositoryErr != nil {
		return nil, l.repositoryErr
	}
	return append([]facts.Envelope(nil), l.repositoryFacts...), nil
}

type bareRepoOnlyFactLoader struct {
	scopeFacts      []facts.Envelope
	repositoryCalls int
}

func (l *bareRepoOnlyFactLoader) ListFacts(
	context.Context,
	string,
	string,
) ([]facts.Envelope, error) {
	return append([]facts.Envelope(nil), l.scopeFacts...), nil
}

func (l *bareRepoOnlyFactLoader) ListActiveRepositoryFacts(
	context.Context,
) ([]facts.Envelope, error) {
	l.repositoryCalls++
	return nil, nil
}

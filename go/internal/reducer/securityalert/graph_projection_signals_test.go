// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
)

// failingCatalogAlertLoader fails the active repository catalog load.
type failingCatalogAlertLoader struct {
	kindFilteringAlertLoader
	err error
}

func (l *failingCatalogAlertLoader) ListActiveRepositoryFacts(context.Context) ([]facts.Envelope, error) {
	return nil, l.err
}

func providerAlertEnvelope(repositoryID string) facts.Envelope {
	return facts.Envelope{
		FactID: "code-1", ScopeID: "security-alert://github/example-org", GenerationID: "gen-1",
		FactKind: facts.SecurityAlertCodeScanningAlertFactKind,
		Payload:  map[string]any{"repository_id": repositoryID},
	}
}

// TestGraphRepositoryResolverCatalogLoad proves the resolver marks the
// catalog loaded only when a non-canonical alert forced the load, that one
// pass's catalog is read at most once however many projections resolve over
// it, and that a failed catalog load returns the cause wrapped for retry
// classification.
func TestGraphRepositoryResolverCatalogLoad(t *testing.T) {
	t.Parallel()

	provider := []facts.Envelope{providerAlertEnvelope("security-alert:github:example-org/api")}
	catalogLoader := &repositoryAlertLoader{
		repositories: []facts.Envelope{activeRepositoryFact("repository:r_api00001", "api", "example-org/api")},
	}
	loaded := SecurityAlertReconciliationHandler{FactLoader: catalogLoader}
	catalog := &alertRepositoryCatalog{}
	resolver, err := loaded.alertRepositoryResolver(context.Background(), catalog, hasNonCanonicalAlertRepository(provider))
	if err != nil {
		t.Fatalf("graphRepositoryResolver: %v", err)
	}
	if !resolver.catalogLoaded || resolver.repositories != 1 {
		t.Fatalf("resolver catalogLoaded=%v repositories=%d, want the catalog loaded", resolver.catalogLoaded, resolver.repositories)
	}
	again, err := loaded.alertRepositoryResolver(context.Background(), catalog, true)
	if err != nil {
		t.Fatalf("second resolver: %v", err)
	}
	if catalogLoader.calls != 1 || !again.catalogLoaded || again.repositories != 1 || again == resolver {
		t.Fatalf("catalog loads=%d second=%#v, want one cached load and a fresh resolver over it", catalogLoader.calls, again)
	}

	canonical, err := loaded.alertRepositoryResolver(context.Background(), &alertRepositoryCatalog{},
		hasNonCanonicalAlertRepository([]facts.Envelope{providerAlertEnvelope("repository:r_api00001")}))
	if err != nil {
		t.Fatalf("graphRepositoryResolver canonical: %v", err)
	}
	if canonical.catalogLoaded {
		t.Fatal("catalogLoaded = true, want false when every alert is canonical")
	}

	sentinel := errors.New("catalog store down")
	failing := SecurityAlertReconciliationHandler{FactLoader: &failingCatalogAlertLoader{err: sentinel}}
	if _, err := failing.alertRepositoryResolver(context.Background(), &alertRepositoryCatalog{}, true); !errors.Is(err, sentinel) {
		t.Fatalf("graphRepositoryResolver error = %v, want the catalog load error wrapped", err)
	}
}

// TestSecurityAlertGraphRepositoryResolverExactCatalogID proves a
// non-canonical alert repository_id that names a catalog id exactly resolves
// to that id, with no slug or name to match on.
func TestSecurityAlertGraphRepositoryResolverExactCatalogID(t *testing.T) {
	t.Parallel()

	resolver := newSecurityAlertGraphRepositoryResolver([]facts.Envelope{slugRepositoryFact("legacy-repo-id", "", "")})
	want := graphmodel.RepositoryResolution{RepositoryID: "legacy-repo-id", Outcome: graphmodel.RepositoryResolved}
	if got := resolver.resolve("legacy-repo-id", ""); got != want {
		t.Fatalf("resolve(legacy-repo-id) = %#v, want %#v", got, want)
	}
}

// TestProviderRepositorySlug proves only a provider-scoped id or a bare
// org/repo slug yields a slug; an id with a colon but no provider prefix, or
// with no slash, yields none.
func TestProviderRepositorySlug(t *testing.T) {
	t.Parallel()

	for in, want := range map[string]string{
		"security-alert:github:example-org/api": "example-org/api",
		"security-alert:github":                 "",
		"example-org/api":                       "example-org/api",
		"github:example-org/api":                "",
		"legacy-repo-id":                        "",
		"":                                      "",
	} {
		if got := providerRepositorySlug(in); got != want {
			t.Errorf("providerRepositorySlug(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestLogGraphRepositoryResolutionLevel proves the resolution log is INFO
// only when every distinct repository resolved, and WARN whenever any is
// unresolved or ambiguous, alone or together, with the counts and catalog
// flag on the line.
func TestLogGraphRepositoryResolutionLevel(t *testing.T) {
	t.Parallel()

	catalog := []facts.Envelope{
		activeRepositoryFact("repository:r_api00001", "api", "example-org/api"),
		activeRepositoryFact("repository:r_lib00001", "lib", "example-org/lib"),
		activeRepositoryFact("repository:r_lib00002", "lib", "example-org/lib"),
	}
	const resolvedID, ambiguousID, unresolvedID = "security-alert:github:example-org/api",
		"security-alert:github:example-org/lib", "security-alert:github:example-org/missing"
	for _, tc := range []struct {
		name                            string
		ids                             []string
		level                           string
		resolved, unresolved, ambiguous int
	}{
		{"all resolved", []string{resolvedID}, "INFO", 1, 0, 0},
		{"ambiguous only", []string{ambiguousID}, "WARN", 0, 0, 1},
		{"unresolved only", []string{unresolvedID}, "WARN", 0, 1, 0},
		{"unresolved and ambiguous", []string{unresolvedID, ambiguousID}, "WARN", 0, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			handler := SecurityAlertReconciliationHandler{
				Logger: slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})),
			}
			resolver := newSecurityAlertGraphRepositoryResolver(catalog)
			resolver.catalogLoaded = true
			for _, id := range tc.ids {
				resolver.resolve(id, "")
			}
			handler.logGraphRepositoryResolution(context.Background(), reducercontract.Intent{
				ScopeID: "security-alert://github/example-org", GenerationID: "gen-1",
				Domain: reducercontract.DomainSecurityAlertReconciliation,
			}, resolver)
			var line map[string]any
			if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
				t.Fatalf("decode log line %q: %v", buf.String(), err)
			}
			if line["level"] != tc.level {
				t.Fatalf("level = %v, want %s", line["level"], tc.level)
			}
			for key, want := range map[string]int{
				"repositories_resolved": tc.resolved, "repositories_unresolved": tc.unresolved, "repositories_ambiguous": tc.ambiguous,
			} {
				if got := fmt.Sprint(line[key]); got != fmt.Sprint(want) {
					t.Fatalf("%s = %s, want %d", key, got, want)
				}
			}
			if line["repository_catalog_loaded"] != true {
				t.Fatalf("repository_catalog_loaded = %v, want true", line["repository_catalog_loaded"])
			}
		})
	}
}

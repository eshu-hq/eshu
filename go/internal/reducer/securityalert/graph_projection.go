// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// SecurityAlertGraphProjector projects one scope generation's dependency,
// Code Scanning, and Secret Scanning alerts into the Neo4j supply-chain graph
// as metadata-only SecurityAlert nodes (#12258). The graphmodel Projector
// implements it.
type SecurityAlertGraphProjector interface {
	ProjectSecurityAlerts(ctx context.Context, in graphmodel.SecurityAlertInput) (graphmodel.WriteStats, error)
}

// projectSupplyChainAlerts runs the scanning alert read model and the alert
// graph projection, each once per generation: on the unpartitioned intent or
// on partition 0, the one partition that carries include_unscoped_alerts.
// The graph reads the whole generation's alert facts with its own kind load,
// so a partition's repository filter never hides an alert from the graph.
// Both projections resolve provider repository ids over one active
// repository catalog, loaded at most once per pass (#12784).
func (h SecurityAlertReconciliationHandler) projectSupplyChainAlerts(
	ctx context.Context,
	intent reducercontract.Intent,
	partition securityAlertPartitionSpec,
) ([]factdecode.QuarantinedFact, error) {
	catalog := &alertRepositoryCatalog{}
	quarantined, err := h.projectScanningAlerts(ctx, intent, partition, catalog)
	if err != nil {
		return nil, err
	}
	if h.GraphProjector == nil || (partition.active && !partition.includeUnscopedAlerts) {
		return quarantined, nil
	}
	envelopes, err := factload.LoadFactsForKinds(ctx, h.FactLoader, intent.ScopeID, intent.GenerationID, graphmodel.SecurityAlertFactKinds())
	if err != nil {
		return nil, fmt.Errorf("load security alert graph facts: %w", err)
	}
	resolver, err := h.alertRepositoryResolver(ctx, catalog, hasNonCanonicalAlertRepository(envelopes))
	if err != nil {
		return nil, err
	}
	if _, err := h.GraphProjector.ProjectSecurityAlerts(ctx, graphmodel.SecurityAlertInput{
		ScopeID: intent.ScopeID, GenerationID: intent.GenerationID, Envelopes: envelopes,
		ResolveRepository: resolver.resolve,
	}); err != nil {
		return nil, fmt.Errorf("project security alert graph: %w", err)
	}
	h.logGraphRepositoryResolution(ctx, intent, resolver)
	return quarantined, nil
}

// alertRepositoryCatalog caches the active repository catalog for one
// handler pass, so the scanning alert read model and the alert graph share
// one catalog read. It is used by one pass at a time and is not safe for
// concurrent use.
type alertRepositoryCatalog struct {
	loaded       bool
	repositories []facts.Envelope
}

// alertRepositoryResolver builds a fresh repository resolver over the active
// repository catalog, the same index the reconciliation's
// provider-to-canonical repository mapping reads (#12420). The catalog is
// read only when needed (an alert names a non-canonical repository_id) and
// at most once per catalog, so a generation of canonical alerts costs no
// catalog read. Each caller gets its own resolver, so each projection's
// resolution counts stay its own.
func (h SecurityAlertReconciliationHandler) alertRepositoryResolver(
	ctx context.Context,
	catalog *alertRepositoryCatalog,
	needed bool,
) (*securityAlertGraphRepositoryResolver, error) {
	loader, ok := h.FactLoader.(activeRepositoryFactLoader)
	if !ok || !needed {
		return newSecurityAlertGraphRepositoryResolver(nil), nil
	}
	if !catalog.loaded {
		repositories, err := loader.ListActiveRepositoryFacts(telemetry.ContextWithRepositoryCatalogDomain(ctx, string(reducercontract.DomainSecurityAlertReconciliation)))
		if err != nil {
			return nil, fmt.Errorf("load active repository facts for security alerts: %w", factload.ClassifyFactLoadError(err))
		}
		catalog.loaded, catalog.repositories = true, repositories
	}
	resolver := newSecurityAlertGraphRepositoryResolver(catalog.repositories)
	resolver.catalogLoaded = true
	return resolver, nil
}

// hasNonCanonicalAlertRepository reports whether a live alert names a
// non-canonical repository_id. The graph projects a tombstone by its alert
// id alone, so tombstones never need the catalog there.
func hasNonCanonicalAlertRepository(envelopes []facts.Envelope) bool {
	for _, env := range envelopes {
		if env.IsTombstone {
			continue
		}
		if !canonicalRepositoryID(payloadcore.PayloadStr(env.Payload, "repository_id")) {
			return true
		}
	}
	return false
}

// canonicalRepositoryID reports whether id is a canonical repository id
// (repository:r_<hex>, internal/repositoryidentity): the repository: prefix
// followed by a non-empty suffix.
func canonicalRepositoryID(id string) bool {
	rest, ok := strings.CutPrefix(strings.TrimSpace(id), "repository:")
	return ok && rest != ""
}

// securityAlertGraphRepositoryResolver resolves an alert's provider
// repository identity to one canonical repository id over the active
// repository index, failing closed on no match or more than one. It counts
// each distinct identity once for the projection's resolution log. It is
// used by one projection call at a time and is not safe for concurrent use.
type securityAlertGraphRepositoryResolver struct {
	index         securityAlertGraphRepoIndex
	catalogLoaded bool
	repositories  int
	seen          map[string]string
}

type securityAlertGraphRepositorySummary struct {
	resolved, unresolved, ambiguous int
}

func newSecurityAlertGraphRepositoryResolver(repositories []facts.Envelope) *securityAlertGraphRepositoryResolver {
	return &securityAlertGraphRepositoryResolver{
		index:        newSecurityAlertGraphRepoIndex(repositories),
		repositories: len(repositories),
		seen:         map[string]string{},
	}
}

// resolve keeps an already canonical repository id; otherwise it tries an
// exact catalog id, then the alert's org-qualified slug (from
// security-alert:<provider>:<org>/<repo> or an org/repo repository name)
// against catalog slugs only. A qualified alert falls back to its short names
// (repository name, then the slug's last segment) only against repositories
// that carry no org-qualified slug, so other-org/api never attaches to
// example-org/api; an alert with no org qualifier matches short names
// against the whole catalog. Two different org-qualified slugs on one alert
// are unresolved. The first key that names any repository decides: exactly
// one is resolved, more than one is ambiguous.
func (r *securityAlertGraphRepositoryResolver) resolve(repositoryID, repositoryName string) graphmodel.RepositoryResolution {
	res := r.lookup(repositoryID, repositoryName)
	r.seen[strings.TrimSpace(repositoryID)+"\x00"+strings.TrimSpace(repositoryName)] = res.Outcome
	return res
}

func (r *securityAlertGraphRepositoryResolver) lookup(repositoryID, repositoryName string) graphmodel.RepositoryResolution {
	id := strings.TrimSpace(repositoryID)
	if canonicalRepositoryID(id) {
		return graphmodel.RepositoryResolution{RepositoryID: id, Outcome: graphmodel.RepositoryResolved}
	}
	if id != "" {
		if res, decided := decideRepositoryCandidates(r.index.byID[id]); decided {
			return res
		}
	}
	unresolved := graphmodel.RepositoryResolution{Outcome: graphmodel.RepositoryUnresolved}
	var qualified string
	var shortNames []string
	for _, key := range []string{providerRepositorySlug(id), repositoryName} {
		switch key = normalizeSecurityAlertRepositoryName(key); {
		case key == "":
		case strings.Contains(key, "/"):
			if qualified != "" && qualified != key {
				// The id and the name qualify two different repositories.
				return unresolved
			}
			qualified = key
		default:
			shortNames = append(shortNames, key)
		}
	}
	byShortName := r.index.byName
	if qualified != "" {
		if res, decided := decideRepositoryCandidates(r.index.bySlug[qualified]); decided {
			return res
		}
		shortNames = append(shortNames, normalizeSecurityAlertRepositoryName(securityAlertRepositoryNameFromID(qualified)))
		byShortName = r.index.slugless
	}
	for _, name := range shortNames {
		if name == "" {
			continue
		}
		if res, decided := decideRepositoryCandidates(byShortName[name]); decided {
			return res
		}
	}
	return unresolved
}

// securityAlertGraphRepoIndex indexes the active repository catalog for the
// graph resolver. It keeps org-qualified slugs (org/repo) apart from bare
// short names, so a qualified alert never reaches a repository that carries
// a different qualified slug through a short name alone.
type securityAlertGraphRepoIndex struct {
	byID, bySlug, byName map[string][]string
	// slugless holds the short names of repositories that carry no
	// org-qualified slug, the only short-name targets a qualified alert may
	// fall back to.
	slugless map[string][]string
}

func newSecurityAlertGraphRepoIndex(envelopes []facts.Envelope) securityAlertGraphRepoIndex {
	idx := securityAlertGraphRepoIndex{
		byID: map[string][]string{}, bySlug: map[string][]string{},
		byName: map[string][]string{}, slugless: map[string][]string{},
	}
	hasSlug := map[string]bool{}
	for _, repo := range extractActiveSecurityAlertRepositories(envelopes) {
		id := strings.TrimSpace(repo.RepositoryID)
		if id == "" {
			continue
		}
		idx.byID[id] = append(idx.byID[id], id)
		switch name := normalizeSecurityAlertRepositoryName(repo.RepositoryName); {
		case name == "":
		case strings.Contains(name, "/"):
			idx.bySlug[name] = append(idx.bySlug[name], id)
			hasSlug[id] = true
		default:
			idx.byName[name] = append(idx.byName[name], id)
		}
	}
	for name, ids := range idx.byName {
		for _, id := range ids {
			if !hasSlug[id] {
				idx.slugless[name] = append(idx.slugless[name], id)
			}
		}
	}
	return idx
}

// decideRepositoryCandidates reports the outcome of one index key's
// candidates; decided is false when the key names no repository.
func decideRepositoryCandidates(candidates []string) (graphmodel.RepositoryResolution, bool) {
	unique := payloadcore.UniqueSortedStrings(candidates)
	switch len(unique) {
	case 0:
		return graphmodel.RepositoryResolution{}, false
	case 1:
		return graphmodel.RepositoryResolution{RepositoryID: unique[0], Outcome: graphmodel.RepositoryResolved}, true
	default:
		return graphmodel.RepositoryResolution{Outcome: graphmodel.RepositoryAmbiguous}, true
	}
}

// providerRepositorySlug returns the org/repo slug of a provider-scoped
// repository id (security-alert:<provider>:<org>/<repo>), or the id itself
// when it is a bare org/repo slug, else "".
func providerRepositorySlug(id string) string {
	if rest, ok := strings.CutPrefix(id, "security-alert:"); ok {
		if _, slug, found := strings.Cut(rest, ":"); found {
			return strings.TrimSpace(slug)
		}
		return ""
	}
	if strings.Contains(id, "/") && !strings.Contains(id, ":") {
		return id
	}
	return ""
}

func (r *securityAlertGraphRepositoryResolver) summary() securityAlertGraphRepositorySummary {
	var s securityAlertGraphRepositorySummary
	for _, outcome := range r.seen {
		switch outcome {
		case graphmodel.RepositoryResolved:
			s.resolved++
		case graphmodel.RepositoryAmbiguous:
			s.ambiguous++
		default:
			s.unresolved++
		}
	}
	return s
}

// logGraphRepositoryResolution logs the distinct provider repositories the
// graph projection resolved, could not resolve, or found ambiguous. An
// unresolved or ambiguous repository owns no FLAGS_REPOSITORY edge, so the
// line is WARN whenever either count is non-zero.
func (h SecurityAlertReconciliationHandler) logGraphRepositoryResolution(
	ctx context.Context,
	intent reducercontract.Intent,
	resolver *securityAlertGraphRepositoryResolver,
) {
	summary := resolver.summary()
	level := slog.LevelInfo
	if summary.unresolved+summary.ambiguous > 0 {
		level = slog.LevelWarn
	}
	h.logger().LogAttrs(ctx, level, "security alert graph repository resolution",
		slog.String(telemetry.LogKeyDomain, string(intent.Domain)),
		slog.String(telemetry.LogKeyScopeID, intent.ScopeID),
		slog.String(telemetry.LogKeyGenerationID, intent.GenerationID),
		slog.Int("repositories_resolved", summary.resolved),
		slog.Int("repositories_unresolved", summary.unresolved),
		slog.Int("repositories_ambiguous", summary.ambiguous),
		slog.Bool("repository_catalog_loaded", resolver.catalogLoaded),
		slog.Int("repository_catalog_size", resolver.repositories),
	)
}

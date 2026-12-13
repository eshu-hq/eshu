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
func (h SecurityAlertReconciliationHandler) projectSupplyChainAlerts(
	ctx context.Context,
	intent reducercontract.Intent,
	partition securityAlertPartitionSpec,
) ([]factdecode.QuarantinedFact, error) {
	quarantined, err := h.projectScanningAlerts(ctx, intent, partition)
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
	resolver, err := h.graphRepositoryResolver(ctx, envelopes)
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

// graphRepositoryResolver builds the graph's repository resolver over the
// active repository catalog, the same index the reconciliation's
// provider-to-canonical repository mapping reads (#12420). The catalog is
// loaded only when an alert names a non-canonical repository_id, so a
// generation of canonical alerts costs no catalog read.
func (h SecurityAlertReconciliationHandler) graphRepositoryResolver(
	ctx context.Context,
	envelopes []facts.Envelope,
) (*securityAlertGraphRepositoryResolver, error) {
	loader, ok := h.FactLoader.(activeRepositoryFactLoader)
	if !ok || !hasNonCanonicalAlertRepository(envelopes) {
		return newSecurityAlertGraphRepositoryResolver(nil), nil
	}
	repositories, err := loader.ListActiveRepositoryFacts(telemetry.ContextWithRepositoryCatalogDomain(ctx, string(reducercontract.DomainSecurityAlertReconciliation)))
	if err != nil {
		return nil, fmt.Errorf("load active repository facts for security alert graph: %w", factload.ClassifyFactLoadError(err))
	}
	resolver := newSecurityAlertGraphRepositoryResolver(repositories)
	resolver.catalogLoaded = true
	return resolver, nil
}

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
// (repository:r_<hex>, internal/repositoryidentity).
func canonicalRepositoryID(id string) bool {
	return strings.HasPrefix(strings.TrimSpace(id), "repository:")
}

// securityAlertGraphRepositoryResolver resolves an alert's provider
// repository identity to one canonical repository id over the active
// repository index, failing closed on no match or more than one. It counts
// each distinct identity once for the projection's resolution log. It is
// used by one projection call at a time and is not safe for concurrent use.
type securityAlertGraphRepositoryResolver struct {
	index         securityAlertActiveRepoIndex
	catalogLoaded bool
	repositories  int
	seen          map[string]string
}

type securityAlertGraphRepositorySummary struct {
	resolved, unresolved, ambiguous int
}

func newSecurityAlertGraphRepositoryResolver(repositories []facts.Envelope) *securityAlertGraphRepositoryResolver {
	return &securityAlertGraphRepositoryResolver{
		index:        newSecurityAlertActiveRepoIndex(repositories),
		repositories: len(repositories),
		seen:         map[string]string{},
	}
}

// resolve keeps an already canonical repository id; otherwise it tries, in
// order, an exact catalog id, the provider org/repo slug
// (security-alert:<provider>:<org>/<repo>), the alert's repository name, and
// the slug's last segment. The first key that names any repository decides:
// exactly one is resolved, more than one is ambiguous.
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
	slug := providerRepositorySlug(id)
	for _, key := range []string{slug, repositoryName, securityAlertRepositoryNameFromID(slug)} {
		if name := normalizeSecurityAlertRepositoryName(key); name != "" {
			if res, decided := decideRepositoryCandidates(r.index.byName[name]); decided {
				return res
			}
		}
	}
	return graphmodel.RepositoryResolution{Outcome: graphmodel.RepositoryUnresolved}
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

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"context"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	contractrepository "github.com/eshu-hq/eshu/go/internal/query/querycontract/repository"
)

func (h *Handler) listRepositoriesFromContent(ctx context.Context) ([]map[string]any, error) {
	if h == nil || h.Content == nil {
		return []map[string]any{}, nil
	}

	entries, err := h.Content.ListRepositories(ctx)
	if err != nil {
		return nil, err
	}
	repos := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		repos = append(repos, repositoryCatalogMap(entry))
	}
	return repos, nil
}

const retirementEvidenceSource = "retirement/repository"

// filterRepositoryMaps applies the repository list filter to content-catalog
// rows. It composes with (never replaces) the access filter the caller applies
// separately. When IncludeStubs is false, empty-name rows and rows carrying an
// evidence_source other than projector/canonical or retirement/repository are
// excluded (content-catalog rows omit evidence_source and stay admitted as
// indexed content entries).
func filterRepositoryMaps(repos []map[string]any, filter repositoryListFilter) []map[string]any {
	wantName := strings.ToLower(filter.Name)
	kept := make([]map[string]any, 0, len(repos))
	for _, repo := range repos {
		if !filter.IncludeStubs {
			if strings.TrimSpace(querycontract.StringVal(repo, "name")) == "" {
				continue
			}
			if source := querycontract.StringVal(repo, "evidence_source"); source != "" &&
				source != contractrepository.CanonicalEvidenceSource &&
				source != retirementEvidenceSource {
				continue
			}
		}
		if wantName != "" &&
			!strings.Contains(strings.ToLower(querycontract.StringVal(repo, "name")), wantName) &&
			!strings.Contains(strings.ToLower(querycontract.StringVal(repo, "repo_slug")), wantName) {
			continue
		}
		if filter.Org != "" && !repositoryMapMatchesOrg(repo, filter.Org) {
			continue
		}
		kept = append(kept, repo)
	}
	return kept
}

// repositoryMapMatchesOrg matches one repository map against a normalized
// lowercase organization/owner prefix, mirroring repositoryListOrgCondition on
// the graph path: repo_slug takes precedence when it carries a "/" namespace
// separator, otherwise remote_url is matched on "/<org>/" or ":<org>/"
// boundaries so prefix-adjacent orgs (e.g. acme vs acme-labs) never collide.
func repositoryMapMatchesOrg(repo map[string]any, org string) bool {
	prefix := org + "/"
	slug := strings.ToLower(querycontract.StringVal(repo, "repo_slug"))
	if strings.Contains(slug, "/") {
		return strings.HasPrefix(slug, prefix)
	}
	remote := strings.ToLower(querycontract.StringVal(repo, "remote_url"))
	return strings.Contains(remote, "/"+prefix) || strings.Contains(remote, ":"+prefix)
}

// getRepositoryContext returns repository metadata with graph statistics and
// enriched context including entry points, infrastructure entities, language
// distribution, cross-repo relationships, and consumer repositories.
// GetRepositoryStory serves the repository story response. It forwards to
// getRepositoryStory; exported for #6060 so the cross-family endpoint
// contract test in package query can name it from outside this package.

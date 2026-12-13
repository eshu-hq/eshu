// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
	pgsupply "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
)

// RepositoryResolutionCounts reports how one scanning alert projection
// resolved its alerts' repositories (#12784). Each distinct (repository_id,
// repository_name) identity the facts carry is counted once, under the
// outcome the resolver gave it.
type RepositoryResolutionCounts struct {
	// Resolved identities name exactly one canonical repository.
	Resolved int
	// Unresolved identities name no active repository; their alerts keep the
	// raw provider repository_id.
	Unresolved int
	// Ambiguous identities name more than one active repository; their
	// alerts keep the raw provider repository_id.
	Ambiguous int
}

// repositoryCanonicalizer applies one projection's repository resolver to
// scanning alert rows and counts the distinct identities by outcome.
type repositoryCanonicalizer struct {
	resolve graphmodel.RepositoryResolver
	seen    map[string]string
}

func newRepositoryCanonicalizer(resolve graphmodel.RepositoryResolver) *repositoryCanonicalizer {
	if resolve == nil {
		return nil
	}
	return &repositoryCanonicalizer{resolve: resolve, seen: map[string]string{}}
}

// canonicalize rewrites repositoryID to the canonical repository the
// resolver names and returns it, with the superseded raw id ("" when the id
// did not change). An unresolved or ambiguous repository keeps its raw id:
// the alert is never dropped or quarantined for it. providerRepositoryID is
// filled from the raw id when the fact carries none and the raw id is not
// already the canonical one, so the provider identity is never lost.
func (c *repositoryCanonicalizer) canonicalize(repositoryID, repositoryName string, providerRepositoryID *string) (string, string) {
	if c == nil {
		return repositoryID, ""
	}
	res := c.resolve(repositoryID, repositoryName)
	c.seen[repositoryID+"\x00"+strings.TrimSpace(repositoryName)] = res.Outcome
	canonical := strings.TrimSpace(res.RepositoryID)
	if res.Outcome != graphmodel.RepositoryResolved || canonical == "" {
		if *providerRepositoryID == "" {
			*providerRepositoryID = repositoryID
		}
		return repositoryID, ""
	}
	if canonical == repositoryID {
		return repositoryID, ""
	}
	if *providerRepositoryID == "" {
		*providerRepositoryID = repositoryID
	}
	return canonical, repositoryID
}

// canonicalizeRow canonicalizes one decoded scanning alert row in place.
func (c *repositoryCanonicalizer) canonicalizeRow(row *pgsupply.ScanningAlert) {
	row.RepositoryID, row.SupersededRepositoryID = c.canonicalize(row.RepositoryID, row.RepositoryName, &row.ProviderRepositoryID)
}

// counts summarizes the distinct identities seen, or nil when the projection
// ran without a resolver.
func (c *repositoryCanonicalizer) counts() *RepositoryResolutionCounts {
	if c == nil {
		return nil
	}
	var out RepositoryResolutionCounts
	for _, outcome := range c.seen {
		switch outcome {
		case graphmodel.RepositoryResolved:
			out.Resolved++
		case graphmodel.RepositoryAmbiguous:
			out.Ambiguous++
		default:
			out.Unresolved++
		}
	}
	return &out
}

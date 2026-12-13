// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/eshu-hq/eshu/go/internal/sourcetool"
)

// Bounds for the filter parameters. The org ceiling matches
// list_indexed_repositories; the list ceiling bounds the raw item count so a
// huge comma list is a 400 before any dedupe work.
const (
	ecosystemDependencyGraphMaxOrgLength   = 200
	ecosystemDependencyGraphMaxFilterItems = 64
	ecosystemSatisfiedByVerb               = "SATISFIED_BY"
)

// ecosystemIndexedRepositoryCondition keeps a Repository an indexer actually
// materialized: it has a name, and it was stamped by the canonical projector
// or contains at least one File. Unindexed stubs (relationship placeholders)
// and empty-name rows fail it. It is fixed code, never caller input.
const ecosystemIndexedRepositoryCondition = "(coalesce(r.name, '') <> '' AND " +
	"(coalesce(r.evidence_source, '') = 'projector/canonical' OR EXISTS { (r)-[:REPO_CONTAINS]->(:File) }))"

// ecosystemOrgCondition matches r to the org parameter. A slug with an
// owner must start with "org/", which rejects both the acme-labs prefix
// collision and an other/acme repository-name collision. The remote URL is
// only a fallback for a slugless repository and needs the org as a whole
// path segment ("/org/" for HTTPS, ":org/" for SSH). The disjunction is
// parenthesized so it can never escape the AND-joined grant predicate.
const ecosystemOrgCondition = "(toLower(coalesce(r.repo_slug, '')) STARTS WITH $org_prefix OR " +
	"(NOT (coalesce(r.repo_slug, '') CONTAINS '/') AND " +
	"(toLower(coalesce(r.remote_url, '')) CONTAINS $org_slash OR toLower(coalesce(r.remote_url, '')) CONTAINS $org_colon)))"

// ecosystemRepoFilter narrows the repository set. The zero value is the
// default read: org unset, stubs and empty names excluded.
type ecosystemRepoFilter struct {
	org          string // trimmed, lowercased; empty means unfiltered
	includeStubs bool
}

// ecosystemEdgeFilter narrows edges only. It never changes which
// repositories are selected, so a connected-scope repository can appear
// with zero edges. Both lists are normalized, deduplicated, and sorted.
type ecosystemEdgeFilter struct {
	verbs        []string
	excludeTools []string
}

// parseEcosystemRepoFilter validates the org and include_stubs parameters.
// org rejects the delimiters an owner segment can never contain.
func parseEcosystemRepoFilter(rawOrg, rawIncludeStubs string) (ecosystemRepoFilter, error) {
	includeStubs, err := parseEcosystemBool(rawIncludeStubs, "include_stubs", false)
	if err != nil {
		return ecosystemRepoFilter{}, err
	}
	filter := ecosystemRepoFilter{includeStubs: includeStubs}
	if rawOrg == "" {
		return filter, nil
	}
	org := strings.ToLower(strings.TrimSpace(rawOrg))
	switch {
	case org == "":
		return ecosystemRepoFilter{}, fmt.Errorf("org must not be blank")
	case utf8.RuneCountInString(org) > ecosystemDependencyGraphMaxOrgLength:
		return ecosystemRepoFilter{}, fmt.Errorf("org must be at most %d characters", ecosystemDependencyGraphMaxOrgLength)
	case strings.ContainsAny(org, `/\:`) || strings.IndexFunc(org, unicode.IsControl) >= 0:
		return ecosystemRepoFilter{}, fmt.Errorf("org must be a bare owner name without /, \\, or : delimiters")
	}
	filter.org = org
	return filter, nil
}

// conditions renders the repository predicates for alias r in the order the
// statement binds them: indexed-repository first, then org. The caller
// places them after the grant predicate and before any scope EXISTS, ORDER
// BY, or LIMIT.
func (f ecosystemRepoFilter) conditions() []string {
	var conditions []string
	if !f.includeStubs {
		conditions = append(conditions, ecosystemIndexedRepositoryCondition)
	}
	if f.org != "" {
		conditions = append(conditions, ecosystemOrgCondition)
	}
	return conditions
}

// bind adds the org parameters every repository statement (page, count, and
// match scan) needs to the bound parameter map.
func (f ecosystemRepoFilter) bind(params map[string]any) map[string]any {
	if f.org != "" {
		params["org_prefix"] = f.org + "/"
		params["org_slash"] = "/" + f.org + "/"
		params["org_colon"] = ":" + f.org + "/"
	}
	return params
}

// ecosystemSupportedVerbs is every verb an edge row can carry: the direct
// relationship set plus Crossplane SATISFIED_BY. It derives from the verb
// literal the direct statement matches, so the two cannot drift.
var ecosystemSupportedVerbs = func() map[string]struct{} {
	verbs := map[string]struct{}{ecosystemSatisfiedByVerb: {}}
	for _, verb := range strings.Split(ecosystemDependencyGraphVerbs, "|") {
		verbs[verb] = struct{}{}
	}
	return verbs
}()

// parseEcosystemEdgeFilter validates the comma-separated verbs and
// exclude_tools lists: every item is trimmed, normalized, and checked
// against its closed vocabulary, and an empty or unknown item is a 400.
func parseEcosystemEdgeFilter(rawVerbs, rawTools string) (ecosystemEdgeFilter, error) {
	verbs, err := parseEcosystemFilterList("verbs", rawVerbs, strings.ToUpper, func(verb string) bool {
		_, ok := ecosystemSupportedVerbs[verb]
		return ok
	})
	if err != nil {
		return ecosystemEdgeFilter{}, err
	}
	tools, err := parseEcosystemFilterList("exclude_tools", rawTools, strings.ToLower, sourcetool.IsValid)
	if err != nil {
		return ecosystemEdgeFilter{}, err
	}
	return ecosystemEdgeFilter{verbs: verbs, excludeTools: tools}, nil
}

func parseEcosystemFilterList(
	name, raw string, normalize func(string) string, valid func(string) bool,
) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	if len(parts) > ecosystemDependencyGraphMaxFilterItems {
		return nil, fmt.Errorf("%s supports at most %d items", name, ecosystemDependencyGraphMaxFilterItems)
	}
	seen := make(map[string]struct{}, len(parts))
	items := make([]string, 0, len(parts))
	for _, part := range parts {
		item := normalize(strings.TrimSpace(part))
		if item == "" {
			return nil, fmt.Errorf("%s items must not be empty", name)
		}
		if !valid(item) {
			return nil, fmt.Errorf("unsupported %s item %q", name, item)
		}
		if _, dup := seen[item]; dup {
			continue
		}
		seen[item] = struct{}{}
		items = append(items, item)
	}
	sort.Strings(items)
	return items, nil
}

// directVerbs is the requested verb list without SATISFIED_BY, which has
// its own statement.
func (f ecosystemEdgeFilter) directVerbs() []string {
	direct := make([]string, 0, len(f.verbs))
	for _, verb := range f.verbs {
		if verb != ecosystemSatisfiedByVerb {
			direct = append(direct, verb)
		}
	}
	return direct
}

// wantsDirect reports whether the direct-edge statement can return anything.
func (f ecosystemEdgeFilter) wantsDirect() bool {
	return len(f.verbs) == 0 || len(f.directVerbs()) > 0
}

// wantsSatisfiedBy reports whether the SATISFIED_BY statement can return
// anything.
func (f ecosystemEdgeFilter) wantsSatisfiedBy() bool {
	if len(f.verbs) == 0 {
		return true
	}
	for _, verb := range f.verbs {
		if verb == ecosystemSatisfiedByVerb {
			return true
		}
	}
	return false
}

// directConditions renders the optional trailing predicates of the
// direct-edge statement.
func (f ecosystemEdgeFilter) directConditions() string {
	var out string
	if len(f.verbs) > 0 {
		out += " AND type(rel) IN $allowed_verbs"
	}
	if len(f.excludeTools) > 0 {
		out += " AND NOT (coalesce(rel.source_tool, '') IN $exclude_tools)"
	}
	return out
}

// satisfiedByConditions renders the optional trailing predicate of the
// SATISFIED_BY statement; an unstamped edge reports crossplane, so the
// exclusion must use the same fallback the projection does.
func (f ecosystemEdgeFilter) satisfiedByConditions() string {
	if len(f.excludeTools) == 0 {
		return ""
	}
	return " AND NOT (coalesce(rel.source_tool, 'crossplane') IN $exclude_tools)"
}

// bind adds the edge filter parameters one edge statement needs. direct
// selects the direct-edge statement, which also binds the verb list.
func (f ecosystemEdgeFilter) bind(params map[string]any, direct bool) map[string]any {
	if direct && len(f.verbs) > 0 {
		params["allowed_verbs"] = f.directVerbs()
	}
	if len(f.excludeTools) > 0 {
		params["exclude_tools"] = append([]string(nil), f.excludeTools...)
	}
	return params
}

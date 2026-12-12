// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package working

import (
	"sort"

	"github.com/eshu-hq/eshu/go/internal/environment"
)

// Section caps. They size the common case to fit the byte budget; fitBudget
// trims further when long names or hostile strings would not fit.
const (
	gitOpsCap               = 8
	platformCap             = 6
	ciCap                   = 5
	packageCap              = 6
	environmentCap          = 10
	reverseSampleCap        = 5
	maxEvidenceTypesPerItem = 3
)

// itemAccumulator collects one related repository's edges within a section.
type itemAccumulator struct {
	id, name           string
	outgoing, incoming bool
	types              map[string]struct{}
	evidence           map[string]struct{}
}

// relationshipSections holds the three edge-derived sections plus the count
// of edges no section claims.
type relationshipSections struct {
	gitOps, ci, pkg Section
	otherEdges      int
	gitOpsTargets   int
}

// buildRelationshipSections classifies every scanned edge and folds the
// related repositories into capped sections. preferIncoming is the direction
// a section is named for: GitOps controllers are the repositories that deploy
// the anchor, so incoming edges rank first there; every other section lists
// what the anchor depends on, so outgoing edges rank first.
func buildRelationshipSections(facts graphFacts) relationshipSections {
	accs := map[sectionKind]map[string]*itemAccumulator{
		sectionGitOps:  {},
		sectionCI:      {},
		sectionPackage: {},
	}
	out := relationshipSections{}
	add := func(repos []relatedRepo, outgoing bool) {
		for _, repo := range repos {
			for _, edge := range repo.edges {
				kind := classifyEdge(edge)
				if kind == sectionOther {
					out.otherEdges++
					continue
				}
				acc, ok := accs[kind][repo.id]
				if !ok {
					acc = &itemAccumulator{id: repo.id, name: repo.name, types: map[string]struct{}{}, evidence: map[string]struct{}{}}
					accs[kind][repo.id] = acc
				}
				acc.outgoing = acc.outgoing || outgoing
				acc.incoming = acc.incoming || !outgoing
				acc.types[edge.relType] = struct{}{}
				if edge.evidenceType != "" {
					acc.evidence[edge.evidenceType] = struct{}{}
				}
			}
		}
	}
	add(facts.outgoing, true)
	add(facts.incoming, false)
	exact := !facts.scanTruncated
	out.gitOps = finishSection(accs[sectionGitOps], gitOpsCap, true, exact)
	out.ci = finishSection(accs[sectionCI], ciCap, false, exact)
	out.pkg = finishSection(accs[sectionPackage], packageCap, false, exact)
	for _, acc := range accs[sectionGitOps] {
		if acc.outgoing {
			out.gitOpsTargets++
		}
	}
	return out
}

// directionRank orders items so the section's named direction comes first;
// items with edges both ways always lead.
func directionRank(direction string, preferIncoming bool) int {
	switch {
	case direction == DirectionBoth:
		return 0
	case (direction == DirectionIncoming) == preferIncoming:
		return 1
	default:
		return 2
	}
}

func finishSection(accs map[string]*itemAccumulator, limit int, preferIncoming, exact bool) Section {
	items := make([]Item, 0, len(accs))
	for _, acc := range accs {
		items = append(items, Item{
			ID:                acc.id,
			Name:              acc.name,
			Direction:         directionOf(acc.outgoing, acc.incoming),
			RelationshipTypes: sortedKeys(acc.types, 0),
			EvidenceTypes:     sortedKeys(acc.evidence, maxEvidenceTypesPerItem),
		})
	}
	sort.Slice(items, func(i, j int) bool {
		ri, rj := directionRank(items[i].Direction, preferIncoming), directionRank(items[j].Direction, preferIncoming)
		if ri != rj {
			return ri < rj
		}
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].ID < items[j].ID
	})
	return capSection(items, limit, exact)
}

func capSection(items []Item, limit int, exact bool) Section {
	section := Section{Total: len(items), TotalExact: exact, Cap: limit, Items: items}
	if len(items) > limit {
		section.Items = items[:limit]
		section.Truncated = true
	}
	return section
}

func sortedKeys(set map[string]struct{}, limit int) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if limit > 0 && len(keys) > limit {
		keys = keys[:limit]
	}
	return keys
}

// buildPlatformSection lists providers (repositories whose XRDs satisfy the
// anchor's claims) before consumers (repositories whose claims the anchor's
// XRDs satisfy). Total counts (repository, role) links; the reads already
// return each role ordered by name and id.
func buildPlatformSection(facts graphFacts) Section {
	items := make([]Item, 0, len(facts.providers)+len(facts.consumers))
	for _, link := range facts.providers {
		items = append(items, platformItem(link, DirectionOutgoing, RoleProvider))
	}
	for _, link := range facts.consumers {
		items = append(items, platformItem(link, DirectionIncoming, RoleConsumer))
	}
	return capSection(items, platformCap, !facts.platformTruncated)
}

func platformItem(link platformLink, direction, role string) Item {
	return Item{
		ID:                link.id,
		Name:              link.name,
		Direction:         direction,
		Role:              role,
		RelationshipTypes: []string{"SATISFIED_BY"},
		XRDCount:          link.xrdCount,
		ClaimCount:        link.claimCount,
	}
}

// buildEnvironments merges the three environment sources by canonical name
// (environment.Canonical) and applies the optional filter. Counts from alias
// spellings of one environment are summed, so a workload with instances under
// both "production" and "prod" counts twice. It returns the section and the
// unfiltered environment count for the risk signals.
func buildEnvironments(rows []envCounts, filter string, truncated bool) (EnvironmentSection, int) {
	merged := map[string]*Environment{}
	for _, row := range rows {
		name := environment.Canonical(row.name)
		if name == "" {
			continue
		}
		env, ok := merged[name]
		if !ok {
			env = &Environment{Name: name}
			merged[name] = env
		}
		env.WorkloadCount += row.workloadCount
		env.InstanceCount += row.instanceCount
		env.EvidenceCount += row.evidenceCount
	}
	all := len(merged)
	names := make([]string, 0, len(merged))
	for name := range merged {
		if filter == "" || name == filter {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	section := EnvironmentSection{Total: len(names), Cap: environmentCap, Truncated: truncated, Items: make([]Environment, 0, len(names))}
	for _, name := range names {
		section.Items = append(section.Items, *merged[name])
	}
	if len(section.Items) > environmentCap {
		section.Items = section.Items[:environmentCap]
		section.Truncated = true
	}
	return section, all
}

// reverseSample returns up to reverseSampleCap incoming related repositories,
// in the name order the incoming scan returns.
func reverseSample(incoming []relatedRepo) []RepoHandle {
	sample := make([]RepoHandle, 0, reverseSampleCap)
	for _, repo := range incoming {
		if len(sample) == reverseSampleCap {
			break
		}
		sample = append(sample, RepoHandle{ID: repo.id, Name: repo.name})
	}
	return sample
}

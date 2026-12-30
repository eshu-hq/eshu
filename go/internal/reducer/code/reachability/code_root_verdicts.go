// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachability

import (
	"sort"
	"strings"
	"time"

	rubycontroller "github.com/eshu-hq/eshu/go/internal/reducer/code/reachability/ruby"
)

// BuildCodeRootVerdicts computes per-root-method Rails controller verdicts from
// the repo-wide Ruby class ancestry. It returns the verdict rows to persist
// (both confirmed and downgraded, for provenance), the set of downgraded root
// method entity IDs the runner removes from the BFS root set, and stats.
//
// The decision is the shared rubycontroller.Decide — identical to the parser's
// same-file walk but backed by the repo-wide multimap registry. A downgrade is
// returned only on positive evidence; every inconclusive outcome keeps and, for
// missing class_context, writes no row at all. This is what makes it
// structurally impossible for the feature to newly flag anything dead except via
// an active-generation downgraded row.
func BuildCodeRootVerdicts(input CodeReachabilityProjectionInput) ([]CodeRootVerdictRow, map[string]struct{}, CodeRootVerdictStats) {
	registry := newRubyRepoWideControllerRegistry(input.RubyClasses)
	// #5494 P1 fix (PR #5742 codex review): built once per repo, not per root,
	// so an action defined on a base controller can be checked against every
	// genuine routing subclass that inherits it (see rubyRoutingDescendantNames).
	subclassIndex := newRubySubclassIndex(input.RubyClasses, registry)
	observedAt, updatedAt := codeRootVerdictTimestamps(input)

	rows := make([]CodeRootVerdictRow, 0, len(input.Roots))
	downgraded := make(map[string]struct{})
	stats := CodeRootVerdictStats{}
	seen := make(map[string]struct{}, len(input.Roots))

	for _, root := range input.Roots {
		if !codeRootKindsContain(root.RootKinds, CodeRootKindRubyRailsControllerAction) {
			continue
		}
		entityID := strings.TrimSpace(root.EntityID)
		if entityID == "" {
			continue
		}
		if _, dup := seen[entityID]; dup {
			continue
		}
		seen[entityID] = struct{}{}

		classContext := strings.TrimSpace(root.ClassContext)
		if classContext == "" {
			// No bridge from method to class: prove nothing, write no row, keep.
			stats.InconclusiveMissingContext++
			continue
		}

		decision := rubycontroller.Decide(classContext, registry)
		verdict := CodeRootVerdictConfirmed
		reason := decision.Reason
		terminal := decision.Terminal
		routeEvidence := ""
		if decision.Keep {
			// #5494: ancestry alone confirms this is a genuine Rails controller
			// action, but "routable" is not "routed" -- join against repo-wide
			// route facts before granting the final Confirmed verdict.
			//
			// #5494 P1 fix (PR #5742 codex review): decision.Chain[0] is the
			// qualified class identity the entry hop resolved classContext to
			// (aggregateClassWalks appends the winning candidate's classKey as
			// the first chain element before any onward hop), so it names the
			// EXACT class the action is defined on -- the correct starting point
			// for finding every genuine subclass that might route it instead.
			var routingDescendants []string
			if len(decision.Chain) > 0 {
				routingDescendants = rubyRoutingDescendantNames(decision.Chain[0], subclassIndex)
			}
			routeOutcome := evaluateRouteLiveness(classContext, root.ActionName, input.RubyRoutes, routingDescendants)
			routeEvidence = routeOutcome.routeEvidence
			switch routeEvidence {
			case RouteEvidenceNoData:
				stats.RouteNoData++
			case RouteEvidenceAmbiguous:
				stats.RouteAmbiguousKept++
			case RouteEvidenceRouted:
				stats.RouteConfirmed++
			}
			if routeOutcome.downgrade {
				verdict = CodeRootVerdictDowngraded
				reason = routeOutcome.reason
				terminal = routeOutcome.terminal
				downgraded[entityID] = struct{}{}
				stats.Downgraded++
				stats.RouteDowngraded++
			} else {
				stats.Confirmed++
				if decision.Reason == rubycontroller.ReasonSuffixOnlyAmbiguous {
					stats.SuffixAmbiguousKept++
				}
			}
		} else {
			verdict = CodeRootVerdictDowngraded
			downgraded[entityID] = struct{}{}
			stats.Downgraded++
		}

		rows = append(rows, CodeRootVerdictRow{
			ScopeID:      strings.TrimSpace(input.ScopeID),
			GenerationID: strings.TrimSpace(input.GenerationID),
			RepositoryID: strings.TrimSpace(input.RepositoryID),
			EntityID:     entityID,
			RootKind:     CodeRootKindRubyRailsControllerAction,
			Verdict:      verdict,
			Basis: CodeRootVerdictBasis{
				Chain:         append([]string(nil), decision.Chain...),
				Terminal:      terminal,
				Reason:        reason,
				RouteEvidence: routeEvidence,
			},
			ObservedAt: observedAt,
			UpdatedAt:  updatedAt,
		})
	}

	sort.Slice(rows, func(i, j int) bool { return rows[i].EntityID < rows[j].EntityID })
	return rows, downgraded, stats
}

// removeDowngradedRailsControllerRoots strips the ruby.rails_controller_action
// kind from any root whose entity ID is in downgraded, and drops the root
// entirely when that was its only kind. This keeps the materialized reachability
// rows consistent with the dead-code query: a downgraded controller action is
// no longer a BFS root (so descendants it uniquely reached become unreachable),
// yet a method that is also a root for another reason (e.g. a Rails callback)
// stays a root — exactly the query's per-kind skip semantics.
func removeDowngradedRailsControllerRoots(roots []CodeReachabilityRoot, downgraded map[string]struct{}) []CodeReachabilityRoot {
	if len(downgraded) == 0 {
		return roots
	}
	out := make([]CodeReachabilityRoot, 0, len(roots))
	for _, root := range roots {
		if _, isDown := downgraded[strings.TrimSpace(root.EntityID)]; !isDown {
			out = append(out, root)
			continue
		}
		remaining := make([]string, 0, len(root.RootKinds))
		for _, kind := range root.RootKinds {
			if kind == CodeRootKindRubyRailsControllerAction {
				continue
			}
			remaining = append(remaining, kind)
		}
		if len(remaining) == 0 {
			continue
		}
		root.RootKinds = remaining
		out = append(out, root)
	}
	return out
}

func codeRootVerdictTimestamps(input CodeReachabilityProjectionInput) (observedAt, updatedAt time.Time) {
	now := time.Now().UTC()
	observedAt = input.ObservedAt
	if observedAt.IsZero() {
		observedAt = now
	}
	updatedAt = input.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = observedAt
	}
	return observedAt, updatedAt
}

func codeRootKindsContain(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// rubyRepoWideControllerRegistry is the repo-wide, qualified-name-keyed
// rubycontroller.Registry (#5376 F3). A base or class reference is resolved by
// SEGMENT-ALIGNED SUFFIX MATCH over qualified names: "Admin::Base" matches
// "Admin::Base" and "Shop::Admin::Base" but never "Reporting::Base"; a simple
// ref "Base" matches any qualified name ending in the "Base" segment (the k=1
// generalization of the old simple-name multimap). All matched classes' bases
// are unioned so the shared decision walk evaluates every conflicting ancestry
// path (any-path-keeps). namesByLastSegment indexes qualified names by their
// last segment so resolution is O(candidates), not O(all classes).
type rubyRepoWideControllerRegistry struct {
	basesByQualified   map[string]map[string]struct{}
	namesByLastSegment map[string][]string
}

func newRubyRepoWideControllerRegistry(classes []RubyClassEntity) rubyRepoWideControllerRegistry {
	reg := rubyRepoWideControllerRegistry{
		basesByQualified:   make(map[string]map[string]struct{}, len(classes)),
		namesByLastSegment: make(map[string][]string, len(classes)),
	}
	for _, class := range classes {
		qualified := rubyRegistryQualifiedName(class)
		if qualified == "" {
			continue
		}
		if _, seen := reg.basesByQualified[qualified]; !seen {
			reg.basesByQualified[qualified] = make(map[string]struct{})
			last := rubyLastSegment(qualified)
			reg.namesByLastSegment[last] = append(reg.namesByLastSegment[last], qualified)
		}
		for _, base := range class.QualifiedBases {
			base = strings.TrimSpace(base)
			if base == "" {
				continue
			}
			reg.basesByQualified[qualified][base] = struct{}{}
		}
	}
	return reg
}

// rubyRegistryQualifiedName returns the class's qualified name, falling back to
// its simple name for pre-upgrade rows with no qualified_name (lag-safety: a
// stale simple-only registry degrades to simple-key resolution + the F1 floor,
// so it cannot produce a false positive).
func rubyRegistryQualifiedName(class RubyClassEntity) string {
	if qualified := strings.TrimSpace(class.QualifiedName); qualified != "" {
		return strings.TrimPrefix(qualified, "::")
	}
	return strings.TrimSpace(class.Name)
}

// ExactMatches returns the qualified name equal to ref (offset-0). Since
// qualified names are the registry keys, there is at most one.
func (r rubyRepoWideControllerRegistry) ExactMatches(ref string) []string {
	ref = strings.TrimPrefix(strings.TrimSpace(ref), "::")
	if ref == "" {
		return nil
	}
	if _, ok := r.basesByQualified[ref]; ok {
		return []string{ref}
	}
	return nil
}

// SuffixMatches returns qualified names for which ref is a STRICT (offset>0)
// trailing-segment suffix: "Api::Base" matches "Internal::Api::Base" but never
// the exact "Api::Base" (that is an ExactMatch) and never "Reporting::Base".
func (r rubyRepoWideControllerRegistry) SuffixMatches(ref string) []string {
	ref = strings.TrimPrefix(strings.TrimSpace(ref), "::")
	if ref == "" {
		return nil
	}
	refSegments := strings.Split(ref, "::")
	candidates := r.namesByLastSegment[refSegments[len(refSegments)-1]]
	matched := make([]string, 0, len(candidates))
	for _, qualified := range candidates {
		if rubyQualifiedNameHasStrictSuffix(qualified, refSegments) {
			matched = append(matched, qualified)
		}
	}
	sort.Strings(matched)
	return matched
}

// EntryMatches returns candidate defining classes for a method's simple
// class_context by last-segment multimap (offset>=0). Used only for the entry
// hop, where the true referent is in-corpus by construction.
func (r rubyRepoWideControllerRegistry) EntryMatches(ctx string) []string {
	ctx = strings.TrimPrefix(strings.TrimSpace(ctx), "::")
	if ctx == "" {
		return nil
	}
	refSegments := strings.Split(ctx, "::")
	candidates := r.namesByLastSegment[refSegments[len(refSegments)-1]]
	matched := make([]string, 0, len(candidates))
	for _, qualified := range candidates {
		if rubyQualifiedNameHasSuffix(qualified, refSegments) {
			matched = append(matched, qualified)
		}
	}
	sort.Strings(matched)
	return matched
}

// DeclaredBasesOf returns the unioned declared bases for the EXACT qualified
// name classKey (no re-matching).
func (r rubyRepoWideControllerRegistry) DeclaredBasesOf(classKey string) ([]string, bool) {
	set, ok := r.basesByQualified[classKey]
	if !ok || len(set) == 0 {
		return nil, false
	}
	out := make([]string, 0, len(set))
	for base := range set {
		out = append(out, base)
	}
	sort.Strings(out)
	return out, true
}

// rubyQualifiedNameHasSuffix reports whether qualified's trailing segments equal
// refSegments (offset>=0): "Shop::Admin::Base" and "Admin::Base" both match
// ["Admin","Base"]; "Reporting::Base" does not.
func rubyQualifiedNameHasSuffix(qualified string, refSegments []string) bool {
	qnSegments := strings.Split(qualified, "::")
	if len(qnSegments) < len(refSegments) {
		return false
	}
	return rubySegmentsEqualTail(qnSegments, refSegments)
}

// rubyQualifiedNameHasStrictSuffix is rubyQualifiedNameHasSuffix but requires a
// PROPER suffix (offset>0): the qualified name must have MORE segments than the
// ref, so an exact match is excluded.
func rubyQualifiedNameHasStrictSuffix(qualified string, refSegments []string) bool {
	qnSegments := strings.Split(qualified, "::")
	if len(qnSegments) <= len(refSegments) {
		return false
	}
	return rubySegmentsEqualTail(qnSegments, refSegments)
}

func rubySegmentsEqualTail(qnSegments, refSegments []string) bool {
	offset := len(qnSegments) - len(refSegments)
	for i := range refSegments {
		if qnSegments[offset+i] != refSegments[i] {
			return false
		}
	}
	return true
}

func rubyLastSegment(qualified string) string {
	segments := strings.Split(qualified, "::")
	return segments[len(segments)-1]
}

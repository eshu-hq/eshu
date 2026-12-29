// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intel

import "time"

const (
	// CodeRootKindRubyRailsControllerAction is the only dead-code root kind the
	// #5376 verdict builder evaluates today. The code_root_verdicts table is
	// deliberately kind-generic so other guess-based framework roots can be
	// added later.
	CodeRootKindRubyRailsControllerAction = "ruby.rails_controller_action"

	// CodeRootVerdictConfirmed marks a root the repo-wide decision still
	// considers a genuine framework root. Stored for provenance only; the query
	// never acts on it. The literal matches VerdictConfirmed in
	// reducer/codeintel/ruby/controller.go, the package both the reducer
	// (writer) and the dead-code query (reader) import, so the writer, the
	// reader, and this contract copy cannot drift apart silently.
	CodeRootVerdictConfirmed = "confirmed"
	// CodeRootVerdictDowngraded marks a root the repo-wide decision positively
	// resolved onward to a non-controller reject branch. The query acts ONLY on
	// downgraded rows; absence means "the reducer proved nothing" and the root
	// is kept (lag-safety keystone). The literal matches VerdictDowngraded in
	// reducer/codeintel/ruby/controller.go for the same anti-drift reason as
	// CodeRootVerdictConfirmed above.
	CodeRootVerdictDowngraded = "downgraded"
)

// RubyClassEntity is one Ruby class definition's ancestry, loaded per
// repository from content_entities. Reopened or namespace-colliding classes
// appear as multiple entries with the same QualifiedName; the verdict builder
// unions their QualifiedBases.
type RubyClassEntity struct {
	// Name is the class's simple (last-segment) name, matching the class_context
	// stamped on method entities.
	Name string
	// QualifiedName is the class's namespace-qualified name (e.g. "Admin::Base",
	// #5376 F3). It is the registry key: a base reference is resolved by
	// segment-aligned suffix match over qualified names, so "Admin::Base"
	// resolves to this class and never to a same-last-segment impostor like
	// "Reporting::Base". Empty for pre-upgrade rows; the registry falls back to
	// Name (simple-key behavior) so stale data degrades safely under the F1
	// floor rather than producing a false positive.
	QualifiedName string
	// QualifiedBases holds the declared, possibly module-qualified superclass
	// names (e.g. "ActionController::Base"). Empty for a class with no declared
	// superclass.
	QualifiedBases []string
}

// CodeRootVerdictBasis is the JSONB provenance for one verdict row.
type CodeRootVerdictBasis struct {
	// Chain is the class/base names the decisive superclass path walked.
	Chain []string `json:"chain"`
	// Terminal names the event that ended the decisive path, e.g.
	// "accepted:ActionController::Base" or "unresolved_base:ApplicationRecord".
	Terminal string `json:"terminal"`
	// Reason is one of the reason classifications, or
	// ReasonRouteUnreachable for a #5494 route-based downgrade.
	Reason string `json:"reason"`
	// RouteEvidence is the #5494 route-liveness outcome for an ancestry-CONFIRMED
	// root (one of the RouteEvidence* constants), or empty when the root was
	// downgraded by ancestry alone (route liveness is never evaluated for a
	// root ancestry already downgraded -- it is already dead).
	RouteEvidence string `json:"route_evidence,omitempty"`
}

// CodeRootVerdictRow is one reducer-materialized code_root_verdicts fact. It is
// keyed on the root METHOD entity, not the class.
type CodeRootVerdictRow struct {
	ScopeID      string
	GenerationID string
	RepositoryID string
	EntityID     string
	RootKind     string
	Verdict      string
	Basis        CodeRootVerdictBasis
	ObservedAt   time.Time
	UpdatedAt    time.Time
}

// CodeRootVerdictStats reports verdict-builder outcomes for operator telemetry.
type CodeRootVerdictStats struct {
	// Confirmed counts roots the repo-wide decision kept.
	Confirmed int
	// Downgraded counts roots positively resolved onward to a reject branch.
	Downgraded int
	// InconclusiveMissingContext counts rails_controller_action roots with no
	// class_context; they write no row and are therefore kept (lag-safety).
	InconclusiveMissingContext int
	// SuffixAmbiguousKept counts confirmed roots kept specifically because a base
	// ref resolved ONLY by a proper (offset>0) segment suffix (or a conventional
	// ambiguous simple name) — the #5376 P0 rev-2 keep-biased outcome. An
	// operator watching this rise knows how many controllers are being held live
	// by the suffix-ambiguity floor rather than a positive confirm.
	SuffixAmbiguousKept int
	// RouteDowngraded counts ancestry-confirmed roots the #5494 route-liveness
	// check additionally downgraded (ReasonRouteUnreachable). Included in
	// Downgraded.
	RouteDowngraded int
	// RouteConfirmed counts ancestry-confirmed roots #5494 positively matched
	// to an exact route_entries handler.
	RouteConfirmed int
	// RouteAmbiguousKept counts ancestry-confirmed roots kept because the repo
	// has at least one detected dynamic/unresolved Rails route registration
	// (RubyRailsRouteFacts.HasUnmodeledRoutes) -- the exact route surface
	// cannot be proven complete, so route liveness is not evaluated.
	RouteAmbiguousKept int
	// RouteNoData counts ancestry-confirmed roots for which no Rails route
	// evidence was observed for the repo at all (routes.rb missing/unparsed,
	// or a non-Rails repo). An operator watching this alongside RouteConfirmed
	// and RouteDowngraded can see how much of the corpus the #5494 signal
	// actually covers.
	RouteNoData int
}

const (
	// ReasonRouteUnreachable marks a #5494 downgrade: the root's ancestry is a
	// genuine, confirmed Rails controller (rubycontroller.Decide kept it), the
	// repo's Rails route facts contain no matching handler for this action, and
	// the repo has zero detected unmodeled/unresolved route registrations
	// anywhere (RubyRailsRouteFacts.HasUnmodeledRoutes is false) -- every route
	// registration the parser observed in every routes.draw block resolved
	// into an exact entry. This is the ONLY route-based downgrade reason;
	// every other route outcome keeps.
	ReasonRouteUnreachable = "route_unreachable"

	// RouteEvidenceNoData is the outcome when the repo shows no observed Rails route evidence at
	// all (no routes.rb was parsed, or it registered zero routes and zero
	// dynamic-route calls). Inconclusive -- the reducer proved nothing about
	// routing, so the action stays exactly as #5376 ancestry left it.
	RouteEvidenceNoData = "no_route_data"
	// RouteEvidenceAmbiguous is the outcome when the repo's routes.rb contains at least one
	// route registration the parser cannot resolve into an exact
	// "controller#action" (a resources/resource DSL macro, or an explicit
	// `to:` target such as a namespaced "admin/posts#show"). The exact
	// route_entries surface for this repo cannot be proven complete, so
	// EVERY controller action in the repo keeps -- the false-negative-safer
	// bias #5494 requires.
	RouteEvidenceAmbiguous = "unmodeled_routes_present"
	// RouteEvidenceRouted is the outcome when an exact route_entries handler matches this action.
	RouteEvidenceRouted = "routed"
	// RouteEvidenceUnrouted is the outcome when the repo's route surface is exact-only (no
	// unmodeled routes anywhere) and proves no route reaches this action --
	// the #5494 positive dead-route signal.
	RouteEvidenceUnrouted = "route_unreachable"
)

// RubyRailsRouteFacts is the repo-wide Rails route-fact snapshot #5494 loads
// alongside RubyClasses so BuildCodeRootVerdicts can join an ancestry-confirmed
// controller action against real route evidence instead of granting every
// structurally-valid action unconditional root status.
type RubyRailsRouteFacts struct {
	// RoutedHandlers is the set of exact "ClassName.action" handler strings
	// this repo's routes.rb registered via a literal, fully-resolved
	// `to: "controller#action"` Rails route -- the same handler shape the
	// Ruby parser's framework_routes.go and the HANDLES_ROUTE materialization
	// pipeline both use (rubyControllerClassName(controller) + "." + action).
	// A root matching one of these has positive route evidence.
	RoutedHandlers map[string]struct{}
	// HasUnmodeledRoutes is true when ANY route registration the parser
	// cannot resolve exactly -- a resources/resource DSL macro, or an
	// explicit `to:` target that did not parse into a clean unqualified
	// controller#action -- was observed anywhere in the repo's routes
	// configuration (parser signal: framework_semantics.rails.has_unmodeled_routes,
	// see internal/parser/ruby/framework_routes.go). Its PRESENCE disables the
	// #5494 downgrade repo-wide: RoutedHandlers cannot be proven complete
	// when it is true.
	HasUnmodeledRoutes bool
	// HasAnyRouteEvidence is true when this repo's routes.rb was observed and
	// parsed successfully: either RoutedHandlers is non-empty or
	// HasUnmodeledRoutes is true. False means no route data was observed for
	// this repo at all (routes.rb missing/unparsed, or a non-Rails repo) --
	// an entirely different, keep-biased outcome from "route data exists and
	// proves this action unrouted".
	HasAnyRouteEvidence bool
}

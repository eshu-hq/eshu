// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"fmt"
	"github.com/eshu-hq/eshu/go/tools/internal/cigates/dorny"
	"github.com/eshu-hq/eshu/go/tools/internal/cigates/globmatch"
)

// Selection describes whether a gate was selected for the current run,
// along with the reason it was selected or skipped.
type Selection struct {
	// Gate is the gate entry.
	Gate Gate
	// Selected is true when the gate should be run in this invocation.
	// A gate with Local==nil is never Selected (it is CI-only).
	Selected bool
	// Reason is a human-readable explanation of the selection decision.
	Reason string
	// Deferred is true when FilterPrePush unselected this gate specifically
	// because it is registered `local.pre_push: deferred` -- distinct from
	// every other reason a gate can be unselected (tier ceiling, category
	// filter, no matching trigger, --blocking-only). A caller uses this to
	// print "DEFER-CI" instead of a generic "SKIP", so a deferral is never
	// silent: it was triggered here, but moved to CI on purpose.
	Deferred bool
}

// Select evaluates each gate in registry order against the provided changed
// paths and the requested tier ceiling. It returns one Selection per gate,
// preserving registry order. The result is a pure function of its inputs.
//
// Selection rules:
//  1. ci-heavy and manual tiers are never selected by a local tier request;
//     they appear as skipped with a tier reason.
//  2. A gate whose tier exceeds the requested tier ceiling is skipped.
//  3. A gate with Local==nil is CI-only; it is never Selected but is reported
//     with its CIOnlyReason.
//  4. A gate is selected when at least one of its Triggers matches at least
//     one of the changed paths.
func (r *Registry) Select(changed []string, tier Tier) []Selection {
	sels := make([]Selection, 0, len(r.Gates))
	for _, g := range r.Gates {
		sels = append(sels, selectGate(g, changed, tier))
	}
	return sels
}

func selectGate(g Gate, changed []string, requestedTier Tier) Selection {
	// ci-heavy and manual are never run locally regardless of the requested tier.
	if g.Tier == TierCIHeavy || g.Tier == TierManual {
		return Selection{
			Gate:     g,
			Selected: false,
			Reason:   fmt.Sprintf("tier %s is CI/manual-only — skipped in local lane", g.Tier),
		}
	}

	// The gate's tier must be at most the requested tier.
	if !TierAtMost(g.Tier, requestedTier) {
		return Selection{
			Gate:     g,
			Selected: false,
			Reason:   fmt.Sprintf("tier %s exceeds requested ceiling %s", g.Tier, requestedTier),
		}
	}

	// CI-only gates are never selected but are always reported.
	if g.Local == nil {
		return Selection{
			Gate:     g,
			Selected: false,
			Reason:   fmt.Sprintf("CI-only: %s", g.CIOnlyReason),
		}
	}

	// A docs-only change never runs code-gated lanes, so the local lane skips
	// them too and stays consistent with what the PR aggregate will await.
	if dorny.DocsSetSkipsGate(g.CI.Workflow, g.CI.Job, changed) {
		return Selection{
			Gate:     g,
			Selected: false,
			Reason:   fmt.Sprintf("CI job %q never runs for docs-only changes — skipped in local lane", g.CI.Job),
		}
	}

	// A shell-only or JSON/config-only change cannot affect Go compilation,
	// so the local lane skips the Go compile lanes while every
	// proven-consumer lane keeps running. RequiredGates is untouched: CI's
	// `code` filter still runs these jobs, so narrowing merge enforcement
	// awaits the CI-side change (#9315 followup).
	if changeClassSkipsGoLane(g, changed) {
		return Selection{
			Gate:     g,
			Selected: false,
			Reason: fmt.Sprintf("%s change cannot affect Go compilation — gate %q skipped in local lane",
				changeClassName(changed), g.ID),
		}
	}

	// Check triggers against changed paths. A docs-set path only selects
	// through a trigger that can match docs-set paths alone, so nested
	// markdown and scoped JSON no longer pull in code gates (#9200).
	for _, trigger := range g.Triggers {
		for _, path := range changed {
			if dorny.TriggerMatchesChangedPath(trigger, path) {
				return Selection{
					Gate:     g,
					Selected: true,
					Reason:   fmt.Sprintf("matched trigger %q on path %q", trigger, path),
				}
			}
		}
	}

	return Selection{
		Gate:     g,
		Selected: false,
		Reason:   "no trigger matched changed paths",
	}
}

// UncoveredPaths returns the subset of changed paths that no locally-runnable
// gate in the requested categories (at tier <= the ceiling) covers via a
// trigger. It is the registry-derived complement of the category lanes: callers
// such as `make pre-pr`'s scoped race lane use it to race exactly the changed
// packages that no race-category gate already runs, so no package is raced
// twice and none is silently skipped. A gate with Local==nil (CI-only) does NOT
// count as covering — its path must still be exercised locally if no runnable
// gate also covers it.
func (r *Registry) UncoveredPaths(changed []string, categories []Category, tier Tier) []string {
	want := make(map[Category]struct{}, len(categories))
	for _, c := range categories {
		want[c] = struct{}{}
	}
	var uncovered []string
	for _, p := range changed {
		if !r.pathCovered(p, want, tier) {
			uncovered = append(uncovered, p)
		}
	}
	return uncovered
}

// pathCovered reports whether some locally-runnable gate in the requested
// categories (tier <= ceiling) has a trigger matching p.
func (r *Registry) pathCovered(p string, want map[Category]struct{}, tier Tier) bool {
	for _, g := range r.Gates {
		if g.Local == nil {
			continue
		}
		if _, ok := want[g.Category]; !ok {
			continue
		}
		if !TierAtMost(g.Tier, tier) {
			continue
		}
		for _, trig := range g.Triggers {
			if globmatch.Match(trig, p) {
				return true
			}
		}
	}
	return false
}

// FilterByCategory marks any currently-selected gate whose category is not in
// the requested set as not-selected, with an explanatory reason. The selection
// list is preserved (and its order) so skipped gates are still reported. An
// empty categories slice is a no-op (no category filtering). This lets a caller
// such as `make pre-pr` run only, say, the exactness and telemetry gates while
// the same selection pass still shows what the other categories would have run.
func FilterByCategory(sels []Selection, categories []Category) []Selection {
	if len(categories) == 0 {
		return sels
	}
	want := make(map[Category]struct{}, len(categories))
	for _, c := range categories {
		want[c] = struct{}{}
	}
	out := make([]Selection, len(sels))
	for i, s := range sels {
		if s.Selected {
			if _, ok := want[s.Gate.Category]; !ok {
				s.Selected = false
				s.Reason = fmt.Sprintf("category %s not in requested set", s.Gate.Category)
			}
		}
		out[i] = s
	}
	return out
}

// prePushBlockingDeferReason is the default reason for a triggered blocking
// gate deferred out of the pre-push floor. Every blocking gate is guaranteed
// a ci.workflow/ci.job destination -- ValidateRequiredStatusChecks rejects a
// blocking gate without one, and RequiredGates errors if one matches changed
// paths without reaching a required status context -- so "blocks merge in
// CI" is true for every gate this reason is printed for.
const prePushBlockingDeferReason = "not in the pre-push floor; still runs in make pre-pr and blocks merge in CI"

// prePushAdvisoryDeferReason is the default reason for a triggered
// advisory (blocking:false) gate deferred out of the pre-push floor that
// still has a CI destination: it runs in CI, but a failure there does not
// block merge.
const prePushAdvisoryDeferReason = "not in the pre-push floor; still runs in make pre-pr; advisory in CI, not merge-blocking"

// prePushLocalOnlyDeferReason is the default reason for a triggered gate
// deferred out of the pre-push floor that has no CI workflow at all (both
// ci.workflow and ci.job empty). Nothing in CI ever runs it, so it must not
// claim CI coverage: make pre-pr is its only remaining enforcement.
const prePushLocalOnlyDeferReason = "not in the pre-push floor; no CI workflow -- local-only, run it via make pre-pr"

// defaultPrePushDeferReason picks the truthful default reason for a gate
// deferred out of the pre-push floor with no gate-specific pre_push_reason,
// based on the gate's own Blocking and CI fields rather than assuming every
// deferred gate blocks merge in CI (false for advisory gates and for gates
// with no CI workflow at all, e.g. docs-contradiction).
func defaultPrePushDeferReason(g Gate) string {
	switch {
	case g.Blocking:
		return prePushBlockingDeferReason
	case g.CI.Workflow == "" && g.CI.Job == "":
		return prePushLocalOnlyDeferReason
	default:
		return prePushAdvisoryDeferReason
	}
}

// FilterPrePush applies the `ci-gates run --pre-push` lane used by
// scripts/dev/pre-push.sh. The floor is an allowlist: a selected gate keeps
// running only when its registry entry declares `local.pre_push: floor`.
// Every other selected gate is unselected with Deferred=true and a reason
// (its own pre_push_reason, or defaultPrePushDeferReason's per-gate default),
// so the caller prints
// DEFER-CI instead of skipping silently. The allowlist exists because a
// denylist of slow gates still ran for more than 15 minutes on a one-line Go
// change: most registry gates trigger on go/**.
//
// A gate that was already unselected for another reason (tier, category, no
// matching trigger) is left unchanged. --blocking-only is applied later by the
// executor, which reports a deferred advisory gate as ADVISORY-SKIP rather
// than DEFER-CI. prePush=false is a no-op.
func FilterPrePush(sels []Selection, prePush bool) []Selection {
	if !prePush {
		return sels
	}
	out := make([]Selection, len(sels))
	for i, s := range sels {
		if s.Selected && (s.Gate.Local == nil || !s.Gate.Local.PrePushFloor) {
			s.Selected = false
			s.Deferred = true
			s.Reason = defaultPrePushDeferReason(s.Gate)
			if s.Gate.Local != nil && s.Gate.Local.PrePushReason != "" {
				s.Reason = s.Gate.Local.PrePushReason
			}
		}
		out[i] = s
	}
	return out
}

// ShouldRunSelfTest reports whether this gate's distinct local test command
// applies to changed. A gate without self_test_triggers keeps the fail-closed
// legacy behavior and runs its test command whenever the gate is selected.
func (g Gate) ShouldRunSelfTest(changed []string) bool {
	if g.Local == nil || g.Local.TestCommand == "" || g.Local.TestCommand == g.Local.Command {
		return false
	}
	if g.SelfTestTriggers == nil {
		return true
	}
	for _, trigger := range g.SelfTestTriggers {
		for _, path := range changed {
			if globmatch.Match(trigger, path) {
				return true
			}
		}
	}
	return false
}

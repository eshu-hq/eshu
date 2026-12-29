// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// This file holds the pure decisions of the suppression fan-out designed in
// #10019. The writer does not call
// it yet: the behavior it serves needs the OS finding shape of #9914.

// SuppressionDiffRow is one row of the generation-diff statement: a suppression
// whose payload differs between the current generation and the baseline. An id
// is empty when that side has no such suppression or its scope names no such
// id. Advisory ids ride beside CVE ids (#10409 D4) so an advisory-scoped
// change reaches its holders instead of reopening nobody.
type SuppressionDiffRow struct {
	SuppressionID     string
	CurrentCVEID      string
	PriorCVEID        string
	CurrentAdvisoryID string
	PriorAdvisoryID   string
}

// SuppressionGeneration is one retained generation of a suppression scope, as
// the baseline read returns it. A zero ActivatedAt means it was never activated.
// Admitted reports that some pass committed a write admission for it, which
// makes it the point the fan-out has already covered up to. Owed reports that
// the generation's reducer item still carries fan-out debt: an owed marker or
// an unreached-holder continuation list (#10060). An admitted generation that
// still owes has not finished fanning out, so a successor must cover its
// range again instead of taking it as covered.
type SuppressionGeneration struct {
	GenerationID string
	Status       string
	ActivatedAt  time.Time
	IngestedAt   time.Time
	Admitted     bool
	Owed         bool
}

// suppressionDiffBaseline names the generation a pass diffs against and how it
// was chosen. Kind is one of the suppressionBaseline constants and is a bounded
// telemetry label. GenerationID is empty for suppressionBaselineNone.
type suppressionDiffBaseline struct {
	GenerationID string
	Kind         string
}

// SuppressionBaselineAdmitted defines a supply-chain domain constant in the writer package.
const

// suppressionBaselineAdmitted is the newest older generation a pass admitted.
SuppressionBaselineAdmitted = "admitted"

const

// suppressionBaselineOldestRetained is the oldest retained activated
// generation, used when retention left no admitted one.
suppressionBaselineOldestRetained = "oldest_retained"

// SuppressionBaselineNone defines a supply-chain domain constant in the writer package.
const

// suppressionBaselineNone means no older generation exists, so every
// suppression in the current generation counts as new.
SuppressionBaselineNone = "none"

// SuppressionDiffAction is what a pass does about the suppression diff. Its
// values are bounded telemetry labels.
type SuppressionDiffAction string

// SuppressionDiffSkipKind defines a supply-chain domain constant in the writer package.
const

// suppressionDiffSkipKind is a pass whose own facts hold no suppression, such
// as a KEV or EPSS scope. Those ids can never join the fan-out set this way.
SuppressionDiffSkipKind SuppressionDiffAction = "skipped_kind"

// SuppressionDiffSkipDuplicate defines a supply-chain domain constant in the writer package.
const

// suppressionDiffSkipDuplicate is a repeat delivery of an already admitted
// generation with no fan-out owed. It reopens nobody.
SuppressionDiffSkipDuplicate SuppressionDiffAction = "skipped_duplicate"

const

// suppressionDiffSkipNeverActivated is a generation that failed or was
// superseded while pending. No reader ever saw it, so it changed nothing.
suppressionDiffSkipNeverActivated SuppressionDiffAction = "skipped_never_activated"

// SuppressionDiffDeferUnactivated defines a supply-chain domain constant in the writer package.
const

// suppressionDiffDeferUnactivated is the writer's fail-closed answer when it
// reads its generation as pending: fanning out now would have holders read the
// old set. It is an invariant check. The reducer runtime defers a pending
// generation before any handler runs, so reaching it means that guard was
// bypassed or is not wired. See failClosedError.
SuppressionDiffDeferUnactivated SuppressionDiffAction = "deferred_unactivated"

// SuppressionDiffRun defines a supply-chain domain constant in the writer package.
const

// suppressionDiffRun runs the diff.
SuppressionDiffRun SuppressionDiffAction = "ran"

// suppressionDiffPass is the state decideSuppressionDiff judges, read under the
// writer's advisory lock before the pass's own admission row is written.
type suppressionDiffPass struct {
	ScopeFactKinds      []string
	GenerationStatus    string
	GenerationActivated bool
	AlreadyAdmitted     bool
	Recovery            bool
}

// ChangedSuppressionIDs returns the sorted identity ids a set of changed
// suppressions names, on both sides of each change: a re-scope has to reach the
// holders of the old id as well as the new one. The set unions CVE and
// advisory ids (#10409 D4); the holder read matches either column or group
// membership. Ids are trimmed as the fact decoder trims them. Matching a
// suppression to a finding folds case, but the holder read compares exactly,
// so a lower-case id also yields its upper form.
func ChangedSuppressionIDs(rows []SuppressionDiffRow) []string {
	set := make(map[string]struct{}, len(rows))
	add := func(raw string) {
		id := strings.TrimSpace(raw)
		if id == "" {
			return
		}
		set[id] = struct{}{}
		set[strings.ToUpper(id)] = struct{}{}
	}
	for _, row := range rows {
		add(row.CurrentCVEID)
		add(row.PriorCVEID)
		add(row.CurrentAdvisoryID)
		add(row.PriorAdvisoryID)
	}
	return sortedSetKeys(set)
}

// CountSuppressionsWithoutIdentityScope counts changed suppressions that name
// neither a CVE nor an advisory id on either side (#10409 D4). The fan-out
// cannot reach their holders by identity id, so this count is the operator's
// signal for what waits on each holder's own next pass.
func CountSuppressionsWithoutIdentityScope(rows []SuppressionDiffRow) int {
	count := 0
	for _, row := range rows {
		if strings.TrimSpace(row.CurrentCVEID) == "" && strings.TrimSpace(row.PriorCVEID) == "" &&
			strings.TrimSpace(row.CurrentAdvisoryID) == "" && strings.TrimSpace(row.PriorAdvisoryID) == "" {
			count++
		}
	}
	return count
}

// unionSuppressionFanOutCVEIDs is the pass's fan-out set: the identity ids
// whose finding rows it changed plus the identity ids its changed
// suppressions name (CVE and advisory ids; the holder read matches either).
func unionSuppressionFanOutCVEIDs(changed []string, rows []SuppressionDiffRow) []string {
	return finding.UnionSortedStrings(changed, ChangedSuppressionIDs(rows))
}

// ExpandSuppressionCVEIDsThroughMembers widens suppression-named identity ids
// through the advisory groups the pass's findings carry (#10408): a
// suppression re-scoping a grouped CVE must reach the holders of every
// member, not only the named id. Ids no group names pass through, blanks
// drop, and the output is sorted and de-duplicated.
func ExpandSuppressionCVEIDsThroughMembers(ids []string, rows []ChangedRow, stored []StoredFinding) []string {
	set := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" {
			set[id] = struct{}{}
		}
	}
	if len(set) == 0 {
		return nil
	}
	addGroup := func(members []string) {
		hit := false
		for _, member := range members {
			if id := strings.TrimSpace(member); id != "" {
				if _, ok := set[id]; ok {
					hit = true
					break
				}
			}
		}
		if !hit {
			return
		}
		for _, member := range members {
			if id := strings.TrimSpace(member); id != "" {
				set[id] = struct{}{}
			}
		}
	}
	for _, row := range rows {
		addGroup(row.Members)
	}
	for _, row := range stored {
		addGroup(row.Members)
	}
	return sortedSetKeys(set)
}

// selectSuppressionDiffBaseline picks the generation the current one diffs
// against. The plain previous generation is wrong here: a generation activated
// and then superseded before its reducer item ran never fans out, so its change
// would fall between two diffs. The newest older generation some pass admitted
// marks what has been covered, so the diff spans every generation since. An
// admitted generation whose item still owes fan-out (#10060: an owed marker or
// an unreached-holder continuation) has not finished covering its range, so it
// is skipped in favor of an older cleared one: the walk then spans the owed
// range again, and the owed continuation drains it too (a duplicate reopen,
// never a loss). Failed and never-activated generations never count:
// a never-activated one was seen by no reader, and a failed one is excluded by
// rule, not because no reader saw it. The projector's failure path fails an
// active generation too and leaves its activated_at set, so a reader may have
// seen it (see the design's Known limits). With no cleared admitted generation
// retained, the oldest retained one covers all that can still be compared.
//
// "Older" and "newest" use the lifecycle order (ingested_at, generation_id), the
// order the supersede sweep, the freshness guard and the projector use. A zero
// ActivatedAt is only the predicate "a reader could have seen this generation":
// activated_at is the Ack's clock and does not order generations.
func selectSuppressionDiffBaseline(currentID string, candidates []SuppressionGeneration) suppressionDiffBaseline {
	current := slices.IndexFunc(candidates, func(g SuppressionGeneration) bool {
		return g.GenerationID == currentID
	})
	if current < 0 || candidates[current].ActivatedAt.IsZero() {
		return suppressionDiffBaseline{Kind: SuppressionBaselineNone}
	}
	currentGeneration := candidates[current]

	var admittedClear, oldest *SuppressionGeneration
	for i := range candidates {
		candidate := &candidates[i]
		if !suppressionGenerationReadable(*candidate) || !suppressionGenerationNewer(currentGeneration, *candidate) {
			continue
		}
		if oldest == nil || suppressionGenerationNewer(*oldest, *candidate) {
			oldest = candidate
		}
		if candidate.Admitted && !candidate.Owed &&
			(admittedClear == nil || suppressionGenerationNewer(*candidate, *admittedClear)) {
			admittedClear = candidate
		}
	}
	switch {
	case admittedClear != nil:
		return suppressionDiffBaseline{GenerationID: admittedClear.GenerationID, Kind: SuppressionBaselineAdmitted}
	case oldest != nil:
		return suppressionDiffBaseline{GenerationID: oldest.GenerationID, Kind: suppressionBaselineOldestRetained}
	default:
		return suppressionDiffBaseline{Kind: SuppressionBaselineNone}
	}
}

// suppressionGenerationReadable reports whether a reader could have seen the
// generation as the scope's active one: it was activated and ended active or
// superseded. A never-activated generation changed nothing a reader saw. A
// failed generation is excluded by rule, even when it was active before it
// failed (failProjectorWorkQuery leaves activated_at set); a change that cancels
// out through it stays on the holders' own cadence, with no walk_truncated signal.
func suppressionGenerationReadable(g SuppressionGeneration) bool {
	return !g.ActivatedAt.IsZero() && (g.Status == "active" || g.Status == "superseded")
}

// suppressionGenerationNewer reports whether a sorts after b in the lifecycle
// order (ingested_at, generation_id). The order is total, so every choice is
// deterministic across retries.
func suppressionGenerationNewer(a, b SuppressionGeneration) bool {
	if !a.IngestedAt.Equal(b.IngestedAt) {
		return a.IngestedAt.After(b.IngestedAt)
	}
	return a.GenerationID > b.GenerationID
}

// failClosedError is the error the writer returns, after rolling back and before
// it writes an admission row, when the pass must not proceed. Only
// suppressionDiffDeferUnactivated fails closed. It returns the existing
// reducercontract.GenerationNotYetActiveError: the durable queue retries it in
// the non-counting class generation_activation_not_ready, with a frozen
// attempt_count, until the projector's Ack activates the generation. No new
// deferral class exists, and the #5709 producer-not-ready class is a different
// wait (a consumer waiting on a producer scope) and is not reused.
func (a SuppressionDiffAction) failClosedError(scopeID, generationID string) error {
	if a != SuppressionDiffDeferUnactivated {
		return nil
	}
	return reducercontract.GenerationNotYetActiveError{ScopeID: scopeID, GenerationID: generationID}
}

// decideSuppressionDiff decides whether a pass runs the suppression diff. A first
// pass runs it even for a generation already superseded, because skipping would
// admit that generation and move the baseline past a change nobody fanned out. A
// retry owing fan-out also runs it: finding rows cannot rebuild the set when the
// suppression changed no row, and the diff over immutable generations repeats.
func decideSuppressionDiff(pass suppressionDiffPass) SuppressionDiffAction {
	if !slices.Contains(pass.ScopeFactKinds, chain.VulnerabilitySuppressionFactKind) {
		return SuppressionDiffSkipKind
	}
	if !pass.GenerationActivated {
		if pass.GenerationStatus == "pending" {
			return SuppressionDiffDeferUnactivated
		}
		return suppressionDiffSkipNeverActivated
	}
	if pass.AlreadyAdmitted && !pass.Recovery {
		return SuppressionDiffSkipDuplicate
	}
	return SuppressionDiffRun
}

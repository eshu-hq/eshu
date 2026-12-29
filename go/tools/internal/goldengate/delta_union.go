// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package goldengate

import (
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/testutil/deltaunion"
)

// DeltaUnionRepoOutcome is one repository's completeness verdict.
type DeltaUnionRepoOutcome = deltaunion.RepoOutcome

const (
	// DeltaUnionRepoComplete means the graph holds exactly the ACTIVE set.
	DeltaUnionRepoComplete = deltaunion.RepoComplete
	// DeltaUnionRepoMismatch means the graph differs from the ACTIVE set
	// and names the diff for repair.
	DeltaUnionRepoMismatch = deltaunion.RepoMismatch
	// DeltaUnionRepoSkipped means the scope carries no active generation,
	// or its active generation is not a delta, so the delta-union
	// comparison does not apply to it.
	DeltaUnionRepoSkipped = deltaunion.RepoSkipped
)

// DeltaUnionExpectation is one repository's ACTIVE side: the file set the
// graph must hold, assembled independently from the base-full generation
// overlaid with the active delta.
type DeltaUnionExpectation = deltaunion.Expectation

// DeltaUnionObservation is one repository's GRAPH side: the file set the
// graph actually holds, with per-path entity counts.
type DeltaUnionObservation = deltaunion.Observation

// DeltaUnionActiveRow is one fact row behind the ACTIVE side.
type DeltaUnionActiveRow = deltaunion.ActiveRow

// DeltaUnionChainLink carries one delta generation's touched paths inside a
// chronological incremental chain [D1, ..., Dk].
type DeltaUnionChainLink = deltaunion.ChainLink

// DeltaUnionDeltaPaths carries one active delta's touched paths (and optional
// chronological Chain [D1, ..., Dk] for multi-link incremental delta chains).
type DeltaUnionDeltaPaths = deltaunion.DeltaPaths

// DeltaUnionRepoResult is the structured per-repository comparison.
type DeltaUnionRepoResult = deltaunion.RepoResult

// AssembleDeltaUnionExpectations builds one expectation per scope from raw
// ACTIVE-side rows: the active generation's rows overlaid on its base full
// generation's rows.
func AssembleDeltaUnionExpectations(
	rows []DeltaUnionActiveRow,
	deltas map[string]DeltaUnionDeltaPaths,
) []DeltaUnionExpectation {
	return deltaunion.AssembleExpectations(rows, deltas)
}

// CompareDeltaUnionRepo compares one repository's GRAPH side against its
// ACTIVE side.
func CompareDeltaUnionRepo(exp DeltaUnionExpectation, obs DeltaUnionObservation) DeltaUnionRepoResult {
	return deltaunion.CompareRepo(exp, obs)
}

// EvaluateDeltaUnionCompleteness compares each repository's GRAPH side
// against its ACTIVE side and records one required check per repository.
func EvaluateDeltaUnionCompleteness(
	expected []DeltaUnionExpectation,
	observed []DeltaUnionObservation,
	r *Report,
) {
	byRepo := make(map[string]DeltaUnionObservation, len(observed))
	for _, obs := range observed {
		byRepo[obs.RepoID] = obs
	}
	for _, exp := range expected {
		result := CompareDeltaUnionRepo(exp, byRepo[exp.RepoID])
		switch result.Outcome {
		case DeltaUnionRepoSkipped:
			reason := "no active generation"
			if exp.ActiveGenerationID != "" {
				reason = "active generation is not a delta"
			}
			r.AddCheck("delta-union", "repo_"+exp.RepoID, true, false,
				fmt.Sprintf("skip: %s (%s)", reason, result.Annotation))
		case DeltaUnionRepoComplete:
			r.AddCheck("delta-union", "repo_"+exp.RepoID, true, true,
				fmt.Sprintf("complete: %d files agree (%s)", len(exp.Files), result.Annotation))
		default:
			r.AddCheck("delta-union", "repo_"+exp.RepoID, false, true,
				fmt.Sprintf("mismatch: missing=%v extra=%v drifted=%v (%s)",
					result.Missing, result.Extra, result.Drifted, result.Annotation))
		}
	}
}

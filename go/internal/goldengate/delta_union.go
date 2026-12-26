// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package goldengate

import (
	"fmt"
	"sort"
	"strings"
)

// DeltaUnionRepoOutcome is one repository's completeness verdict.
type DeltaUnionRepoOutcome string

const (
	// DeltaUnionRepoComplete means the graph holds exactly the ACTIVE set.
	DeltaUnionRepoComplete DeltaUnionRepoOutcome = "complete"
	// DeltaUnionRepoMismatch means the graph differs from the ACTIVE set
	// and names the diff for repair.
	DeltaUnionRepoMismatch DeltaUnionRepoOutcome = "mismatch"
	// DeltaUnionRepoSkipped means the scope carries no active generation,
	// or its active generation is not a delta, so the delta-union
	// comparison does not apply to it.
	DeltaUnionRepoSkipped DeltaUnionRepoOutcome = "skipped"
)

// DeltaUnionCapError reports a completeness check past its scope, repository,
// or fact-row cap. AtLeast marks a SQL LIMIT cap+1 sentinel refusal where
// Count is a lower bound rather than an exact total.
type DeltaUnionCapError struct {
	Count, Limit int
	Unit         string
	AtLeast      bool
}

// Error renders the narrow-the-filter text for count units past limit.
func (e *DeltaUnionCapError) Error() string {
	if e.AtLeast {
		return fmt.Sprintf("delta union completeness covers at least %d %s, past the %d cap: narrow the scope filter", e.Count, e.Unit, e.Limit)
	}
	return fmt.Sprintf("delta union completeness covers %d %s, past the %d cap: narrow the scope filter", e.Count, e.Unit, e.Limit)
}

// DeltaUnionExpectation is one repository's ACTIVE side: the file set the
// graph must hold, assembled independently from the base-full generation
// overlaid with the active delta.
type DeltaUnionExpectation struct {
	RepoID             string
	ScopeID            string
	BaseGenerationID   string
	BaseStatus         string
	ActiveGenerationID string
	ActiveIsDelta      bool
	Files              map[string]int64
}

// DeltaUnionObservation is one repository's GRAPH side: the file set the
// graph actually holds, with per-path entity counts.
type DeltaUnionObservation struct {
	RepoID string
	Files  map[string]int64
}

// DeltaUnionActiveRow is one fact row behind the ACTIVE side.
type DeltaUnionActiveRow struct {
	RepoID           string
	ScopeID          string
	GenerationID     string
	GenerationStatus string
	IsDelta          bool
	Kind             string
	StableKey        string
	Path             string
	Tombstone        bool
	Entity           bool
}

// DeltaUnionChainLink carries one delta generation's touched paths inside a
// chronological incremental chain [D1, ..., Dk].
type DeltaUnionChainLink struct {
	GenerationID string
	Changed      []string
	Deleted      []string
}

// DeltaUnionDeltaPaths carries one active delta's touched paths (and optional
// chronological Chain [D1, ..., Dk] for multi-link incremental delta chains).
type DeltaUnionDeltaPaths struct {
	BaselineCommit string
	Changed        []string
	Deleted        []string
	Chain          []DeltaUnionChainLink
}

var deltaUnionFileKinds = map[string]bool{
	"file": true, "content_entity": true, "parsed_file_data": true, "content": true,
}

// AssembleDeltaUnionExpectations builds one expectation per scope from raw
// ACTIVE-side rows: the active generation's rows overlaid on its base full
// generation's rows.
func AssembleDeltaUnionExpectations(
	rows []DeltaUnionActiveRow,
	deltas map[string]DeltaUnionDeltaPaths,
) []DeltaUnionExpectation {
	byScope := make(map[string][]DeltaUnionActiveRow)
	order := []string{}
	for _, row := range rows {
		if _, ok := byScope[row.ScopeID]; !ok {
			order = append(order, row.ScopeID)
		}
		byScope[row.ScopeID] = append(byScope[row.ScopeID], row)
	}
	for scopeID := range deltas {
		if _, ok := byScope[scopeID]; !ok {
			byScope[scopeID] = nil
			order = append(order, scopeID)
		}
	}
	sort.Strings(order)
	out := make([]DeltaUnionExpectation, 0, len(order))
	for _, scopeID := range order {
		out = append(out, assembleDeltaUnionScope(scopeID, byScope[scopeID], deltas[scopeID]))
	}
	return out
}

func assembleDeltaUnionScope(scopeID string, rows []DeltaUnionActiveRow, delta DeltaUnionDeltaPaths) DeltaUnionExpectation {
	exp := DeltaUnionExpectation{ScopeID: scopeID, Files: map[string]int64{}}
	var (
		activeRows []DeltaUnionActiveRow
		baseRows   []DeltaUnionActiveRow
	)
	for _, row := range rows {
		exp.RepoID = row.RepoID
		if row.GenerationStatus != "active" {
			continue
		}
		if exp.ActiveGenerationID == "" {
			exp.ActiveGenerationID = row.GenerationID
			exp.ActiveIsDelta = row.IsDelta
		}
		if row.GenerationID == exp.ActiveGenerationID {
			activeRows = append(activeRows, row)
		}
	}
	if exp.ActiveGenerationID == "" {
		return exp
	}
	if exp.ActiveIsDelta {
		for _, row := range rows {
			if !row.IsDelta && row.GenerationID != exp.ActiveGenerationID {
				if exp.BaseGenerationID == "" {
					exp.BaseGenerationID = row.GenerationID
					exp.BaseStatus = row.GenerationStatus
				}
				baseRows = append(baseRows, row)
			}
		}
	}
	if exp.ActiveIsDelta && len(delta.Chain) > 1 {
		rowsByGen := make(map[string][]DeltaUnionActiveRow)
		for _, row := range rows {
			rowsByGen[row.GenerationID] = append(rowsByGen[row.GenerationID], row)
		}
		merged := make(map[string]DeltaUnionActiveRow)
		emptySeq := 0
		merge := func(row DeltaUnionActiveRow) {
			key := strings.TrimSpace(row.StableKey)
			if key == "" {
				emptySeq++
				key = fmt.Sprintf("\x00empty\x00%d", emptySeq)
			}
			merged[key] = row
		}
		for _, row := range baseRows {
			if row.Tombstone {
				continue
			}
			merge(row)
		}
		for _, link := range delta.Chain {
			layerRows := rowsByGen[link.GenerationID]
			deltaKeys := make(map[string]bool, len(layerRows))
			for _, row := range layerRows {
				if key := strings.TrimSpace(row.StableKey); key != "" {
					deltaKeys[key] = true
				}
			}
			touched := make(map[string]bool, len(link.Changed)+len(link.Deleted))
			for _, p := range link.Changed {
				touched[p] = true
			}
			for _, p := range link.Deleted {
				touched[p] = true
			}
			for k, existing := range merged {
				if key := strings.TrimSpace(existing.StableKey); key != "" && deltaKeys[key] {
					delete(merged, k)
					continue
				}
				if deltaUnionFileKinds[existing.Kind] && touched[existing.Path] {
					delete(merged, k)
				}
			}
			for _, row := range layerRows {
				if row.Tombstone {
					continue
				}
				merge(row)
			}
		}
		for _, row := range merged {
			if row.Path == "" {
				continue
			}
			if row.Kind == "file" {
				if _, ok := exp.Files[row.Path]; !ok {
					exp.Files[row.Path] = 0
				}
			}
			if row.Entity {
				exp.Files[row.Path]++
			}
		}
		return exp
	}
	deltaKeys := make(map[string]bool, len(activeRows))
	for _, row := range activeRows {
		if key := strings.TrimSpace(row.StableKey); key != "" {
			deltaKeys[key] = true
		}
	}
	touched := make(map[string]bool, len(delta.Changed)+len(delta.Deleted))
	for _, p := range delta.Changed {
		touched[p] = true
	}
	for _, p := range delta.Deleted {
		touched[p] = true
	}
	merged := make(map[string]DeltaUnionActiveRow)
	emptySeq := 0
	merge := func(row DeltaUnionActiveRow) {
		key := strings.TrimSpace(row.StableKey)
		if key == "" {
			emptySeq++
			key = fmt.Sprintf("\x00empty\x00%d", emptySeq)
		}
		merged[key] = row
	}
	for _, row := range baseRows {
		if row.Tombstone {
			continue
		}
		if key := strings.TrimSpace(row.StableKey); key != "" && deltaKeys[key] {
			continue
		}
		if deltaUnionFileKinds[row.Kind] && touched[row.Path] {
			continue
		}
		merge(row)
	}
	for _, row := range activeRows {
		if row.Tombstone {
			continue
		}
		merge(row)
	}
	for _, row := range merged {
		if row.Path == "" {
			continue
		}
		if row.Kind == "file" {
			if _, ok := exp.Files[row.Path]; !ok {
				exp.Files[row.Path] = 0
			}
		}
		if row.Entity {
			exp.Files[row.Path]++
		}
	}
	return exp
}

// DeltaUnionRepoResult is the structured per-repository comparison.
type DeltaUnionRepoResult struct {
	RepoID     string
	ScopeID    string
	Outcome    DeltaUnionRepoOutcome
	Missing    []string
	Extra      []string
	Drifted    []string
	Annotation string
}

// CompareDeltaUnionRepo compares one repository's GRAPH side against its
// ACTIVE side.
func CompareDeltaUnionRepo(exp DeltaUnionExpectation, obs DeltaUnionObservation) DeltaUnionRepoResult {
	result := DeltaUnionRepoResult{
		RepoID:  exp.RepoID,
		ScopeID: exp.ScopeID,
		Annotation: fmt.Sprintf("repo=%s scope=%s base=%s(%s) active=%s(delta=%v)",
			exp.RepoID, exp.ScopeID, exp.BaseGenerationID, exp.BaseStatus,
			exp.ActiveGenerationID, exp.ActiveIsDelta),
	}
	if exp.ActiveGenerationID == "" || !exp.ActiveIsDelta {
		result.Outcome = DeltaUnionRepoSkipped
		return result
	}
	for path, count := range exp.Files {
		got, ok := obs.Files[path]
		switch {
		case !ok:
			result.Missing = append(result.Missing, path)
		case got != count:
			result.Drifted = append(result.Drifted, fmt.Sprintf("%s: graph=%d want=%d", path, got, count))
		}
	}
	for path := range obs.Files {
		if _, ok := exp.Files[path]; !ok {
			result.Extra = append(result.Extra, path)
		}
	}
	sort.Strings(result.Missing)
	sort.Strings(result.Extra)
	sort.Strings(result.Drifted)
	result.Outcome = DeltaUnionRepoComplete
	if len(result.Missing) != 0 || len(result.Extra) != 0 || len(result.Drifted) != 0 {
		result.Outcome = DeltaUnionRepoMismatch
	}
	return result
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

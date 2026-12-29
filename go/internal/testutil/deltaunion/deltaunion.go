// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deltaunion

import (
	"fmt"
	"sort"
	"strings"
)

// RepoOutcome is one repository's completeness verdict.
type RepoOutcome string

const (
	// RepoComplete means the graph holds exactly the ACTIVE set.
	RepoComplete RepoOutcome = "complete"
	// RepoMismatch means the graph differs from the ACTIVE set
	// and names the diff for repair.
	RepoMismatch RepoOutcome = "mismatch"
	// RepoSkipped means the scope carries no active generation,
	// or its active generation is not a delta, so the delta-union
	// comparison does not apply to it.
	RepoSkipped RepoOutcome = "skipped"
)

// Expectation is one repository's ACTIVE side: the file set the
// graph must hold, assembled independently from the base-full generation
// overlaid with the active delta.
type Expectation struct {
	RepoID             string
	ScopeID            string
	BaseGenerationID   string
	BaseStatus         string
	ActiveGenerationID string
	ActiveIsDelta      bool
	Files              map[string]int64
}

// Observation is one repository's GRAPH side: the file set the
// graph actually holds, with per-path entity counts.
type Observation struct {
	RepoID string
	Files  map[string]int64
}

// ActiveRow is one fact row behind the ACTIVE side.
type ActiveRow struct {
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

// ChainLink carries one delta generation's touched paths inside a
// chronological incremental chain [D1, ..., Dk].
type ChainLink struct {
	GenerationID string
	Changed      []string
	Deleted      []string
}

// DeltaPaths carries one active delta's touched paths (and optional
// chronological Chain [D1, ..., Dk] for multi-link incremental delta chains).
type DeltaPaths struct {
	BaselineCommit string
	Changed        []string
	Deleted        []string
	Chain          []ChainLink
}

var fileKinds = map[string]bool{
	"file": true, "content_entity": true, "parsed_file_data": true, "content": true,
}

// AssembleExpectations builds one expectation per scope from raw
// ACTIVE-side rows: the active generation's rows overlaid on its base full
// generation's rows.
func AssembleExpectations(
	rows []ActiveRow,
	deltas map[string]DeltaPaths,
) []Expectation {
	byScope := make(map[string][]ActiveRow)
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
	out := make([]Expectation, 0, len(order))
	for _, scopeID := range order {
		out = append(out, assembleScope(scopeID, byScope[scopeID], deltas[scopeID]))
	}
	return out
}

func assembleScope(scopeID string, rows []ActiveRow, delta DeltaPaths) Expectation {
	exp := Expectation{ScopeID: scopeID, Files: map[string]int64{}}
	var (
		activeRows []ActiveRow
		baseRows   []ActiveRow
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
	merged := make(map[string]ActiveRow)
	emptySeq := 0
	mergeRow := func(row ActiveRow) {
		key := strings.TrimSpace(row.StableKey)
		if key == "" {
			emptySeq++
			key = fmt.Sprintf("\x00empty\x00%d", emptySeq)
		}
		merged[key] = row
	}
	for _, row := range baseRows {
		if !row.Tombstone {
			mergeRow(row)
		}
	}
	if exp.ActiveIsDelta && len(delta.Chain) > 1 {
		rowsByGen := make(map[string][]ActiveRow)
		for _, row := range rows {
			rowsByGen[row.GenerationID] = append(rowsByGen[row.GenerationID], row)
		}
		for _, link := range delta.Chain {
			applyLayer(merged, rowsByGen[link.GenerationID], link.Changed, link.Deleted, mergeRow)
		}
	} else {
		applyLayer(merged, activeRows, delta.Changed, delta.Deleted, mergeRow)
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

func applyLayer(
	merged map[string]ActiveRow,
	layerRows []ActiveRow,
	changed, deleted []string,
	mergeRow func(ActiveRow),
) {
	deltaKeys := make(map[string]bool, len(layerRows))
	for _, row := range layerRows {
		if key := strings.TrimSpace(row.StableKey); key != "" {
			deltaKeys[key] = true
		}
	}
	touched := make(map[string]bool, len(changed)+len(deleted))
	for _, p := range changed {
		touched[p] = true
	}
	for _, p := range deleted {
		touched[p] = true
	}
	for k, existing := range merged {
		if key := strings.TrimSpace(existing.StableKey); key != "" && deltaKeys[key] {
			delete(merged, k)
			continue
		}
		if fileKinds[existing.Kind] && touched[existing.Path] {
			delete(merged, k)
		}
	}
	for _, row := range layerRows {
		if !row.Tombstone {
			mergeRow(row)
		}
	}
}

// RepoResult is the structured per-repository comparison.
type RepoResult struct {
	RepoID     string
	ScopeID    string
	Outcome    RepoOutcome
	Missing    []string
	Extra      []string
	Drifted    []string
	Annotation string
}

// CompareRepo compares one repository's GRAPH side against its
// ACTIVE side.
func CompareRepo(exp Expectation, obs Observation) RepoResult {
	result := RepoResult{
		RepoID:  exp.RepoID,
		ScopeID: exp.ScopeID,
		Annotation: fmt.Sprintf("repo=%s scope=%s base=%s(%s) active=%s(delta=%v)",
			exp.RepoID, exp.ScopeID, exp.BaseGenerationID, exp.BaseStatus,
			exp.ActiveGenerationID, exp.ActiveIsDelta),
	}
	if exp.ActiveGenerationID == "" || !exp.ActiveIsDelta {
		result.Outcome = RepoSkipped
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
	result.Outcome = RepoComplete
	if len(result.Missing) != 0 || len(result.Extra) != 0 || len(result.Drifted) != 0 {
		result.Outcome = RepoMismatch
	}
	return result
}

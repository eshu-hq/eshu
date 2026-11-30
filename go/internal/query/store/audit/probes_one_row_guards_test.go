// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"database/sql/driver"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// oneRowPin names an undecided statement a production store reads through
// QueryRowContext, with the class an empty database gives it and why. The
// Recorder answers an undecided statement empty (sql.ErrNoRows); a pin says
// that answer is what an empty database returns.
type oneRowPin struct {
	fragment string
	class    audit.OneRowClass
	reason   string
}

// oneRowPins lists every pinned undecided single-row statement (G2).
var oneRowPins = []oneRowPin{}

// answerSource is the answers of one recorded run, under a label naming it.
type answerSource struct {
	label   string
	answers []audit.Answer
}

// oneRowGuarded reports an answer the one-row guards read: a one-row class
// answered with no row (G1) or an undecided single-row read (G2).
func oneRowGuarded(a audit.Answer) bool {
	return (a.Class.OneRow() && a.Empty) || (a.SingleRow && a.Class == audit.ClassUndecided)
}

// oneRowSources returns the answers of every registered store probe, handler
// probe and tool replay.
func oneRowSources(t *testing.T) []answerSource {
	t.Helper()
	var out []answerSource
	for _, r := range registeredStoreRuns() {
		out = append(out, answerSource{"store probe " + r.probe.capability + " / " + r.probe.variant, r.answers})
	}
	for _, r := range registeredProbeRuns() {
		out = append(out, answerSource{"handler probe " + r.probe.capability + " / " + r.probe.variant, r.answers})
	}
	covered, _ := replayedCapabilities()
	for _, r := range toolReplays(t, covered) {
		out = append(out, answerSource{"replay " + r.capability + " " + r.tool + " " + r.method + " " + r.target, r.answers})
	}
	return out
}

// oneRowProblems is G1 and G2 as a pure function. G1: a setConfig, noFrom or
// ungroupedAggregate statement answered with no row (an empty Rows cursor or
// an unseeded recordingDB query), which no empty database returns. G2: an
// undecided statement read through QueryRowContext that no oneRowPins entry
// names, and a pin no statement exercises.
func oneRowProblems(sources []answerSource, pins []oneRowPin) []string {
	seen := map[string]bool{}
	used := make([]bool, len(pins))
	var problems []string
	report := func(problem string) {
		if !seen[problem] {
			seen[problem] = true
			problems = append(problems, problem)
		}
	}
	for _, source := range sources {
		for _, a := range source.answers {
			text := normalized(a.SQL)
			evidence := text[:min(120, len(text))]
			if a.Class.OneRow() && a.Empty {
				report(fmt.Sprintf("G1 %s: a %s statement answered with no row, which an empty database never returns; "+
					"seed a row or drop the empty answer: %s", source.label, a.Class, evidence))
			}
			if !a.SingleRow || a.Class != audit.ClassUndecided {
				continue
			}
			pinned := false
			for i, pin := range pins {
				if strings.Contains(text, pin.fragment) {
					pinned, used[i] = true, true
				}
			}
			if !pinned {
				report(fmt.Sprintf("G2 %s: an undecided statement read through QueryRowContext; pin it in oneRowPins with its class and reason: %s",
					source.label, evidence))
			}
		}
	}
	for i, pin := range pins {
		if !used[i] {
			report(fmt.Sprintf("G2: oneRowPins entry %q is not exercised by any probe or replay", pin.fragment))
		}
		if strings.TrimSpace(pin.reason) == "" || pin.class == audit.ClassUndecided {
			report(fmt.Sprintf("G2: oneRowPins entry %q needs a class and a reason", pin.fragment))
		}
	}
	sort.Strings(problems)
	return problems
}

// TestEveryOneRowAnswerIsWhatAnEmptyDatabaseReturns runs G1 and G2 over every
// registered store probe, handler probe and tool replay.
func TestEveryOneRowAnswerIsWhatAnEmptyDatabaseReturns(t *testing.T) {
	for _, problem := range oneRowProblems(oneRowSources(t), oneRowPins) {
		t.Error(problem)
	}
}

// TestOneRowGuardsCatchEachPlantedFailure is the seeded RED/GREEN pair for G1
// and G2, over answers a real Recorder and a real recording *sql.DB logged.
// GREEN: the registered runs pass, a seeded recordingDB EXISTS passes, and a
// pinned undecided single-row read passes. RED: an empty hook cursor for an
// EXISTS, a count on a Recorder with the default off, an unseeded recordingDB
// EXISTS, an unpinned undecided single-row read, an unexercised pin and a pin
// with no reason each fail.
func TestOneRowGuardsCatchEachPlantedFailure(t *testing.T) {
	if got := oneRowProblems(oneRowSources(t), oneRowPins); len(got) != 0 {
		t.Fatalf("GREEN: the registered runs fail the one-row guards: %v", got)
	}
	ctx := context.Background()
	const exists = "SELECT EXISTS (SELECT 1 FROM ingestion_scopes WHERE scope_id = $1)"
	const derived = "SELECT a FROM (SELECT a FROM ingestion_scopes) AS planted_derived"
	answersOf := func(run func(*audit.Recorder)) []answerSource {
		rec := &audit.Recorder{}
		run(rec)
		return []answerSource{{"planted", rec.Answers()}}
	}
	want := func(name string, problems []string, fragment string) {
		t.Helper()
		if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, fragment) }) {
			t.Errorf("RED %s: want a problem containing %q, got %v", name, fragment, problems)
		}
	}
	hook := answersOf(func(rec *audit.Recorder) {
		rec.Rows = func(string) db.Rows { return audit.StaticRows() }
		_ = rec.QueryRowContext(ctx, exists, "s").Scan(new(bool))
	})
	want("empty hook cursor", oneRowProblems(hook, nil), "G1 planted: a noFrom statement answered with no row")
	bare := &audit.Recorder{NoDefault: true}
	_ = bare.QueryRowContext(ctx, "SELECT count(*) FROM ingestion_scopes").Scan(new(int64))
	want("default off", oneRowProblems([]answerSource{{"planted", bare.Answers()}}, nil), "a ungroupedAggregate statement answered with no row")
	unseeded := answersOf(func(rec *audit.Recorder) {
		_ = recordingDB(rec).QueryRowContext(ctx, exists, "s").Scan(new(bool))
	})
	want("unseeded recordingDB", oneRowProblems(unseeded, nil), "a noFrom statement answered with no row")
	seeded := answersOf(func(rec *audit.Recorder) {
		database := recordingDBAnswering(rec, func(string) [][]driver.Value { return [][]driver.Value{{true}} })
		var found bool
		if err := database.QueryRowContext(ctx, exists, "s").Scan(&found); err != nil || !found {
			t.Fatalf("GREEN: the seeded recordingDB EXISTS scanned %v, %v", found, err)
		}
	})
	if got := oneRowProblems(seeded, nil); len(got) != 0 {
		t.Errorf("GREEN: a seeded recordingDB EXISTS failed: %v", got)
	}
	undecided := answersOf(func(rec *audit.Recorder) { _ = rec.QueryRowContext(ctx, derived).Scan(new(string)) })
	want("unpinned undecided", oneRowProblems(undecided, nil), "G2 planted: an undecided statement read through QueryRowContext")
	pin := oneRowPin{"AS planted_derived", audit.ClassRows, "the derived table reads plain relations only"}
	if got := oneRowProblems(undecided, []oneRowPin{pin}); len(got) != 0 {
		t.Errorf("GREEN: a pinned undecided read failed: %v", got)
	}
	want("unexercised pin", oneRowProblems(nil, []oneRowPin{pin}), "is not exercised")
	want("pin with no reason", oneRowProblems(undecided, []oneRowPin{{pin.fragment, audit.ClassRows, " "}}), "needs a class and a reason")
}

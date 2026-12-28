// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplanestore

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// legOrderLog records every discovery call the sweep makes, in order.
type legOrderLog struct{ calls []string }

func (l *legOrderLog) add(format string, args ...any) {
	l.calls = append(l.calls, fmt.Sprintf(format, args...))
}

// legOrderRows serves fixed rows to Scan.
type legOrderRows struct {
	rows [][]any
	at   int
}

func (r *legOrderRows) Next() bool { r.at++; return r.at <= len(r.rows) }
func (r *legOrderRows) Err() error { return nil }
func (r *legOrderRows) Close() error {
	return nil
}

func (r *legOrderRows) Scan(dest ...any) error {
	row := r.rows[r.at-1]
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = row[i].(string)
		case *bool:
			*d = row[i].(bool)
		default:
			return fmt.Errorf("unsupported scan target %T", d)
		}
	}
	return nil
}

// legOrderDB answers the XRD-still-active fence, the active discovery
// text, and the composition discovery text: targets are keyed by group and
// served in keyset pages after the cursor.
type legOrderDB struct {
	log                *legOrderLog
	activeTargets      map[string][]string
	compositionTargets map[string][]string
	stillActiveCalls   *int
	supersedeAfter     int
}

func (d legOrderDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	switch query {
	case isCrossplaneXRDGenerationStillActiveQuery:
		stillActive := true
		if d.stillActiveCalls != nil {
			*d.stillActiveCalls++
			if d.supersedeAfter > 0 && *d.stillActiveCalls > d.supersedeAfter {
				stillActive = false
			}
		}
		return &legOrderRows{rows: [][]any{{stillActive}}}, nil
	case ListCrossplaneRedriveTargetScopesQuery:
		group, after, limit := args[0].(string), args[3].(string), args[4].(int)
		d.log.add("active %s after=%q", group, after)
		return &legOrderRows{rows: keysetPage(d.activeTargets[group], after, limit, "-active")}, nil
	case ListCrossplaneCompositionRedriveTargetScopesQuery:
		group, kind, after, limit, xrdUID := args[0].(string), args[1].(string), args[3].(string), args[4].(int), args[5].(string)
		d.log.add("composition %s/%s xrd=%s after=%q", group, kind, xrdUID, after)
		return &legOrderRows{rows: keysetPage(d.compositionTargets[group], after, limit, "-comp")}, nil
	default:
		return nil, errors.New("unexpected query")
	}
}

// legOrderDeltaBase is a fake delta-base collaborator.
type legOrderDeltaBase struct {
	log             *legOrderLog
	baseGenerations []string
	baseTargets     map[string][]string
	genErr          error
	listErr         error
}

func (b legOrderDeltaBase) CrossplaneRedriveDeltaBaseGenerations(context.Context) ([]string, error) {
	b.log.add("lookup")
	if b.genErr != nil {
		return nil, b.genErr
	}
	return b.baseGenerations, nil
}

func (b legOrderDeltaBase) ListCrossplaneRedriveDeltaBaseTargetScopes(
	_ context.Context, page CrossplaneRedriveTargetPage, baseGenerations []string,
) ([]CrossplaneRedriveTargetScope, error) {
	b.log.add("base %s after=%q generations=%v", page.Group, page.AfterScopeID, baseGenerations)
	if b.listErr != nil {
		return nil, b.listErr
	}
	var out []CrossplaneRedriveTargetScope
	for _, row := range keysetPage(b.baseTargets[page.Group], page.AfterScopeID, page.Limit, "-delta") {
		out = append(out, CrossplaneRedriveTargetScope{ScopeID: row[0].(string), GenerationID: row[1].(string)})
	}
	return out, nil
}

// keysetPage returns up to limit (scope, scope+suffix) rows after the cursor.
func keysetPage(scopes []string, after string, limit int, suffix string) [][]any {
	var rows [][]any
	for _, scopeID := range scopes {
		if scopeID > after && len(rows) < limit {
			rows = append(rows, []any{scopeID, scopeID + suffix})
		}
	}
	return rows
}

// legOrderReplayer records every scheduled target.
type legOrderReplayer struct{ scheduled []string }

func (r *legOrderReplayer) ReplayCrossplaneSatisfiedByMaterialization(_ context.Context, scopeID, generationID string) (bool, error) {
	r.scheduled = append(r.scheduled, scopeID+"@"+generationID)
	return true, nil
}

// TestRunLegsReadsDeltaGenerationsOnceAfterEveryActivePage pins the #10094
// leg order: the active leg pages every join key to its end, then the
// delta-base generation lookup runs once, then the base leg pages every key.
// A lookup that ran before an active page could miss a scope that turned
// delta-active through a delta touching no K8s file, which derives no intent
// of its own.
func TestRunLegsReadsDeltaGenerationsOnceAfterEveryActivePage(t *testing.T) {
	t.Parallel()
	log := &legOrderLog{}
	replayer := &legOrderReplayer{}
	sweeper := CrossplaneSatisfiedByRedriveSweeper{
		DB: legOrderDB{log: log, activeTargets: map[string][]string{
			"a.example.org": {"s1", "s2"},
			"b.example.org": {"s3"},
		}},
		Replayer: replayer,
		DeltaBase: legOrderDeltaBase{log: log, baseGenerations: []string{"g2", "g4"}, baseTargets: map[string][]string{
			"a.example.org": {"s2", "s4"},
		}},
		PageSize: 2,
	}
	keys := crossplaneRedriveXRDKeys{
		claimKeys: []crossplaneRedriveXRDJoinKey{{group: "a.example.org", kind: "K"}, {group: "b.example.org", kind: "K"}},
	}
	seen := map[string]struct{}{}
	result := CrossplaneRedriveSweepResult{}
	superseded, err := sweeper.runLegs(context.Background(), "xrd", "xrd-gen", keys, seen, &result)
	if err != nil || superseded {
		t.Fatalf("runLegs() = (%v, %v), want (false, nil)", superseded, err)
	}
	wantCalls := []string{
		`active a.example.org after=""`,
		`active a.example.org after="s2"`,
		`active b.example.org after=""`,
		"lookup",
		`base a.example.org after="" generations=[g2 g4]`,
		`base a.example.org after="s4" generations=[g2 g4]`,
		`base b.example.org after="" generations=[g2 g4]`,
	}
	if !slices.Equal(log.calls, wantCalls) {
		t.Fatalf("discovery calls =\n%q\nwant\n%q", log.calls, wantCalls)
	}
	// s2 is found by both legs and scheduled once, by the active leg.
	wantScheduled := []string{"s1@s1-active", "s2@s2-active", "s3@s3-active", "s4@s4-delta"}
	if !slices.Equal(replayer.scheduled, wantScheduled) {
		t.Fatalf("scheduled = %v, want %v", replayer.scheduled, wantScheduled)
	}
	if result.PagesProcessed != 6 || result.DeltaBasePagesProcessed != 3 || result.DeltaBaseTargetsEnqueued != 1 {
		t.Fatalf("result = %+v, want 6 pages, 3 delta-base pages, 1 delta-base target", result)
	}
}

// TestRunLegsWithoutDeltaGenerationsRunsNoBasePage pins the no-delta path: a
// nil collaborator runs no lookup, and an empty lookup runs no base page.
func TestRunLegsWithoutDeltaGenerationsRunsNoBasePage(t *testing.T) {
	t.Parallel()
	for name, deltaBase := range map[string]func(*legOrderLog) CrossplaneRedriveDeltaBaseTargetLister{
		"nil collaborator": func(*legOrderLog) CrossplaneRedriveDeltaBaseTargetLister { return nil },
		"no delta-active scope": func(log *legOrderLog) CrossplaneRedriveDeltaBaseTargetLister {
			return legOrderDeltaBase{log: log}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			log := &legOrderLog{}
			sweeper := CrossplaneSatisfiedByRedriveSweeper{
				DB:        legOrderDB{log: log, activeTargets: map[string][]string{"a.example.org": {"s1"}}},
				Replayer:  &legOrderReplayer{},
				DeltaBase: deltaBase(log),
			}
			result := CrossplaneRedriveSweepResult{}
			keys := crossplaneRedriveXRDKeys{
				claimKeys: []crossplaneRedriveXRDJoinKey{{group: "a.example.org", kind: "K"}},
			}
			if _, err := sweeper.runLegs(context.Background(), "xrd", "xrd-gen", keys, map[string]struct{}{}, &result); err != nil {
				t.Fatalf("runLegs(): %v", err)
			}
			for _, call := range log.calls {
				if len(call) >= 4 && call[:4] == "base" {
					t.Fatalf("discovery calls = %q, want no base page", log.calls)
				}
			}
			if result.DeltaBasePagesProcessed != 0 || result.PagesProcessed != 1 {
				t.Fatalf("result = %+v, want one active page and no delta-base page", result)
			}
		})
	}
}

// TestRunLegsCompositionLegDedupesAndSupersedes pins the third leg
// (read="composition"): runs after active and delta_base (and still runs when
// DeltaBase is nil), shares seenTargets dedupe with earlier legs, binds $6 to
// the XRD UID, counts CompositionTargetsEnqueued/CompositionPagesProcessed, and
// stops early when the XRD generation is superseded mid-sweep.
func TestRunLegsCompositionLegDedupesAndSupersedes(t *testing.T) {
	t.Parallel()

	log := &legOrderLog{}
	replayer := &legOrderReplayer{}
	sweeper := CrossplaneSatisfiedByRedriveSweeper{
		DB: legOrderDB{
			log:           log,
			activeTargets: map[string][]string{"a.example.org": {"s1"}},
			// s1 overlaps with activeTargets (must dedupe); s5 and s6 are composition-only across 2 pages.
			compositionTargets: map[string][]string{"a.example.org": {"s1", "s5", "s6"}},
		},
		Replayer: replayer,
		PageSize: 2,
	}
	keys := crossplaneRedriveXRDKeys{
		claimKeys: []crossplaneRedriveXRDJoinKey{{group: "a.example.org", kind: "XK"}},
		compositeKeys: []crossplaneRedriveXRDCompositeKey{
			{group: "a.example.org", compositeKind: "XK", xrdUID: "xrd:a-1"},
		},
	}
	seen := map[string]struct{}{}
	result := CrossplaneRedriveSweepResult{}
	superseded, err := sweeper.runLegs(context.Background(), "xrd", "xrd-gen", keys, seen, &result)
	if err != nil || superseded {
		t.Fatalf("runLegs() = (%v, %v), want (false, nil)", superseded, err)
	}
	wantCalls := []string{
		`active a.example.org after=""`,
		`composition a.example.org/XK xrd=xrd:a-1 after=""`,
		`composition a.example.org/XK xrd=xrd:a-1 after="s5"`,
	}
	if !slices.Equal(log.calls, wantCalls) {
		t.Fatalf("discovery calls =\n%q\nwant\n%q", log.calls, wantCalls)
	}
	wantScheduled := []string{"s1@s1-active", "s5@s5-comp", "s6@s6-comp"}
	if !slices.Equal(replayer.scheduled, wantScheduled) {
		t.Fatalf("scheduled = %v, want %v", replayer.scheduled, wantScheduled)
	}
	if result.PagesProcessed != 3 || result.CompositionPagesProcessed != 2 || result.CompositionTargetsEnqueued != 2 {
		t.Fatalf("result = %+v, want 3 total pages, 2 composition pages, 2 composition targets", result)
	}

	// Mid-sweep supersession before composition leg's second page stops cleanly.
	supLog := &legOrderLog{}
	supReplayer := &legOrderReplayer{}
	calls := 0
	supSweeper := CrossplaneSatisfiedByRedriveSweeper{
		DB: legOrderDB{
			log:                supLog,
			compositionTargets: map[string][]string{"a.example.org": {"s1", "s2", "s3"}},
			stillActiveCalls:   &calls,
			supersedeAfter:     1,
		},
		Replayer: supReplayer,
		PageSize: 2,
	}
	supKeys := crossplaneRedriveXRDKeys{
		compositeKeys: []crossplaneRedriveXRDCompositeKey{
			{group: "a.example.org", compositeKind: "XK", xrdUID: "xrd:a-1"},
		},
	}
	supRes := CrossplaneRedriveSweepResult{}
	superseded, err = supSweeper.runLegs(context.Background(), "xrd", "xrd-gen", supKeys, map[string]struct{}{}, &supRes)
	if err != nil || !superseded {
		t.Fatalf("superseded runLegs() = (%v, %v), want (true, nil)", superseded, err)
	}
	if supRes.CompositionPagesProcessed != 1 || len(supReplayer.scheduled) != 2 {
		t.Fatalf("superseded result = (%+v, scheduled=%v), want 1 page / 2 targets before stop", supRes, supReplayer.scheduled)
	}

	// DeltaBase generation lookup error wraps sentinel and returns superseded=false.
	genErr := errors.New("delta gen boom")
	errLog := &legOrderLog{}
	errSweeper := CrossplaneSatisfiedByRedriveSweeper{
		DB:        legOrderDB{log: errLog, activeTargets: map[string][]string{"a.example.org": {"s1"}}},
		Replayer:  &legOrderReplayer{},
		DeltaBase: legOrderDeltaBase{log: errLog, genErr: genErr},
	}
	superseded, err = errSweeper.runLegs(context.Background(), "xrd", "xrd-gen", keys, map[string]struct{}{}, &CrossplaneRedriveSweepResult{})
	if superseded || !errors.Is(err, genErr) {
		t.Fatalf("delta gen error runLegs() = (%v, %v), want (false, errors.Is(genErr))", superseded, err)
	}

	// Supersession during delta-base leg stops before remaining delta-base keys and composition leg.
	dbSupLog := &legOrderLog{}
	dbCalls := 0
	dbSupSweeper := CrossplaneSatisfiedByRedriveSweeper{
		DB: legOrderDB{
			log:                dbSupLog,
			activeTargets:      map[string][]string{"a.example.org": {"s1"}},
			compositionTargets: map[string][]string{"a.example.org": {"s9"}},
			stillActiveCalls:   &dbCalls,
			supersedeAfter:     1, // active page passes (call 1); delta-base page sees superseded (call 2)
		},
		Replayer:  &legOrderReplayer{},
		DeltaBase: legOrderDeltaBase{log: dbSupLog, baseGenerations: []string{"g1"}, baseTargets: map[string][]string{"a.example.org": {"s2"}}},
	}
	superseded, err = dbSupSweeper.runLegs(context.Background(), "xrd", "xrd-gen", keys, map[string]struct{}{}, &CrossplaneRedriveSweepResult{})
	if err != nil || !superseded {
		t.Fatalf("delta-base superseded runLegs() = (%v, %v), want (true, nil)", superseded, err)
	}
	for _, call := range dbSupLog.calls {
		if len(call) >= 11 && call[:11] == "composition" {
			t.Fatalf("composition leg ran after delta-base supersession: %v", dbSupLog.calls)
		}
	}
}

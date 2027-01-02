// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rolechain

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu-sdk/reducer/conformance"
)

func conformanceFixtures(t *testing.T) []conformance.Fixture {
	t.Helper()
	broken := chainFacts()
	broken[5] = tombstone(broken[5])
	cycle := []reducer.Fact{
		role("a"), role("b"), role("c"),
		trust("a", "a", roleARN("c")), trust("b", "b", roleARN("a")), trust("c", "c", roleARN("b")),
	}
	return []conformance.Fixture{
		{Name: "chain", Request: testRequest(t, chainFacts()...)},
		{Name: "tombstoned-trust", Request: testRequest(t, broken...)},
		{Name: "cycle", Request: testRequest(t, cycle...)},
	}
}

// TestConformance runs the offline SDK harness: manifest validity, every
// intent through reducer.Guard (duplicate idempotency keys, retraction keys,
// truth layer, declared surface, quotas), idempotent re-emission, and
// determinism across fact permutations.
func TestConformance(t *testing.T) {
	t.Parallel()
	report := conformance.Run(conformance.Request{
		Manifest: loadManifest(t),
		Fixtures: conformanceFixtures(t),
		Reduce:   Reduce,
	})
	if !report.OK() {
		t.Fatalf("conformance failed: %+v", report.Findings)
	}
	if !report.Summary.DeterminismChecked || !report.Summary.IdempotentReemissionChecked {
		t.Fatalf("summary = %+v, want determinism and re-emission checked", report.Summary)
	}
	if report.Summary.PermutationCount == 0 || report.Summary.IntentCount == 0 {
		t.Fatalf("summary = %+v, want permutations and intents", report.Summary)
	}
}

// TestConformanceCatchesBrokenReducer is the negative control: the harness
// must fail a reducer that reuses an idempotency key and one whose output
// depends on fact order.
func TestConformanceCatchesBrokenReducer(t *testing.T) {
	t.Parallel()
	duplicate := func(ctx context.Context, req reducer.Request) ([]reducer.Intent, error) {
		out, err := Reduce(ctx, req)
		if err != nil || len(out) == 0 {
			return out, err
		}
		return append(out, out[0]), nil
	}
	orderDependent := func(ctx context.Context, req reducer.Request) ([]reducer.Intent, error) {
		out, err := Reduce(ctx, req)
		if err != nil || len(out) == 0 || len(req.Facts) == 0 || req.Facts[0].Kind != FactKindResource {
			return out, err
		}
		return out[1:], nil
	}
	cases := map[string]struct {
		reduce conformance.ReduceFunc
		code   conformance.FindingCode
	}{
		"duplicate key":   {duplicate, conformance.FindingDuplicateIdempotencyKey},
		"order dependent": {orderDependent, conformance.FindingNondeterministicOutput},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			report := conformance.Run(conformance.Request{
				Manifest: loadManifest(t), Fixtures: conformanceFixtures(t), Reduce: tc.reduce,
			})
			if report.OK() {
				t.Fatal("broken reducer passed conformance")
			}
			found := false
			for _, f := range report.Findings {
				found = found || f.Code == tc.code
			}
			if !found {
				t.Fatalf("findings = %+v, want %s", report.Findings, tc.code)
			}
		})
	}
}

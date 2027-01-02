// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package plugin

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu-sdk/reducer/conformance"
)

func conformanceFixtures(t *testing.T) []conformance.Fixture {
	t.Helper()
	return []conformance.Fixture{
		{Name: "live", Request: testRequest(t, resource("r-1", "aws_iam_role"), resource("r-2", "aws_s3_bucket"), resource("r-3", "aws_iam_user"))},
		{Name: "tombstoned", Request: testRequest(t, resource("r-1", "aws_iam_role"), tombstone(resource("r-2", "aws_s3_bucket")))},
	}
}

// TestConformance runs the SDK's offline harness: manifest validity, every
// intent through reducer.Guard (declared surface, duplicate keys, truth
// layer, quotas), idempotent re-emission, and determinism across fact
// permutations. Keep it green as the plugin grows.
func TestConformance(t *testing.T) {
	t.Parallel()
	report := conformance.Run(conformance.Request{Manifest: loadManifest(t), Fixtures: conformanceFixtures(t), Reduce: Reduce})
	if !report.OK() {
		t.Fatalf("conformance failed: %+v", report.Findings)
	}
	if !report.Summary.DeterminismChecked || !report.Summary.IdempotentReemissionChecked || report.Summary.IntentCount == 0 {
		t.Fatalf("summary = %+v, want determinism, re-emission, and intents checked", report.Summary)
	}
}

// TestConformanceCatchesBrokenReducer is the negative control that proves
// the harness is live: an order-dependent reducer must fail it.
func TestConformanceCatchesBrokenReducer(t *testing.T) {
	t.Parallel()
	orderDependent := func(ctx context.Context, req reducer.Request) ([]reducer.Intent, error) {
		out, err := Reduce(ctx, req)
		if err != nil || len(out) == 0 || len(req.Facts) == 0 || req.Facts[0].StableKey != "r-1" {
			return out, err
		}
		return out[1:], nil
	}
	report := conformance.Run(conformance.Request{Manifest: loadManifest(t), Fixtures: conformanceFixtures(t), Reduce: orderDependent})
	for _, f := range report.Findings {
		if f.Code == conformance.FindingNondeterministicOutput {
			return
		}
	}
	t.Fatalf("findings = %+v, want %s", report.Findings, conformance.FindingNondeterministicOutput)
}

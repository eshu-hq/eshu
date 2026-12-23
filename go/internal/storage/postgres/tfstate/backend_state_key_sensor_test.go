// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"errors"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
)

var sensorStateKeys = []tfstatebackend.BackendStateKey{{BackendKind: "s3", StateKey: "network/terraform.tfstate"}}

// TestListTerraformBackendsByStateKeysEmitsOneSampleOutcome pins the operator
// signal of the unique-key fallback read (#12701): one canonical-read sample
// per call, labelled success when the scan works and error when it fails.
func TestListTerraformBackendsByStateKeysEmitsOneSampleOutcome(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		response    queueFakeRows
		wantOutcome string
	}{
		{"success", queueFakeRows{}, "success"},
		{"query failure", queueFakeRows{err: errors.New("boom")}, "error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			reader := sdkmetric.NewManualReader()
			query := PostgresTerraformBackendQuery{
				DB:          &fakeExecQueryer{queryResponses: []queueFakeRows{tc.response}},
				Instruments: sensorInstruments(t, reader),
			}

			_, _ = query.ListTerraformBackendsByStateKeys(ctx, sensorStateKeys)

			points := sensorPoints(t, ctx, reader)
			if len(points) != 1 {
				t.Fatalf("datapoints = %d, want exactly one sample per call", len(points))
			}
			if got := sensorAttr(points[0], "read"); got != "canonical" {
				t.Fatalf("read = %q, want canonical", got)
			}
			if got := sensorAttr(points[0], "caller"); got != "unknown" {
				t.Fatalf("caller = %q, want unknown (no Caller wired)", got)
			}
			if got := sensorAttr(points[0], "outcome"); got != tc.wantOutcome {
				t.Fatalf("outcome = %q, want %q", got, tc.wantOutcome)
			}
		})
	}
}

// TestListTerraformBackendsByStateKeysWrapsQueryError keeps the cause of a
// failed scan visible to callers (errors.Is) so retry classification still
// sees it.
func TestListTerraformBackendsByStateKeysWrapsQueryError(t *testing.T) {
	t.Parallel()

	want := errors.New("boom")
	query := PostgresTerraformBackendQuery{DB: &fakeExecQueryer{queryResponses: []queueFakeRows{{err: want}}}}
	if _, err := query.ListTerraformBackendsByStateKeys(context.Background(), sensorStateKeys); !errors.Is(err, want) {
		t.Fatalf("error = %v, want it to wrap the query error", err)
	}
}

// TestListTerraformBackendsByStateKeysWrapsScanError does the same for a row
// the driver cannot scan: the underlying scan error stays reachable.
func TestListTerraformBackendsByStateKeysWrapsScanError(t *testing.T) {
	t.Parallel()

	query := PostgresTerraformBackendQuery{DB: &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{
		"repo-infra", "repository:repo-infra", "gen-abc", "not-a-time", "",
		fixtureBackendFact("s3", "b", "network/terraform.tfstate", "us-east-1"),
	}}}}}}
	_, err := query.ListTerraformBackendsByStateKeys(context.Background(), sensorStateKeys)
	if err == nil || !strings.Contains(err.Error(), "scan terraform backend canonical row") {
		t.Fatalf("error = %v, want a scan failure", err)
	}
	if errors.Unwrap(err) == nil {
		t.Fatalf("error = %v does not wrap the scan cause", err)
	}
}

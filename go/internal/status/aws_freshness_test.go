// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/status/cloud"
	"github.com/eshu-hq/eshu/go/internal/status/shared"
)

func TestRenderStatusIncludesAWSFreshnessBacklog(t *testing.T) {
	t.Parallel()

	report := status.BuildReport(status.RawSnapshot{
		AsOf: time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC),
		AWSFreshness: cloud.AWSFreshnessSnapshot{
			StatusCounts: []shared.NamedCount{
				{Name: "queued", Count: 2},
				{Name: "claimed", Count: 1},
				{Name: "handed_off", Count: 3},
				{Name: "failed", Count: 1},
			},
			OldestQueuedAge: 5 * time.Minute,
			DeferredCount:   1,
		},
	}, status.DefaultOptions())

	text := status.RenderText(report)
	for _, want := range []string{
		"AWS freshness:",
		"queued=2",
		"claimed=1",
		"handed_off=3",
		"failed=1",
		"oldest_queued=5m0s",
		"deferred=1",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("RenderText() missing %q:\n%s", want, text)
		}
	}

	encoded, err := status.RenderJSON(report)
	if err != nil {
		t.Fatalf("RenderJSON() error = %v, want nil", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	freshness, ok := payload["aws_freshness"].(map[string]any)
	if !ok {
		t.Fatalf("aws_freshness missing from JSON: %s", encoded)
	}
	if got := freshness["deferred_count"]; got != float64(1) {
		t.Fatalf("aws_freshness.deferred_count = %v, want 1", got)
	}
}

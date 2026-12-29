// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workflow

import "testing"

func TestLoadSourceBackpressureConfigLayeringDefaults(t *testing.T) {
	t.Parallel()

	cfg, err := LoadSourceBackpressureConfig(func(string) string { return "" })
	if err != nil {
		t.Fatalf("LoadSourceBackpressureConfig(empty) error = %v", err)
	}
	if SourceBackpressureReasonSourceBehind != "source_behind" {
		t.Fatalf("unexpected reason %q", SourceBackpressureReasonSourceBehind)
	}
	_ = cfg
}

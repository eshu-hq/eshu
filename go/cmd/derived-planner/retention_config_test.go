// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
)

func TestPlannerRetentionMaxSupersededAgeDefaultsToLeafPolicy(t *testing.T) {
	t.Parallel()

	got, err := parseGenerationRetentionSoftCutoff(func(string) string { return "" })
	if err != nil {
		t.Fatalf("parseGenerationRetentionSoftCutoff() error = %v", err)
	}
	want := generation.DefaultGenerationRetentionPolicy().MaxSupersededAge
	if got != want {
		t.Fatalf("parseGenerationRetentionSoftCutoff() = %v, want %v", got, want)
	}
}

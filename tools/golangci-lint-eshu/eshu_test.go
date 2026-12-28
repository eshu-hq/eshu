// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"
)

func TestNewSelectsAnalyzer(t *testing.T) {
	all, err := New(nil)
	if err != nil || len(all) != 3 {
		t.Fatalf("New(nil) = %v, %v; want 3 analyzers", all, err)
	}
	one, err := New(map[string]any{"analyzer": "eshuclock"})
	if err != nil || len(one) != 1 || one[0].Name != "eshuclock" {
		t.Fatalf("New(selector) = %v, %v; want [eshuclock]", one, err)
	}
}

func TestClockAnalyzer(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), ClockAnalyzer,
		"internal/reducer/seed", "internal/projector/seed")
}

func TestNolintAnalyzer(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), NolintAnalyzer, "nolintseed")
}

func TestExhaustiveAnalyzer(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), ExhaustiveAnalyzer, "github.com/eshu-hq/eshu/go/enumseed")
	for name := range closedEnums {
		if strings.HasPrefix(name, "github.com/eshu-hq/eshu/go/internal/searchbe") {
			t.Fatalf("closedEnums retains retired searchbench enum %q", name)
		}
		if strings.HasPrefix(name, "github.com/eshu-hq/eshu/go/internal/semanticqueue.") {
			t.Fatalf("closedEnums retains retired semanticqueue enum %q", name)
		}
	}
}

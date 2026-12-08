// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestInvariantViolationReporterWired pins the #12388 wiring for the
// workflow-coordinator binary, both construction sites: the operator command
// in main.go and the one-shot plan-go-reachability scope in
// plan_go_reachability_scope.go. Every non-test Go file in this package that
// builds telemetry instruments must install the production invariant
// violation reporter after the build, because the telemetry package itself
// cannot import go/internal/invariant (leaf ban). A path that drops or
// reorders the line logs violations without counting them on
// eshu_dp_runtime_invariant_violations_total.
func TestInvariantViolationReporterWired(t *testing.T) {
	t.Parallel()

	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller() failed")
	}
	dir := filepath.Dir(filename)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	const (
		buildInstruments = "telemetry.NewInstruments("
		installReporter  = "invariant.SetViolationReporter(telemetry.InvariantReporter("
	)
	checked := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", name, err)
		}
		body := string(data)
		build := strings.Index(body, buildInstruments)
		if build < 0 {
			continue
		}
		checked++
		install := strings.Index(body, installReporter)
		switch {
		case install < 0:
			t.Errorf("%s builds telemetry instruments without installing the invariant violation reporter", name)
		case install < build:
			t.Errorf("%s installs the invariant reporter before building instruments; violations would miss the registry", name)
		}
	}
	if checked == 0 {
		t.Fatal("no package file builds telemetry instruments; the check looked at nothing")
	}
}

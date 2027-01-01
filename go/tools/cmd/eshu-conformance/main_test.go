// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/conformance/runner"
)

func TestCLIReplayJSON(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), []string{"replay", "-json"}, &stdout, &stderr); err != nil {
		t.Fatalf("replay -json failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	var report runner.SuiteReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("decode JSON output: %v\nraw:\n%s", err, stdout.String())
	}
	if !report.Passed() || report.Suite != "replay" {
		t.Fatalf("unexpected report: %+v", report)
	}
}

func TestCLILoadSmokeAndSmall(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), []string{"load", "-slots", "smoke,small"}, &stdout, &stderr); err != nil {
		t.Fatalf("load failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Suite: load [PASSED]") {
		t.Fatalf("expected PASSED header in output:\n%s", stdout.String())
	}
}

func TestCLIFaultInjectionListCellsAndShardValidation(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), []string{"fault-injection", "-list-cells"}, &stdout, &stderr); err != nil {
		t.Fatalf("fault-injection -list-cells failed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 8 || lines[0] != "baseline" {
		t.Fatalf("unexpected cell list: %v", lines)
	}

	stdout.Reset()
	stderr.Reset()
	if err := run(context.Background(), []string{"fault-injection", "-list-cells", "-shard", "2/4"}, &stdout, &stderr); err != nil {
		t.Fatalf("fault-injection -list-cells -shard 2/4 failed: %v", err)
	}
	shardLines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(shardLines) < 2 || shardLines[0] != "baseline" {
		t.Fatalf("unexpected shard 2/4 cells: %v", shardLines)
	}

	stdout.Reset()
	stderr.Reset()
	if err := run(context.Background(), []string{"fault-injection", "-list-cells", "-shard", "2"}, &stdout, &stderr); err == nil {
		t.Fatal("malformed -shard 2 succeeded, want error")
	}
}

func TestCLICorrelationDSLListCellsJSONAndShards(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), []string{"correlation-dsl", "-list-cells"}, &stdout, &stderr); err != nil {
		t.Fatalf("correlation-dsl -list-cells failed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 6 || lines[0] != "schema-validation" || lines[5] != "retraction-lifecycle" {
		t.Fatalf("unexpected cell list: %v", lines)
	}

	stdout.Reset()
	stderr.Reset()
	if err := run(context.Background(), []string{"correlation-dsl", "-json"}, &stdout, &stderr); err != nil {
		t.Fatalf("correlation-dsl -json failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	var report runner.SuiteReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("decode JSON output: %v\nraw:\n%s", err, stdout.String())
	}
	if !report.Passed() || report.Suite != "correlation-dsl" || len(report.Checks) != 6 {
		t.Fatalf("unexpected report: %+v", report)
	}
	if !strings.Contains(report.Checks[0].Detail, "validated 21 pack(s)") {
		t.Fatalf("schema-validation detail = %q, want 21 packs validated", report.Checks[0].Detail)
	}

	stdout.Reset()
	stderr.Reset()
	if err := run(context.Background(), []string{"correlation-dsl", "-shard", "1/2", "-json"}, &stdout, &stderr); err != nil {
		t.Fatalf("correlation-dsl -shard 1/2 -json failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("decode shard JSON output: %v\nraw:\n%s", err, stdout.String())
	}
	if !report.Passed() || len(report.Checks) != 3 {
		t.Fatalf("unexpected shard report: %+v", report)
	}
}

func TestCLICorrelationDSLFixturesRequirePack(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := run(context.Background(), []string{"correlation-dsl", "-fixtures", "corpus.yaml"}, &stdout, &stderr)
	if err == nil {
		t.Fatal("correlation-dsl -fixtures without -pack succeeded, want error")
	}
	if !strings.Contains(err.Error(), "-fixtures requires -pack") {
		t.Fatalf("error = %v, want -fixtures requires -pack", err)
	}
}

func TestCLIDeterminismFlagValidation(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), []string{"determinism", "-workers", "0"}, &stdout, &stderr); err == nil {
		t.Fatal("determinism -workers 0 succeeded, want error")
	}
	if err := run(context.Background(), []string{"unknown-subcommand"}, &stdout, &stderr); err == nil {
		t.Fatal("unknown subcommand succeeded, want error")
	}
}

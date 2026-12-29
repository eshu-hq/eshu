// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetrycov

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func initRegistryFixtureRepo(t *testing.T) string {
	t.Helper()
	dir := initTestRepo(t)
	writeTestFile(t, filepath.Join(dir, "go/internal/telemetry/runtime_status_metric.go"), `package telemetry

// Comment mentioning eshu_runtime_comment_only must be ignored.
const RuntimeStatusSnapshotAvailableMetric = "eshu_runtime_status_snapshot_available"
const RuntimeStatusSummaryStaleMetric = "eshu_runtime_status_summary_stale"
`)
	writeTestFile(t, filepath.Join(dir, "go/internal/telemetry/const_metric.go"), `package telemetry

import "go.opentelemetry.io/otel/metric"

const constMetricName = "eshu_dp_const_constructed_total"

func registerConstMetric(meter metric.Meter) error {
	// Comment mentioning eshu_dp_comment_only must be ignored.
	_, err := meter.Int64Counter(constMetricName)
	return err
}
`)
	writeTestFile(t, filepath.Join(dir, "go/internal/runtime/metrics.go"), `package runtime

func render(writeGauge func(string, map[string]string, string)) {
	writeGauge("eshu_runtime_info", nil, "1")
	writeGauge("eshu_runtime_queue_total", nil, "0")
	writeTerminalFailureSeries(writeGauge, "svc", "eshu_runtime_coordinator_collector_terminal_failure_instances", nil)
}

func writeTerminalFailureSeries(_ func(string, map[string]string, string), _, _ string, _ map[string]int) {}
`)
	writeTestFile(t, filepath.Join(dir, "go/internal/runtime/prom_direct.go"), `package runtime

import "github.com/prometheus/client_golang/prometheus"

var (
	_ = prometheus.NewCounter(prometheus.CounterOpts{
		Namespace: "eshu",
		Subsystem: "runtime",
		Name:      "prom_direct_total",
	})
	_ = prometheus.NewHistogram(prometheus.HistogramOpts{
		Name: "eshu_dp_prom_direct_seconds",
	})
)
`)
	writeTestFile(t, filepath.Join(dir, "go/internal/runtime/metrics_test.go"), `package runtime

func ignoredInTests(writeGauge func(string, map[string]string, string)) {
	writeGauge("eshu_runtime_test_only_ignored", nil, "1")
}
`)
	writeTestFile(t, filepath.Join(dir, "go/internal/env/registry/entries.go"), `package registry

var Description = "exports eshu_runtime_prose_only_ignored and eshu_dp_prose_only_ignored"
`)
	commitAll(t, dir, "add runtime and prometheus-direct metric fixtures")
	return dir
}

func TestCollectMetricRegistryExtractsAllSourcesAndIgnoresNoise(t *testing.T) {
	t.Parallel()
	dir := initRegistryFixtureRepo(t)

	reg, err := CollectMetricRegistry(dir)
	if err != nil {
		t.Fatalf("CollectMetricRegistry() error = %v", err)
	}
	if reg.SchemaVersion != "v1" {
		t.Fatalf("SchemaVersion = %q, want %q", reg.SchemaVersion, "v1")
	}

	wantDP := []string{
		"eshu_dp_const_constructed_total",
		"eshu_dp_prom_direct_seconds",
		"eshu_dp_queue_claim_duration_seconds",
		"eshu_dp_reducer_run_duration_seconds",
	}
	if !slices.Equal(reg.DataPlaneMetrics, wantDP) {
		t.Fatalf("DataPlaneMetrics = %v, want %v", reg.DataPlaneMetrics, wantDP)
	}

	wantRuntime := []string{
		"eshu_runtime_coordinator_collector_terminal_failure_instances",
		"eshu_runtime_info",
		"eshu_runtime_prom_direct_total",
		"eshu_runtime_queue_total",
		"eshu_runtime_status_snapshot_available",
		"eshu_runtime_status_summary_stale",
	}
	if !slices.Equal(reg.RuntimeMetrics, wantRuntime) {
		t.Fatalf("RuntimeMetrics = %v, want %v", reg.RuntimeMetrics, wantRuntime)
	}
}

func TestRunRegistryWriteCheckIdempotencyAndDrift(t *testing.T) {
	t.Parallel()
	dir := initRegistryFixtureRepo(t)
	regPath := filepath.Join(dir, registryRelPath)

	// Missing registry fails --check (RED).
	var stdout, stderr bytes.Buffer
	err := RunRegistry([]string{"--repo-root", dir, "--check"}, &stdout, &stderr)
	if !errors.Is(err, ErrDrift) {
		t.Fatalf("missing registry --check err = %v, want ErrDrift", err)
	}

	// --write creates deterministic JSON with trailing newline.
	stdout.Reset()
	stderr.Reset()
	if err := RunRegistry([]string{"--repo-root", dir, "--write"}, &stdout, &stderr); err != nil {
		t.Fatalf("--write failed: %v\nstderr: %s", err, stderr.String())
	}
	firstBytes, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatalf("read written registry: %v", err)
	}
	if !bytes.HasSuffix(firstBytes, []byte("\n")) {
		t.Fatalf("written registry missing trailing newline")
	}
	var decoded MetricRegistry
	if err := json.Unmarshal(firstBytes, &decoded); err != nil {
		t.Fatalf("unmarshal written registry: %v", err)
	}
	if decoded.SchemaVersion != "v1" {
		t.Fatalf("decoded schema_version = %q, want v1", decoded.SchemaVersion)
	}

	// Running --write a second time is byte-for-byte idempotent.
	stdout.Reset()
	stderr.Reset()
	if err := RunRegistry([]string{"--repo-root", dir, "--write"}, &stdout, &stderr); err != nil {
		t.Fatalf("second --write failed: %v\nstderr: %s", err, stderr.String())
	}
	secondBytes, err := os.ReadFile(regPath)
	if err != nil {
		t.Fatalf("read second registry: %v", err)
	}
	if !bytes.Equal(firstBytes, secondBytes) {
		t.Fatalf("second --write produced diff:\nfirst:\n%s\nsecond:\n%s", firstBytes, secondBytes)
	}

	// Clean registry passes --check (GREEN).
	stdout.Reset()
	stderr.Reset()
	if err := RunRegistry([]string{"--repo-root", dir, "--check"}, &stdout, &stderr); err != nil {
		t.Fatalf("clean --check failed: %v\nstderr: %s", err, stderr.String())
	}

	// Mutating registry (removing a runtime metric and adding a stale dp metric) fails --check (RED).
	decoded.RuntimeMetrics = decoded.RuntimeMetrics[1:]
	decoded.DataPlaneMetrics = append(decoded.DataPlaneMetrics, "eshu_dp_stale_removed_total")
	drifted, err := RenderMetricRegistry(decoded)
	if err != nil {
		t.Fatalf("RenderMetricRegistry: %v", err)
	}
	writeTestFile(t, regPath, string(drifted))

	stdout.Reset()
	stderr.Reset()
	err = RunRegistry([]string{"--repo-root", dir, "--check"}, &stdout, &stderr)
	if !errors.Is(err, ErrDrift) {
		t.Fatalf("drifted --check err = %v, want ErrDrift", err)
	}
	if !strings.Contains(stderr.String(), "eshu_dp_stale_removed_total") {
		t.Fatalf("drifted stderr missing stale dp metric:\n%s", stderr.String())
	}
	if !strings.Contains(stderr.String(), "eshu_runtime_coordinator_collector_terminal_failure_instances") {
		t.Fatalf("drifted stderr missing omitted runtime metric:\n%s", stderr.String())
	}

	// Both --write and --check together are rejected.
	if err := RunRegistry([]string{"--repo-root", dir, "--write", "--check"}, &stdout, &stderr); err == nil {
		t.Fatalf("expected error when both --write and --check are set")
	}
}

func TestTelemetryCoverageDetectsRegistryDriftWhenSpecsPresent(t *testing.T) {
	t.Parallel()
	dir := initTestRepo(t)
	var stdout, stderr bytes.Buffer
	if err := RunRegistry([]string{"--repo-root", dir, "--write"}, &stdout, &stderr); err != nil {
		t.Fatalf("seed registry: %v", err)
	}
	commitAll(t, dir, "add telemetry registry")

	// Clean passes telemetry-coverage.
	if _, gateStderr, err := runGate(dir, nil); err != nil {
		t.Fatalf("clean telemetry-coverage failed: %v\n%s", err, gateStderr)
	}

	// Drifted registry fails telemetry-coverage.
	writeTestFile(t, filepath.Join(dir, registryRelPath), "{\"schema_version\":\"v1\",\"data_plane_metrics\":[],\"runtime_metrics\":[]}\n")
	commitAll(t, dir, "drift telemetry registry")
	_, gateStderr, err := runGate(dir, nil)
	if !errors.Is(err, ErrDrift) {
		t.Fatalf("drifted telemetry-coverage err = %v, want ErrDrift", err)
	}
	if !strings.Contains(gateStderr, "specs/telemetry-registry.v1.json") {
		t.Fatalf("drifted stderr missing registry path:\n%s", gateStderr)
	}
}

func TestCollectMetricRegistryReturnsWalkAndReadErrors(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("chmod 000 does not restrict root reads")
	}

	dir := initRegistryFixtureRepo(t)
	unreadableFile := filepath.Join(dir, "go/internal/telemetry/unreadable.go")
	writeTestFile(t, unreadableFile, "package telemetry\n")
	if err := os.Chmod(unreadableFile, 0o000); err != nil {
		t.Fatalf("chmod unreadable file: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadableFile, 0o600) })

	if _, err := CollectMetricRegistry(dir); err == nil {
		t.Fatal("CollectMetricRegistry() error = nil on unreadable .go file, want non-nil error")
	}
}

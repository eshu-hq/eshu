// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestModuleRootContainsCloudflareSchemas(t *testing.T) {
	t.Parallel()

	root, err := moduleRootDir()
	if err != nil {
		t.Fatalf("moduleRootDir() error = %v", err)
	}

	want := []string{
		"cloudflare_zone.v1.schema.json",
		"cloudflare_dns_record.v1.schema.json",
		"cloudflare_waf_ruleset.v1.schema.json",
		"cloudflare_edge_rule.v1.schema.json",
		"cloudflare_zero_trust_tunnel.v1.schema.json",
		"cloudflare_access_app.v1.schema.json",
		"cloudflare_logpush_job.v1.schema.json",
		"cloudflare_collection_warning.v1.schema.json",
		"cloud_security_finding.v1.schema.json",
		"cloud_resource_vulnerability_posture.v1.schema.json",
		"cloud_trusted_advisor_check.v1.schema.json",
		"cloud_trusted_advisor_resource.v1.schema.json",
	}

	for _, name := range want {
		path := filepath.Join(root, "schema", name)
		info, err := os.Stat(path)
		if err != nil {
			t.Errorf("expected generated schema %s: %v", path, err)
			continue
		}
		if info.Size() == 0 {
			t.Errorf("generated schema %s is empty", path)
		}
	}
}

func TestModuleRootContainsKubernetesPlatformResourceSchema(t *testing.T) {
	t.Parallel()

	root, err := moduleRootDir()
	if err != nil {
		t.Fatalf("moduleRootDir() error = %v", err)
	}
	path := filepath.Join(root, "schema", "kubernetes_live.platform_resource.v1.schema.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("expected generated schema %s: %v", path, err)
	}
	if info.Size() == 0 {
		t.Fatalf("generated schema %s is empty", path)
	}
}

func TestModuleRootContainsAWSServiceAttemptSchema(t *testing.T) {
	t.Parallel()

	root, err := moduleRootDir()
	if err != nil {
		t.Fatalf("moduleRootDir() error = %v", err)
	}
	path := filepath.Join(root, "schema", "aws_service_attempt.v1.schema.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("expected generated schema %s: %v", path, err)
	}
	if info.Size() == 0 {
		t.Fatalf("generated schema %s is empty", path)
	}
}

func TestModuleRootContainsAWSCloudTrailActivitySummarySchema(t *testing.T) {
	t.Parallel()

	root, err := moduleRootDir()
	if err != nil {
		t.Fatalf("moduleRootDir() error = %v", err)
	}
	path := filepath.Join(root, "schema", "aws_cloudtrail_activity_summary.v1.schema.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("expected generated schema %s: %v", path, err)
	}
	if info.Size() == 0 {
		t.Fatalf("generated schema %s is empty", path)
	}
}

func TestModuleRootContainsSecurityAlertScanningCoverageSchema(t *testing.T) {
	t.Parallel()

	root, err := moduleRootDir()
	if err != nil {
		t.Fatalf("moduleRootDir() error = %v", err)
	}
	path := filepath.Join(root, "schema", "security_alert.scanning_coverage.v1.schema.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("expected generated schema %s: %v", path, err)
	}
	if info.Size() == 0 {
		t.Fatalf("generated schema %s is empty", path)
	}
}

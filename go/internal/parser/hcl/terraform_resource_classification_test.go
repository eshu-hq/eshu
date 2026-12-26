// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package hcl

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

func TestParseClassifiesTerraformResourcesViaParserContract(t *testing.T) {
	t.Parallel()

	filePath := writeHCLTestFile(t, "resources.tf", `resource "aws_s3_bucket" "orders" {
  bucket = "acme-orders"
}

resource "pagerduty_service" "alerts" {
  name = "orders-alerts"
}
`)

	got, err := Parse(filePath, false, shared.Options{})
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	rows := bucketForTest(t, got, "terraform_resources")
	if len(rows) != 2 {
		t.Fatalf("len(terraform_resources) = %d, want 2", len(rows))
	}
	byType := make(map[string]map[string]any, len(rows))
	for _, row := range rows {
		rt, _ := row["resource_type"].(string)
		byType[rt] = row
	}
	s3 := byType["aws_s3_bucket"]
	if s3["resource_service"] != "s3" || s3["resource_category"] != "storage" {
		t.Fatalf("aws_s3_bucket classification = (%v, %v), want (s3, storage)", s3["resource_service"], s3["resource_category"])
	}
	pd := byType["pagerduty_service"]
	if pd["resource_service"] != "pagerduty_service" || pd["resource_category"] != "monitoring" {
		t.Fatalf("pagerduty_service classification = (%v, %v), want (pagerduty_service, monitoring)", pd["resource_service"], pd["resource_category"])
	}
}

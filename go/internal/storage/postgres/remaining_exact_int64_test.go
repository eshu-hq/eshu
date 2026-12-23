// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

// staticEnvelopeQueryer serves one canned result set to a db.Queryer port.
type staticEnvelopeQueryer struct {
	rows *fake.Rows
}

func (q staticEnvelopeQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return q.rows, nil
}

// TestCanonicalizeSuppressionPayloadPreservesExactInt64 proves the
// canonical re-marshal keeps a >2^53 integer exact, so the suppression set
// fingerprint is computed over the true digits, not the float64 rounding.
func TestCanonicalizeSuppressionPayloadPreservesExactInt64(t *testing.T) {
	t.Parallel()

	got, err := canonicalizeVulnerabilitySuppressionPayload([]byte(`{"exact_metric":9007199254740993}`))
	if err != nil {
		t.Fatalf("canonicalizeVulnerabilitySuppressionPayload() error = %v", err)
	}
	if !strings.Contains(string(got), "9007199254740993") {
		t.Fatalf("canonical payload = %s, want exact digits 9007199254740993", got)
	}
	empty, err := canonicalizeVulnerabilitySuppressionPayload([]byte(`{}`))
	if err != nil {
		t.Fatalf("canonicalizeVulnerabilitySuppressionPayload({}) error = %v", err)
	}
	if string(empty) != "{}" {
		t.Fatalf("canonical empty payload = %s, want {}", empty)
	}
}

// TestCloudInventoryRecordPreservesExactInt64Attribute proves a >2^53 GCP
// attribute integer survives bounded attribute extraction exactly. Before
// the exact decode it arrived as a rounded float64; a decode switch without
// int64 scalar admission would drop it entirely.
func TestCloudInventoryRecordPreservesExactInt64Attribute(t *testing.T) {
	t.Parallel()

	const wantCount int64 = 9007199254740993
	gcpName := "//bigquery.googleapis.com/projects/p/datasets/d/tables/t"
	payload := []byte(`{
		"full_resource_name":"` + gcpName + `",
		"asset_type":"bigquery.googleapis.com/Table",
		"attributes":{"schema_field_count":9007199254740993}
	}`)
	record, ok := cloudInventoryRecordFromRow(cloud.GCPCloudResourceFactKind, gcpName, payload)
	if !ok {
		t.Fatal("cloudInventoryRecordFromRow() ok = false, want true")
	}
	if got, ok := record.Attributes["schema_field_count"].(int64); !ok || got != wantCount {
		t.Fatalf("Attributes[schema_field_count] = %T(%v), want int64(%d)",
			record.Attributes["schema_field_count"], record.Attributes["schema_field_count"], wantCount)
	}
}

// TestMultiCloudObservedRowPreservesExactInt64Tag proves a numeric tag value
// above 2^53 renders exactly through string coercion instead of the float64
// scientific form.
func TestMultiCloudObservedRowPreservesExactInt64Tag(t *testing.T) {
	t.Parallel()

	arn := "arn:aws:ec2:us-east-1:123456789012:instance/i-0123456789abcdef0"
	payload := []byte(`{
		"arn": "` + arn + `",
		"resource_type": "aws_ec2_instance",
		"tags": {"build": 9007199254740993}
	}`)
	row, ok := multiCloudObservedRowFromRow("aws:123456789012:us-east-1:ec2", cloud.AWSResourceFactKind, arn, payload)
	if !ok {
		t.Fatal("multiCloudObservedRowFromRow() ok = false, want true")
	}
	if got := row.resource.Tags["build"]; got != "9007199254740993" {
		t.Fatalf("Tags[build] = %q, want %q", got, "9007199254740993")
	}
}

// TestQueryDriftedEnvelopesPreservesExactInt64 proves the drifted-finding
// envelope decode keeps a >2^53 payload integer exact.
func TestQueryDriftedEnvelopesPreservesExactInt64(t *testing.T) {
	t.Parallel()

	const wantMetric int64 = 9007199254740993
	rows := &fake.Rows{Data: [][]any{{"1.0.0", `{"exact_metric":9007199254740993}`}}}
	store := PostgresCodeDriftedFindingStore{DB: staticEnvelopeQueryer{rows: rows}}
	envelopes, err := store.queryDriftedEnvelopes(context.Background(), "repo-1", []string{"finding-1"})
	if err != nil {
		t.Fatalf("queryDriftedEnvelopes() error = %v", err)
	}
	if len(envelopes) != 1 {
		t.Fatalf("queryDriftedEnvelopes() = %d envelopes, want 1", len(envelopes))
	}
	if got, ok := envelopes[0].Payload["exact_metric"].(int64); !ok || got != wantMetric {
		t.Fatalf("payload[exact_metric] = %T(%v), want int64(%d)",
			envelopes[0].Payload["exact_metric"], envelopes[0].Payload["exact_metric"], wantMetric)
	}
}

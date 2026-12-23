// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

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

// exactScannerExecQueryer serves one canned scanner page; writes are unused.
type exactScannerExecQueryer struct {
	rows *fake.Rows
}

func (q exactScannerExecQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return q.rows, nil
}

func (q exactScannerExecQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("exactScannerExecQueryer: writes unused")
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

// TestCloudIdentityPolicyRecordPreservesExactInt64Fingerprint proves a
// numeric principal_fingerprint above 2^53 renders exactly through the
// bounded string coercion instead of the float64 scientific form.
func TestCloudIdentityPolicyRecordPreservesExactInt64Fingerprint(t *testing.T) {
	t.Parallel()

	armID := "/subscriptions/sub-1/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/vm"
	payload := []byte(`{
		"identity_type":"system_assigned",
		"principal_fingerprint":9007199254740993
	}`)
	record, ok := cloudIdentityPolicyEvidenceRecordFromRow(
		cloud.AzureIdentityObservationFactKind, armID, "identity-stable-1", payload,
	)
	if !ok {
		t.Fatal("cloudIdentityPolicyEvidenceRecordFromRow() ok = false, want true")
	}
	if record.PrincipalFingerprint != "9007199254740993" {
		t.Fatalf("PrincipalFingerprint = %q, want %q", record.PrincipalFingerprint, "9007199254740993")
	}
}

// TestCloudResourceChangeRecordPreservesExactInt64Fingerprint proves a
// numeric actor_fingerprint above 2^53 renders exactly through the
// bounded string coercion.
func TestCloudResourceChangeRecordPreservesExactInt64Fingerprint(t *testing.T) {
	t.Parallel()

	armID := "/subscriptions/sub-1/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/vm"
	payload := []byte(`{
		"change_type":"updated",
		"change_time":"2026-06-16T10:30:00Z",
		"actor_fingerprint":9007199254740993
	}`)
	record, ok := cloudResourceChangeEvidenceRecordFromRow(
		cloud.AzureResourceChangeFactKind, armID, "change-stable-1", payload,
	)
	if !ok {
		t.Fatal("cloudResourceChangeEvidenceRecordFromRow() ok = false, want true")
	}
	if record.ActorFingerprint != "9007199254740993" {
		t.Fatalf("ActorFingerprint = %q, want %q", record.ActorFingerprint, "9007199254740993")
	}
}

// TestCloudTagRecordWithExactInt64Ballast proves a tag-observation payload
// carrying a >2^53 integer still yields its string tag fingerprints.
// Fingerprint values are strings by schema, so the pin is that this
// persisted-fact decode goes through the exact decoder without dropping
// the typed envelope.
func TestCloudTagRecordWithExactInt64Ballast(t *testing.T) {
	t.Parallel()

	armID := "/subscriptions/sub-1/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/vm"
	payload := []byte(`{
		"arm_resource_id":"` + armID + `",
		"normalized_resource_id":"` + armID + `",
		"resource_type":"Microsoft.Compute/virtualMachines",
		"exact_metric":9007199254740993,
		"tag_value_fingerprints":{"env":"az-env-marker","owner":"az-owner-marker"}
	}`)
	record, ok := cloudTagEvidenceRecordFromRow(cloud.AzureTagObservationFactKind, armID, payload)
	if !ok {
		t.Fatal("cloudTagEvidenceRecordFromRow() ok = false, want true")
	}
	if got := record.TagValueFingerprints["env"]; got != "az-env-marker" {
		t.Fatalf("TagValueFingerprints[env] = %q, want az-env-marker", got)
	}
	if got := record.TagValueFingerprints["owner"]; got != "az-owner-marker" {
		t.Fatalf("TagValueFingerprints[owner] = %q, want az-owner-marker", got)
	}
}

// TestListRunningScannerImageFactsPreservesExactInt64 proves a running
// scanner image fact payload integer above 2^53 stays exact in the
// returned envelope payload map.
func TestListRunningScannerImageFactsPreservesExactInt64(t *testing.T) {
	t.Parallel()

	const wantMetric int64 = 9007199254740993
	rows := &fake.Rows{Data: [][]any{{
		"fact-1", "scope-1", "gen-1", "aws_resource", []byte(`{"exact_metric":9007199254740993}`),
	}}}
	store := FactStore{database: exactScannerExecQueryer{rows: rows}}
	out, err := store.ListRunningScannerImageFactsPage(context.Background(), "", 10)
	if err != nil {
		t.Fatalf("ListRunningScannerImageFactsPage() error = %v", err)
	}
	if len(out) != 1 {
		t.Fatalf("ListRunningScannerImageFactsPage() = %d facts, want 1", len(out))
	}
	if got, ok := out[0].Payload["exact_metric"].(int64); !ok || got != wantMetric {
		t.Fatalf("Payload[exact_metric] = %T(%v), want int64(%d)",
			out[0].Payload["exact_metric"], out[0].Payload["exact_metric"], wantMetric)
	}
}

// TestCloudInventoryRecordPreservesExactInt64APIKeyCount proves an AppSync
// api_key_count above 2^53 renders exactly through the allowlist scalar
// string coercion (the int64 arm) instead of float64 rounding.
func TestCloudInventoryRecordPreservesExactInt64APIKeyCount(t *testing.T) {
	t.Parallel()

	arn := "arn:aws:appsync:us-east-1:000000000000:apis/api-orders"
	payload := []byte(`{
		"arn":"` + arn + `",
		"resource_type":"aws_appsync_graphql_api",
		"account_id":"000000000000",
		"resource_id":"api-orders",
		"region":"us-east-1",
		"attributes":{"api_key_count":9007199254740993}
	}`)
	record, ok := cloudInventoryRecordFromRow(cloud.AWSResourceFactKind, arn, payload)
	if !ok {
		t.Fatal("cloudInventoryRecordFromRow() ok = false, want true")
	}
	if got, want := record.Attributes["api_key_count"], "9007199254740993"; got != want {
		t.Fatalf("api_key_count = %#v, want %q", got, want)
	}
}

// TestWriteVulnerabilitySuppressionFactsPreservesExactInt64 proves the
// payload decode on the suppression persistence path keeps a >2^53 integer
// exact in the upserted fact payload JSON instead of the float64 rounding.
func TestWriteVulnerabilitySuppressionFactsPreservesExactInt64(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{"fact-accepted"}}},
	}}
	tx, err := database.BeginReadOnlyRepeatableRead(ctx)
	if err != nil {
		t.Fatalf("BeginReadOnlyRepeatableRead() error = %v", err)
	}
	payloads := map[string]json.RawMessage{
		"key-1": json.RawMessage(`{"exact_metric":9007199254740993}`),
	}
	observedAt := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	if err := writeVulnerabilitySuppressionFacts(ctx, tx, "gen-1", payloads, observedAt); err != nil {
		t.Fatalf("writeVulnerabilitySuppressionFacts() error = %v", err)
	}
	found := false
	for _, query := range database.Queries {
		for _, arg := range query.Args {
			var text string
			switch value := arg.(type) {
			case string:
				text = value
			case []byte:
				text = string(value)
			default:
				continue
			}
			if strings.Contains(text, "9007199254740993") {
				found = true
			}
			if strings.Contains(text, "9007199254740992") || strings.Contains(text, "e+15") {
				t.Fatalf("persisted payload arg = %s, want exact digits", text)
			}
		}
	}
	if !found {
		t.Fatalf("queries = %+v, want one payload arg with exact digits 9007199254740993", database.Queries)
	}
}

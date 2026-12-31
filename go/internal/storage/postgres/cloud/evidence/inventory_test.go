// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercloudinventory "github.com/eshu-hq/eshu/go/internal/reducer/cloud/inventory"
)

// TestPostgresCloudInventoryEvidenceLoaderMapsProviderSourceFacts proves the
// loader reads the three provider inventory source fact kinds for one scope
// generation and maps each provider payload into the shared admission record
// shape with the correct raw identity, resource type, and observed source layer.
func TestPostgresCloudInventoryEvidenceLoaderMapsProviderSourceFacts(t *testing.T) {
	t.Parallel()

	const (
		scopeID      = "cloud:tenant-1"
		generationID = "gen-1"
	)
	awsARN := "arn:aws:s3:::managed-bucket"
	gcpName := "//compute.googleapis.com/projects/p/zones/z/instances/i"
	azureID := "/subscriptions/sub-1/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/vm"

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				{cloud.AWSResourceFactKind, awsARN, []byte(`{
					"arn":"` + awsARN + `",
					"resource_type":"aws_s3_bucket",
					"account_id":"111111111111",
					"resource_id":"managed-bucket",
					"region":"us-east-1"
				}`)},
				{cloud.GCPCloudResourceFactKind, gcpName, []byte(`{
					"full_resource_name":"` + gcpName + `",
					"asset_type":"compute.googleapis.com/Instance"
				}`)},
				{cloud.AzureCloudResourceFactKind, azureID, []byte(`{
					"arm_resource_id":"` + azureID + `",
					"resource_type":"microsoft.compute/virtualmachines",
					"subscription_id":"11111111-2222-3333-4444-555555555555",
					"location":"eastus"
				}`)},
			}},
		},
	}

	loader := PostgresCloudInventoryEvidenceLoader{DB: db}

	records, err := loader.LoadCloudInventoryEvidence(context.Background(), scopeID, generationID)
	if err != nil {
		t.Fatalf("LoadCloudInventoryEvidence() error = %v, want nil", err)
	}
	if got, want := len(records), 3; got != want {
		t.Fatalf("len(records) = %d, want %d", got, want)
	}

	byProvider := make(map[string]reducercloudinventory.CloudInventoryRecord, len(records))
	for _, record := range records {
		byProvider[record.Provider] = record
		if record.SourceLayer != reducercloudinventory.SourceLayerObserved {
			t.Fatalf("provider %q source layer = %q, want observed", record.Provider, record.SourceLayer)
		}
	}

	aws := byProvider["aws"]
	if aws.FactKind != cloud.AWSResourceFactKind || aws.RawIdentity != awsARN || aws.ResourceType != "aws_s3_bucket" {
		t.Fatalf("aws record = %#v", aws)
	}
	gcp := byProvider["gcp"]
	if gcp.FactKind != cloud.GCPCloudResourceFactKind || gcp.RawIdentity != gcpName || gcp.ResourceType != "compute.googleapis.com/Instance" {
		t.Fatalf("gcp record = %#v", gcp)
	}
	azure := byProvider["azure"]
	if azure.FactKind != cloud.AzureCloudResourceFactKind || azure.RawIdentity != azureID || azure.ResourceType != "microsoft.compute/virtualmachines" {
		t.Fatalf("azure record = %#v", azure)
	}

	if got, want := len(db.queries), 1; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
	q := db.queries[0]
	if got, want := q.args[0], scopeID; got != want {
		t.Fatalf("scope arg = %v, want %v", got, want)
	}
	if got, want := q.args[1], generationID; got != want {
		t.Fatalf("generation arg = %v, want %v", got, want)
	}
	// The load must be bound to scope_id and generation_id so a stale generation
	// cannot leak rows into a newer admission.
	if !strings.Contains(q.query, "scope_id = $1") || !strings.Contains(q.query, "generation_id = $2") {
		t.Fatalf("query is not bound to scope+generation:\n%s", q.query)
	}
	for _, kind := range []string{
		cloud.AWSResourceFactKind,
		cloud.GCPCloudResourceFactKind,
		cloud.AzureCloudResourceFactKind,
	} {
		if !strings.Contains(q.query, kind) {
			t.Fatalf("query missing source fact kind %q:\n%s", kind, q.query)
		}
	}
	// Active facts only: tombstones must be excluded from canonical admission.
	if !strings.Contains(q.query, "is_tombstone = FALSE") {
		t.Fatalf("query does not exclude tombstones:\n%s", q.query)
	}
}

// TestPostgresCloudInventoryEvidenceLoaderSkipsBlankAndMalformedRows proves the
// loader drops rows with a blank raw identity or undecodable payload rather than
// emitting an empty-identity record that would resolve to a non-admitted outcome
// it cannot key. Blank/malformed provider evidence is a collector defect, not
// canonical truth, so it is skipped at load time and never reaches admission.
func TestPostgresCloudInventoryEvidenceLoaderSkipsBlankAndMalformedRows(t *testing.T) {
	t.Parallel()

	awsARN := "arn:aws:s3:::ok"
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				{cloud.AWSResourceFactKind, awsARN, []byte(`{"arn":"` + awsARN + `","resource_type":"aws_s3_bucket","account_id":"111111111111","resource_id":"ok","region":"us-east-1"}`)},
				// Blank raw identity: dropped.
				{cloud.GCPCloudResourceFactKind, "", []byte(`{"full_resource_name":"","asset_type":"x"}`)},
				// Undecodable payload: dropped.
				{cloud.AzureCloudResourceFactKind, "x", []byte(`{not json`)},
			}},
		},
	}

	loader := PostgresCloudInventoryEvidenceLoader{DB: db}

	records, err := loader.LoadCloudInventoryEvidence(context.Background(), "cloud:tenant-1", "gen-1")
	if err != nil {
		t.Fatalf("LoadCloudInventoryEvidence() error = %v, want nil", err)
	}
	if got, want := len(records), 1; got != want {
		t.Fatalf("len(records) = %d, want %d", got, want)
	}
	if records[0].RawIdentity != awsARN {
		t.Fatalf("records[0] = %#v, want only the aws record", records[0])
	}
}

// TestPostgresCloudInventoryEvidenceLoaderKeysRawIdentityPerProvider proves the
// per-fact-kind raw-identity selection: an aws_resource row whose own arn is
// blank is dropped even if the payload carries a stray foreign provider key, so
// one provider's key can never supply a raw identity for a different provider
// and resolve into the wrong keyspace. The fake mirrors the production SQL by
// only returning a non-null raw identity for the matching provider key; this
// test asserts the loader does not resurrect a foreign key on its own.
func TestPostgresCloudInventoryEvidenceLoaderKeysRawIdentityPerProvider(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				// Production SQL returns raw_identity NULL for this row because the
				// aws CASE branch reads only arn, which is blank. A NULL scanned as
				// *string is impossible here, so the fake returns the empty string
				// the loader must reject.
				{cloud.AWSResourceFactKind, "", []byte(`{
					"arn":"",
					"full_resource_name":"//compute.googleapis.com/projects/p/zones/z/instances/i",
					"resource_type":"aws_s3_bucket"
				}`)},
			}},
		},
	}

	loader := PostgresCloudInventoryEvidenceLoader{DB: db}
	records, err := loader.LoadCloudInventoryEvidence(context.Background(), "cloud:tenant-1", "gen-1")
	if err != nil {
		t.Fatalf("LoadCloudInventoryEvidence() error = %v, want nil", err)
	}
	if len(records) != 0 {
		t.Fatalf("len(records) = %d, want 0 (blank aws arn must not borrow a foreign key)", len(records))
	}
	// The SQL must read aws raw identity strictly from arn, not from a blind
	// COALESCE across provider keys.
	q := db.queries[0]
	if strings.Contains(q.query, "COALESCE(") {
		t.Fatalf("raw identity must be selected per fact kind, not via COALESCE across providers:\n%s", q.query)
	}
	for _, branch := range []string{
		"WHEN 'aws_resource'",
		"WHEN 'gcp_cloud_resource'",
		"WHEN 'azure_cloud_resource'",
		"WHEN 'cloudflare_zone'",
		"WHEN 'cloudflare_dns_record'",
		"WHEN 'cloudflare_waf_ruleset'",
		"WHEN 'cloudflare_zero_trust_tunnel'",
		"WHEN 'cloudflare_access_app'",
		"WHEN 'cloudflare_logpush_job'",
	} {
		if !strings.Contains(q.query, branch) {
			t.Fatalf("query missing per-fact-kind branch %q:\n%s", branch, q.query)
		}
	}
}

// TestPostgresCloudInventoryEvidenceLoaderEmptyGeneration proves an empty
// generation yields no records and no error so an empty scan does not fabricate
// canonical identities.
func TestPostgresCloudInventoryEvidenceLoaderEmptyGeneration(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{}}}}
	loader := PostgresCloudInventoryEvidenceLoader{DB: db}

	records, err := loader.LoadCloudInventoryEvidence(context.Background(), "cloud:tenant-1", "gen-1")
	if err != nil {
		t.Fatalf("LoadCloudInventoryEvidence() error = %v, want nil", err)
	}
	if len(records) != 0 {
		t.Fatalf("len(records) = %d, want 0", len(records))
	}
}

// TestPostgresCloudInventoryEvidenceLoaderRejectsBlankScopeOrGeneration proves
// the loader refuses a blank scope or generation rather than issuing an
// unbounded scan across every generation.
func TestPostgresCloudInventoryEvidenceLoaderRejectsBlankScopeOrGeneration(t *testing.T) {
	t.Parallel()

	loader := PostgresCloudInventoryEvidenceLoader{DB: &fakeExecQueryer{}}
	if _, err := loader.LoadCloudInventoryEvidence(context.Background(), "  ", "gen-1"); err == nil {
		t.Fatal("LoadCloudInventoryEvidence() with blank scope error = nil, want error")
	}
	if _, err := loader.LoadCloudInventoryEvidence(context.Background(), "cloud:tenant-1", "  "); err == nil {
		t.Fatal("LoadCloudInventoryEvidence() with blank generation error = nil, want error")
	}
}

// TestPostgresCloudInventoryEvidenceLoaderRequiresDB proves a nil database is a
// programmer error surfaced as an error rather than a panic.
func TestPostgresCloudInventoryEvidenceLoaderRequiresDB(t *testing.T) {
	t.Parallel()

	loader := PostgresCloudInventoryEvidenceLoader{}
	if _, err := loader.LoadCloudInventoryEvidence(context.Background(), "cloud:tenant-1", "gen-1"); err == nil {
		t.Fatal("LoadCloudInventoryEvidence() with nil DB error = nil, want error")
	}
}

// TestBoundedCloudInventoryAttributesKeepsBoundedValues proves the helper keeps
// string, bool, float64, and []string values under the 64-key cap, and drops a
// nested map value so nested content never leaks into the read model.
func TestBoundedCloudInventoryAttributesKeepsBoundedValues(t *testing.T) {
	t.Parallel()

	raw := map[string]any{
		"table_type":         "TABLE",
		"schema_field_count": float64(12),
		"partitioned":        true,
		"clustering_fields":  []any{"project_id", "date"},
		"nested_map":         map[string]any{"should": "be_dropped"},
		"":                   "blank_key_dropped",
	}

	out := boundedCloudInventoryAttributes(raw)
	if out == nil {
		t.Fatal("boundedCloudInventoryAttributes() = nil, want non-nil map")
	}
	if got, want := out["table_type"], "TABLE"; got != want {
		t.Fatalf("table_type = %#v, want %q", got, want)
	}
	if got, want := out["schema_field_count"], float64(12); got != want {
		t.Fatalf("schema_field_count = %#v, want %v", got, want)
	}
	if got, want := out["partitioned"], true; got != want {
		t.Fatalf("partitioned = %#v, want %v", got, want)
	}
	fields, ok := out["clustering_fields"].([]string)
	if !ok || len(fields) != 2 || fields[0] != "project_id" || fields[1] != "date" {
		t.Fatalf("clustering_fields = %#v, want [project_id date]", out["clustering_fields"])
	}
	if _, present := out["nested_map"]; present {
		t.Fatalf("nested_map must be dropped, got %#v", out["nested_map"])
	}
	if _, present := out[""]; present {
		t.Fatal("blank key must be dropped")
	}
}

// TestBoundedCloudInventoryAttributesDropsNestedMap is the negative test: if
// bounding is removed and nested maps are allowed through, the test fails. This
// guards against regression where a malformed payload leaks structured content.
func TestBoundedCloudInventoryAttributesDropsNestedMap(t *testing.T) {
	t.Parallel()

	raw := map[string]any{
		"should_survive": "yes",
		"nested":         map[string]any{"inner": "secret"},
	}

	out := boundedCloudInventoryAttributes(raw)
	if _, present := out["nested"]; present {
		t.Fatalf("nested map leaked through bounding: %#v", out["nested"])
	}
	// Confirm the safe key still survives.
	if out["should_survive"] != "yes" {
		t.Fatalf("should_survive = %#v, want yes", out["should_survive"])
	}
}

// TestBoundedCloudInventoryAttributesCapAt64Keys proves the 64-key cap is
// enforced so over-cap keys are not passed to the read model.
func TestBoundedCloudInventoryAttributesCapAt64Keys(t *testing.T) {
	t.Parallel()

	raw := make(map[string]any, 100)
	for i := 0; i < 100; i++ {
		raw[strings.Repeat("k", i+1)] = "v"
	}

	out := boundedCloudInventoryAttributes(raw)
	if len(out) > 64 {
		t.Fatalf("len(out) = %d, want <= 64", len(out))
	}
}

// TestBoundedCloudInventoryAttributesNilAndEmptyReturnNil proves nil and empty
// inputs produce nil output so the admission record carries no attributes field.
func TestBoundedCloudInventoryAttributesNilAndEmptyReturnNil(t *testing.T) {
	t.Parallel()

	if got := boundedCloudInventoryAttributes(nil); got != nil {
		t.Fatalf("nil input: got %#v, want nil", got)
	}
	if got := boundedCloudInventoryAttributes(map[string]any{}); got != nil {
		t.Fatalf("empty map input: got %#v, want nil", got)
	}
	if got := boundedCloudInventoryAttributes("not a map"); got != nil {
		t.Fatalf("string input: got %#v, want nil", got)
	}
}

// TestCloudInventoryRecordFromRowExtractsAttributes proves the loader extracts
// the attributes map from a GCP fact payload and bounds it.
func TestCloudInventoryRecordFromRowExtractsAttributes(t *testing.T) {
	t.Parallel()

	gcpName := "//bigquery.googleapis.com/projects/p/datasets/d/tables/t"
	payload := []byte(`{
		"full_resource_name":"` + gcpName + `",
		"asset_type":"bigquery.googleapis.com/Table",
		"attributes":{
			"table_type":"TABLE",
			"schema_field_count":5,
			"nested_drop":{"should":"be_dropped"}
		}
	}`)

	record, ok := cloudInventoryRecordFromRow(cloud.GCPCloudResourceFactKind, gcpName, payload)
	if !ok {
		t.Fatal("cloudInventoryRecordFromRow() ok = false, want true")
	}
	if record.Attributes == nil {
		t.Fatal("Attributes = nil, want non-nil")
	}
	if record.Attributes["table_type"] != "TABLE" {
		t.Fatalf("Attributes[table_type] = %#v, want TABLE", record.Attributes["table_type"])
	}
	if _, present := record.Attributes["nested_drop"]; present {
		t.Fatalf("nested map must be dropped: %#v", record.Attributes["nested_drop"])
	}
}

// TestCloudInventoryRecordFromRowNoAttributesYieldsNilAttributes proves that a
// GCP payload without an attributes key yields nil Attributes on the record.
func TestCloudInventoryRecordFromRowNoAttributesYieldsNilAttributes(t *testing.T) {
	t.Parallel()

	gcpName := "//compute.googleapis.com/projects/p/zones/z/instances/i"
	payload := []byte(`{"full_resource_name":"` + gcpName + `","asset_type":"compute.googleapis.com/Instance"}`)

	record, ok := cloudInventoryRecordFromRow(cloud.GCPCloudResourceFactKind, gcpName, payload)
	if !ok {
		t.Fatal("cloudInventoryRecordFromRow() ok = false, want true")
	}
	if record.Attributes != nil {
		t.Fatalf("Attributes = %#v, want nil for payload with no attributes key", record.Attributes)
	}
}

func TestPostgresCloudInventoryEvidenceLoaderMapsCloudflareFacts(t *testing.T) {
	t.Parallel()

	const (
		scopeID      = "cloudflare:cf-acct-1:global"
		generationID = "gen-cf-1"
		accountID    = "cf-acct-1"
	)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				{cloud.CloudflareZoneFactKind, "cloudflare:" + accountID + ":global:cloudflare_zone:zone-1", []byte(`{
					"account_id":"` + accountID + `",
					"zone_id":"zone-1",
					"zone_name":"example.com",
					"status":"active",
					"tls_mode":"strict"
				}`)},
				{cloud.CloudflareDNSRecordFactKind, "cloudflare:" + accountID + ":global:cloudflare_dns_record:zone-1/rec-1", []byte(`{
					"account_id":"` + accountID + `",
					"zone_id":"zone-1",
					"record_id":"rec-1",
					"record_name":"app.example.com",
					"normalized_record_name":"app.example.com",
					"record_type":"CNAME",
					"proxied":true,
					"target":"alb.us-east-1.elb.amazonaws.com"
				}`)},
				{cloud.CloudflareWAFRulesetFactKind, "cloudflare:" + accountID + ":global:cloudflare_waf_ruleset:rs-1", []byte(`{
					"account_id":"` + accountID + `",
					"ruleset_id":"rs-1",
					"name":"default",
					"kind":"managed",
					"phase":"http_request_firewall_managed"
				}`)},
				{cloud.CloudflareZeroTrustTunnelFactKind, "cloudflare:" + accountID + ":global:cloudflare_zero_trust_tunnel:tun-1", []byte(`{
					"account_id":"` + accountID + `",
					"tunnel_id":"tun-1",
					"name":"prod-tunnel",
					"status":"healthy"
				}`)},
				{cloud.CloudflareAccessAppFactKind, "cloudflare:" + accountID + ":global:cloudflare_access_app:app-1", []byte(`{
					"account_id":"` + accountID + `",
					"app_id":"app-1",
					"name":"Portal",
					"app_type":"self_hosted",
					"domain":"portal.example.com"
				}`)},
				{cloud.CloudflareLogpushJobFactKind, "cloudflare:" + accountID + ":global:cloudflare_logpush_job:job-1", []byte(`{
					"account_id":"` + accountID + `",
					"job_id":"job-1",
					"dataset":"http_requests",
					"enabled":true,
					"destination_scheme":"s3"
				}`)},
			}},
		},
	}

	loader := PostgresCloudInventoryEvidenceLoader{DB: db}
	records, err := loader.LoadCloudInventoryEvidence(context.Background(), scopeID, generationID)
	if err != nil {
		t.Fatalf("LoadCloudInventoryEvidence() error = %v, want nil", err)
	}
	if got, want := len(records), 6; got != want {
		t.Fatalf("len(records) = %d, want %d", got, want)
	}
	byKind := make(map[string]reducercloudinventory.CloudInventoryRecord, len(records))
	for _, r := range records {
		byKind[r.FactKind] = r
		if r.Provider != "cloudflare" {
			t.Fatalf("kind %q provider = %q, want cloudflare", r.FactKind, r.Provider)
		}
		if r.AccountID != accountID {
			t.Fatalf("kind %q account_id = %q, want %q", r.FactKind, r.AccountID, accountID)
		}
		if r.SourceLayer != reducercloudinventory.SourceLayerObserved {
			t.Fatalf("kind %q source layer = %q, want observed", r.FactKind, r.SourceLayer)
		}
		if r.Attributes != nil {
			t.Fatalf("kind %q attributes = %#v, want closed nil allowlist", r.FactKind, r.Attributes)
		}
	}
	if got, want := byKind[cloud.CloudflareZoneFactKind].ResourceType, cloud.CloudflareZoneFactKind; got != want {
		t.Fatalf("zone resource_type = %q, want %q", got, want)
	}
	if got, want := byKind[cloud.CloudflareDNSRecordFactKind].RawIdentity, "cloudflare:"+accountID+":global:cloudflare_dns_record:zone-1/rec-1"; got != want {
		t.Fatalf("dns raw_identity = %q, want %q", got, want)
	}
	if got, want := byKind[cloud.CloudflareWAFRulesetFactKind].ResourceType, cloud.CloudflareWAFRulesetFactKind; got != want {
		t.Fatalf("waf resource_type = %q, want %q", got, want)
	}
	if got, want := byKind[cloud.CloudflareZeroTrustTunnelFactKind].RawIdentity, "cloudflare:"+accountID+":global:cloudflare_zero_trust_tunnel:tun-1"; got != want {
		t.Fatalf("tunnel raw_identity = %q, want %q", got, want)
	}
	if got, want := byKind[cloud.CloudflareAccessAppFactKind].RawIdentity, "cloudflare:"+accountID+":global:cloudflare_access_app:app-1"; got != want {
		t.Fatalf("access_app raw_identity = %q, want %q", got, want)
	}
	if got, want := byKind[cloud.CloudflareLogpushJobFactKind].RawIdentity, "cloudflare:"+accountID+":global:cloudflare_logpush_job:job-1"; got != want {
		t.Fatalf("logpush_job raw_identity = %q, want %q", got, want)
	}
	for _, k := range []string{
		cloud.CloudflareZoneFactKind,
		cloud.CloudflareDNSRecordFactKind,
		cloud.CloudflareWAFRulesetFactKind,
		cloud.CloudflareZeroTrustTunnelFactKind,
		cloud.CloudflareAccessAppFactKind,
		cloud.CloudflareLogpushJobFactKind,
	} {
		if !strings.Contains(db.queries[0].query, k) {
			t.Fatalf("query missing Cloudflare source kind %q", k)
		}
	}
}

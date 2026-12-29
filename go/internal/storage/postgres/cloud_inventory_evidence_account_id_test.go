// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"testing"

	contractcloudinventory "github.com/eshu-hq/eshu/go/internal/contract/cloud/inventory"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercloudinventory "github.com/eshu-hq/eshu/go/internal/reducer/cloudinventory"
)

// TestPostgresCloudInventoryEvidenceLoaderExtractsPerProviderAccountID is the
// #5238 per-provider regression: the loader must read each provider's own raw
// account/tenant identifier straight from the source fact's required identity
// field -- aws_resource.account_id, gcp_cloud_resource.project_id,
// azure_cloud_resource.subscription_id (sdk/go/factschema/{aws,gcp,azure}/v1)
// -- into CloudInventoryRecord.AccountID. This is the field the shared
// admission path (go/internal/reducer/cloudinventory/cloud_inventory_admission.go) persists
// onto the canonical reducer_cloud_resource_identity payload as a uniform
// "account_id" key, which the readback's account_id/project_id/subscription_id
// selectors filter directly (go/internal/query/cloud_inventory_read_model.go).
// Before this fix GCP and Azure had no path to that value at all: the readback
// compared the caller's alias value against the derived, opaque scope_id
// instead, which never equals the raw project/subscription number.
func TestPostgresCloudInventoryEvidenceLoaderExtractsPerProviderAccountID(t *testing.T) {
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
					"asset_type":"compute.googleapis.com/Instance",
					"project_id":"synthetic-gcp-project"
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
	}

	if got, want := byProvider["aws"].AccountID, "111111111111"; got != want {
		t.Fatalf("aws AccountID = %q, want %q", got, want)
	}
	if got, want := byProvider["gcp"].AccountID, "synthetic-gcp-project"; got != want {
		t.Fatalf("gcp AccountID = %q, want %q", got, want)
	}
	if got, want := byProvider["azure"].AccountID, "11111111-2222-3333-4444-555555555555"; got != want {
		t.Fatalf("azure AccountID = %q, want %q", got, want)
	}
}

// TestPostgresCloudInventoryEvidenceLoaderRejectsMalformedRequiredIdentityForAWSAndAzure
// is the #5881 review follow-up: AWS account_id and Azure subscription_id are
// REQUIRED, non-optional identity fields in their typed factschema contract
// (sdk/go/factschema/{aws,azure}/v1), unlike GCP's genuinely optional
// project_id. A fact missing the field entirely, or carrying a non-string
// JSON value where the typed struct expects a string, must be REJECTED --
// dropped from the returned records, exactly like any other malformed row
// this loader already drops -- by routing identity resolution through
// factschema.DecodeAWSResource/DecodeAzureCloudResource. The prior raw
// map[string]any + coerceJSONString lookup would have silently tolerated
// every one of these shapes instead (nil -> "", a JSON number -> its
// fmt.Sprint form, a bool -> "true"/"false"), which would undermine the
// #5238 rollout-gap signal's correctness argument: it depends on AWS
// account_id and Azure subscription_id being structurally impossible to
// admit blank (cloud_inventory_rollout_signal.go).
func TestPostgresCloudInventoryEvidenceLoaderRejectsMalformedRequiredIdentityForAWSAndAzure(t *testing.T) {
	t.Parallel()

	awsMissingAccountID := "arn:aws:s3:::missing-account-id"
	awsNonStringAccountID := "arn:aws:s3:::non-string-account-id"
	azureMissingSubscriptionID := "/subscriptions/sub-1/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/missing-sub"
	azureNonStringSubscriptionID := "/subscriptions/sub-1/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/non-string-sub"

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				// account_id entirely absent; every OTHER required field present, so
				// only the missing identity field can explain the rejection.
				{cloud.AWSResourceFactKind, awsMissingAccountID, []byte(`{
					"arn":"` + awsMissingAccountID + `",
					"resource_type":"aws_s3_bucket",
					"resource_id":"missing-account-id",
					"region":"us-east-1"
				}`)},
				// account_id present but a JSON number, not a string. The old
				// coerceJSONString(123456789012) would have returned "123456789012",
				// silently coercing a malformed type into a plausible-looking value.
				{cloud.AWSResourceFactKind, awsNonStringAccountID, []byte(`{
					"arn":"` + awsNonStringAccountID + `",
					"resource_type":"aws_s3_bucket",
					"resource_id":"non-string-account-id",
					"region":"us-east-1",
					"account_id":123456789012
				}`)},
				// subscription_id entirely absent.
				{cloud.AzureCloudResourceFactKind, azureMissingSubscriptionID, []byte(`{
					"arm_resource_id":"` + azureMissingSubscriptionID + `",
					"resource_type":"microsoft.compute/virtualmachines",
					"location":"eastus"
				}`)},
				// subscription_id present but a JSON bool, not a string. The old
				// coerceJSONString(true) would have returned "true".
				{cloud.AzureCloudResourceFactKind, azureNonStringSubscriptionID, []byte(`{
					"arm_resource_id":"` + azureNonStringSubscriptionID + `",
					"resource_type":"microsoft.compute/virtualmachines",
					"location":"eastus",
					"subscription_id":true
				}`)},
			}},
		},
	}

	loader := PostgresCloudInventoryEvidenceLoader{DB: db}
	records, err := loader.LoadCloudInventoryEvidence(context.Background(), "cloud:tenant-1", "gen-1")
	if err != nil {
		t.Fatalf("LoadCloudInventoryEvidence() error = %v, want nil", err)
	}
	if got, want := len(records), 0; got != want {
		t.Fatalf("len(records) = %d, want %d (every row is malformed and must be dropped, not coerced); records = %#v", got, want, records)
	}
}

// TestGCPProjectIDFromFullResourceNameDerivation pins this loader's local
// gcpProjectIDFromFullResourceName parsing rule: the segment after the FIRST
// literal "projects" segment, or "" when no such segment exists. The storage
// layer keeps its own small implementation instead of importing a collector
// package, so the expected values are stated explicitly per case.
func TestGCPProjectIDFromFullResourceNameDerivation(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"//compute.googleapis.com/projects/p/zones/z/instances/i":    "p",
		"//cloudresourcemanager.googleapis.com/organizations/123456": "",
		"//cloudresourcemanager.googleapis.com/folders/789":          "",
		"":                              "",
		"projects/only-project-segment": "only-project-segment",
		"//bigquery.googleapis.com/projects/proj-a/datasets/d/tables/t":         "proj-a",
		"//storage.googleapis.com/projects/_/buckets/my-bucket":                 "_",
		"//cloudresourcemanager.googleapis.com/projects/host-proj":              "host-proj",
		"//example.com/locations/global/things/x":                               "",
		"//compute.googleapis.com/projects/my-project/zones/us1/instances/vm-1": "my-project",
		// Trailing slash immediately after the project id: the id itself is
		// still a distinct segment before the trailing empty one.
		"//compute.googleapis.com/projects/trailing-project/": "trailing-project",
		// Multiple "projects/" segments in one name: the FIRST occurrence
		// wins, because the loop returns on first match.
		"//storage.googleapis.com/projects/outer-project/buckets/b/projects/inner-project": "outer-project",
		// Empty id immediately after "projects/": a malformed name whose
		// segment right after "projects" is itself empty returns "" rather
		// than panicking or returning a different sentinel.
		"//compute.googleapis.com/projects//zones/z/instances/i": "",
		// Unusual casing: "Projects" (capital P) must NOT match the literal
		// "projects" segment.
		"//compute.googleapis.com/Projects/p/zones/z/instances/i": "",
	}
	for fullResourceName, want := range cases {
		got := gcpProjectIDFromFullResourceName(fullResourceName)
		if got != want {
			t.Errorf("gcpProjectIDFromFullResourceName(%q) = %q, want %q", fullResourceName, got, want)
		}
	}
}

// TestPostgresCloudInventoryEvidenceLoaderGCPBlankProjectIDDerivesFromFullResourceName
// is the #5238 GCP-specific fix: a resource whose gcp_cloud_resource payload
// carries project_id="" (the collector's documented "always emitted but may be
// empty" case -- sdk/go/factschema/gcp/v1/resource.go) but whose
// full_resource_name DOES embed a "projects/<id>" segment must still resolve a
// non-blank AccountID via the fallback, matching what the collector's own
// emission-time "projects/<id>" segment derivation would have produced.
// Without this, a resource the collector's own derivation would
// have identified vanishes from every project_id-filtered read while still
// appearing under an unscoped provider=gcp read -- a real, closable gap, not
// the genuine org/folder exclusion the next test documents.
func TestPostgresCloudInventoryEvidenceLoaderGCPBlankProjectIDDerivesFromFullResourceName(t *testing.T) {
	t.Parallel()

	gcpName := "//compute.googleapis.com/projects/derivable-project/zones/z/instances/i"
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				{cloud.GCPCloudResourceFactKind, gcpName, []byte(`{
					"full_resource_name":"` + gcpName + `",
					"asset_type":"compute.googleapis.com/Instance",
					"project_id":""
				}`)},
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
	if got, want := records[0].AccountID, "derivable-project"; got != want {
		t.Fatalf("AccountID = %q, want %q derived from full_resource_name", got, want)
	}
}

// TestPostgresCloudInventoryEvidenceLoaderGCPBlankProjectIDWithNoDerivableSegment
// is the documented residual gap: an organization- or folder-level Cloud Asset
// Inventory asset has NO project by definition -- its full_resource_name
// carries no "projects/<id>" segment at all, so there is nothing to derive.
// AccountID correctly stays blank; this resource is genuinely absent from
// every project_id-filtered read (though still visible under an unscoped
// provider=gcp read -- proven end to end at the query layer by
// TestCloudInventoryHandlerGCPBlankProjectIDExcludedFromFilterButVisibleUnscoped
// in go/internal/query/cloud_inventory_account_alias_test.go).
func TestPostgresCloudInventoryEvidenceLoaderGCPBlankProjectIDWithNoDerivableSegment(t *testing.T) {
	t.Parallel()

	gcpName := "//cloudresourcemanager.googleapis.com/organizations/123456"
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				{cloud.GCPCloudResourceFactKind, gcpName, []byte(`{
					"full_resource_name":"` + gcpName + `",
					"asset_type":"cloudresourcemanager.googleapis.com/Organization",
					"project_id":""
				}`)},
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
	if got, want := records[0].AccountID, ""; got != want {
		t.Fatalf("AccountID = %q, want empty string for an org-level asset with no derivable project segment", got)
	}
}

func TestCloudInventoryRecordFromRowValidatesCloudflareAccessAppAndLogpushSchemas(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		factKind string
		rawID    string
		payload  string
		wantOK   bool
	}{
		{
			name:     "valid access app",
			factKind: cloud.CloudflareAccessAppFactKind,
			rawID:    "cloudflare:cf-acct-1:global:cloudflare_access_app:app-1",
			payload:  `{"account_id":"cf-acct-1","app_id":"app-1","name":"Portal","app_type":"self_hosted"}`,
			wantOK:   true,
		},
		{
			name:     "access app numeric account_id rejected",
			factKind: cloud.CloudflareAccessAppFactKind,
			rawID:    "cloudflare:123:global:cloudflare_access_app:app-1",
			payload:  `{"account_id":123,"app_id":"app-1","name":"Portal","app_type":"self_hosted"}`,
			wantOK:   false,
		},
		{
			name:     "access app missing app_type rejected",
			factKind: cloud.CloudflareAccessAppFactKind,
			rawID:    "cloudflare:cf-acct-1:global:cloudflare_access_app:app-1",
			payload:  `{"account_id":"cf-acct-1","app_id":"app-1","name":"Portal"}`,
			wantOK:   false,
		},
		{
			name:     "valid logpush job",
			factKind: cloud.CloudflareLogpushJobFactKind,
			rawID:    "cloudflare:cf-acct-1:global:cloudflare_logpush_job:job-1",
			payload:  `{"account_id":"cf-acct-1","job_id":"job-1","dataset":"http_requests","enabled":true,"destination_scheme":"s3"}`,
			wantOK:   true,
		},
		{
			name:     "logpush job numeric account_id rejected",
			factKind: cloud.CloudflareLogpushJobFactKind,
			rawID:    "cloudflare:123:global:cloudflare_logpush_job:job-1",
			payload:  `{"account_id":123,"job_id":"job-1","dataset":"http_requests","enabled":true,"destination_scheme":"s3"}`,
			wantOK:   false,
		},
		{
			name:     "logpush job missing dataset rejected",
			factKind: cloud.CloudflareLogpushJobFactKind,
			rawID:    "cloudflare:cf-acct-1:global:cloudflare_logpush_job:job-1",
			payload:  `{"account_id":"cf-acct-1","job_id":"job-1","enabled":true,"destination_scheme":"s3"}`,
			wantOK:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			record, ok := cloudInventoryRecordFromRow(tc.factKind, tc.rawID, []byte(tc.payload))
			if ok != tc.wantOK {
				t.Fatalf("cloudInventoryRecordFromRow(%s) ok = %t, want %t (record=%#v)", tc.factKind, ok, tc.wantOK, record)
			}
		})
	}
}

// TestCloudInventoryRecordFromRowRejectsUnknownFactKind pins the closed
// source-kind gate in cloudInventoryRecordFromRow: a row whose fact kind has
// no provider mapping must report ok=false so the loader never admits
// evidence it cannot key.
func TestCloudInventoryRecordFromRowRejectsUnknownFactKind(t *testing.T) {
	t.Parallel()

	if _, ok := cloudInventoryRecordFromRow("not_a_source_kind", "arn:aws:ec2:us-east-1:123456789012:instance/i-0123", nil); ok {
		t.Fatal("cloudInventoryRecordFromRow() ok = true for an unknown fact kind, want false")
	}
}

// TestAppendTerraformOriginEvidenceReservesOriginFanoutCapacity pins the
// pre-sized capacity of the origin-emission buffer: one observed record plus
// up to two emitted records (applied state, then declared config) per unique
// state match. The *2 fan-out factor is what the buffer is sized for, so a
// /2 mutant must fail this test.
func TestAppendTerraformOriginEvidenceReservesOriginFanoutCapacity(t *testing.T) {
	t.Parallel()

	const arn = "arn:aws:ec2:us-east-1:123456789012:instance/i-0123456789abcdef0"
	loader := PostgresCloudInventoryEvidenceLoader{
		DB: &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				{rows: [][]any{
					{arn, "tfstate-scope", "tfstate-gen", "aws_instance.web", "aws_instance", "managed"},
				}},
			},
		},
	}
	records := []reducercloudinventory.CloudInventoryRecord{{
		Provider:     contractcloudinventory.ProviderAWS,
		FactKind:     cloud.AWSResourceFactKind,
		RawIdentity:  arn,
		ResourceType: "aws_instance",
		AccountID:    "123456789012",
		SourceLayer:  reducercloudinventory.SourceLayerObserved,
	}}

	out, err := loader.appendTerraformOriginEvidence(context.Background(), "scope-1", "gen-1", records)
	if err != nil {
		t.Fatalf("appendTerraformOriginEvidence() error = %v, want nil", err)
	}
	// No ConfigResolver, so only the applied-state record joins the observed
	// one: exactly len(records)+len(unique)*2 capacity with no reallocation.
	if len(out) != 2 {
		t.Fatalf("len(out) = %d, want 2 (observed plus applied)", len(out))
	}
	if cap(out) != 3 {
		t.Fatalf("cap(out) = %d, want 3 (one observed plus two slots per unique match)", cap(out))
	}
	if out[1].SourceLayer != reducercloudinventory.SourceLayerApplied || out[1].RawIdentity != arn {
		t.Fatalf("applied record = %#v, want the applied layer for %q", out[1], arn)
	}
}

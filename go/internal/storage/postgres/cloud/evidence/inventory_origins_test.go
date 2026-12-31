// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	cloudinventory "github.com/eshu-hq/eshu/go/internal/contract/cloud/inventory"
	"github.com/eshu-hq/eshu/go/internal/correlation/drift/tfconfigstate"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercloudinventory "github.com/eshu-hq/eshu/go/internal/reducer/cloud/inventory"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	clouddrift "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/drift"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
)

// TestPostgresCloudInventoryEvidenceLoaderPromotesAppliedAndDeclaredOrigins
// proves matched active terraform_state_resource (SourceLayerApplied) and
// matched config TerraformResource (SourceLayerDeclared) fold into
// CloudInventoryAdmissionHandler so management_origin obeys
// declared > applied > observed, while ambiguous multi-state-scope ARN claims
// refuse origin promotion and stay observed.
func TestPostgresCloudInventoryEvidenceLoaderPromotesAppliedAndDeclaredOrigins(t *testing.T) {
	t.Parallel()

	const (
		awsScopeID   = "aws:111111111111:us-east-1:s3"
		awsGen       = "gen-aws-1"
		stateScopeA  = "state_snapshot:s3:backend-a"
		stateGenA    = "gen-state-a"
		stateScopeB  = "state_snapshot:s3:backend-b"
		stateGenB    = "gen-state-b"
		configScope  = "repository:infra"
		configCommit = "commit-1"
		declaredARN  = "arn:aws:s3:::declared-bucket"
		appliedARN   = "arn:aws:s3:::applied-bucket"
		observedARN  = "arn:aws:s3:::observed-bucket"
		ambiguousARN = "arn:aws:s3:::ambiguous-bucket"
	)

	observedRows := [][]any{
		{cloud.AWSResourceFactKind, declaredARN, []byte(`{"arn":"` + declaredARN + `","resource_type":"aws_s3_bucket","account_id":"111111111111","resource_id":"declared-bucket","region":"us-east-1"}`)},
		{cloud.AWSResourceFactKind, appliedARN, []byte(`{"arn":"` + appliedARN + `","resource_type":"aws_s3_bucket","account_id":"111111111111","resource_id":"applied-bucket","region":"us-east-1"}`)},
		{cloud.AWSResourceFactKind, observedARN, []byte(`{"arn":"` + observedARN + `","resource_type":"aws_s3_bucket","account_id":"111111111111","resource_id":"observed-bucket","region":"us-east-1"}`)},
		{cloud.AWSResourceFactKind, ambiguousARN, []byte(`{"arn":"` + ambiguousARN + `","resource_type":"aws_s3_bucket","account_id":"111111111111","resource_id":"ambiguous-bucket","region":"us-east-1"}`)},
	}
	stateMatches := [][]any{
		// declaredARN matches unique active state scope A (address in config).
		{declaredARN, stateScopeA, stateGenA, "aws_s3_bucket.declared", "aws_s3_bucket", "lineage-a"},
		// appliedARN matches unique active state scope B (no config repo resolves it -> stays applied).
		{appliedARN, stateScopeB, stateGenB, "aws_s3_bucket.applied", "aws_s3_bucket", "lineage-b"},
		// ambiguousARN matches BOTH stateScopeA and stateScopeB -> must NOT promote origin.
		{ambiguousARN, stateScopeA, stateGenA, "aws_s3_bucket.ambig_a", "aws_s3_bucket", "lineage-a"},
		{ambiguousARN, stateScopeB, stateGenB, "aws_s3_bucket.ambig_b", "aws_s3_bucket", "lineage-b"},
	}

	db := &fakeExecQueryer{
		execResults: []sql.Result{fakeResultWithRowsAffected{rowsAffected: 4}},
		queryResponses: []queueFakeRows{
			{rows: observedRows},
			{rows: stateMatches},
		},
	}

	loader := PostgresCloudInventoryEvidenceLoader{
		DB:                            db,
		IncludeTerraformStateEvidence: true,
		ConfigResolver: &stubAWSRuntimeDriftConfigResolver{
			anchors: map[string]tfstatebackend.CommitAnchor{
				"s3:backend-a": {ScopeID: configScope, CommitID: configCommit},
			},
		},
		OverlaidConfig: func(_ context.Context, scopeID, generationID string) (tfstate.OverlaidConfig, error) {
			if scopeID != configScope || generationID != configCommit {
				return tfstate.OverlaidConfig{}, nil
			}
			return tfstate.NewOverlaidConfig(map[string]*tfconfigstate.ResourceRow{
				"aws_s3_bucket.declared": {
					Address:      "aws_s3_bucket.declared",
					ResourceType: "aws_s3_bucket",
				},
			}, nil, nil), nil
		},
	}

	handler := reducercloudinventory.CloudInventoryAdmissionHandler{
		EvidenceLoader: loader,
		Writer:         reducercloudinventory.PostgresCloudInventoryAdmissionWriter{DB: db},
	}
	intent := cloudInventoryAdmissionIntent()
	intent.ScopeID = awsScopeID
	intent.GenerationID = awsGen
	if _, err := handler.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}

	if got, want := len(db.queries), 2; got != want {
		t.Fatalf("query count = %d, want %d (observed + migration-180 state ARN lookup)", got, want)
	}
	stateSQL := strings.Join(strings.Fields(db.queries[1].query), " ")
	for _, want := range []string{
		"state_arn_matches AS MATERIALIZED (",
		"CROSS JOIN LATERAL (",
		"fact.fact_kind = 'terraform_state_resource'",
		"btrim(COALESCE(fact.payload->'attributes'->>'arn', '')) <> ''",
		"fact.payload->'attributes'->>'arn' = aws_arn.arn AND (fact.domain_family = 'cloud_infra' OR fact.domain_family IS NULL) OFFSET 0",
		"NULLIF(btrim(state.payload->>'type'), '')",
		"COALESCE(NULLIF(btrim(state.payload->>'mode'), ''), 'managed') = 'managed'",
		"JOIN ingestion_scopes AS scope",
	} {
		if !containsSQLForTest(stateSQL, want) {
			t.Fatalf("cloud inventory state ARN query missing migration-180/fenced fragment %q:\n%s", want, db.queries[1].query)
		}
	}

	rows := decodeCloudInventoryBatchedRows(t, db.execs)
	byARN := make(map[string]map[string]any, len(rows))
	for _, row := range rows {
		payload := cloudInventoryDecodePayload(t, row.payload)
		raw, _ := payload["raw_identity"].(string)
		byARN[raw] = payload
	}

	assertOrigin := func(arn, wantOrigin string, wantDeclared, wantApplied, wantObserved bool) {
		t.Helper()
		payload, ok := byARN[arn]
		if !ok {
			t.Fatalf("missing admitted row for %q", arn)
		}
		if got := payload["management_origin"]; got != wantOrigin {
			t.Fatalf("%s management_origin = %v, want %q", arn, got, wantOrigin)
		}
		if got := payload["has_declared_evidence"]; got != wantDeclared {
			t.Fatalf("%s has_declared_evidence = %v, want %v", arn, got, wantDeclared)
		}
		if got := payload["has_applied_evidence"]; got != wantApplied {
			t.Fatalf("%s has_applied_evidence = %v, want %v", arn, got, wantApplied)
		}
		if got := payload["has_observed_evidence"]; got != wantObserved {
			t.Fatalf("%s has_observed_evidence = %v, want %v", arn, got, wantObserved)
		}
	}

	assertOrigin(declaredARN, "declared", true, true, true)
	assertOrigin(appliedARN, "applied", false, true, true)
	assertOrigin(observedARN, "observed", false, false, true)
	assertOrigin(ambiguousARN, "observed", false, false, true)
}

func TestPostgresCloudInventoryEvidenceLoaderStripsInstanceIndexForDeclaredOrigin(t *testing.T) {
	t.Parallel()

	const (
		awsScopeID   = "aws:111111111111:us-east-1:s3"
		awsGen       = "gen-aws-indexed"
		stateScopeA  = "state_snapshot:s3:backend-indexed"
		stateGenA    = "gen-state-indexed"
		configScope  = "repository:infra-indexed"
		configCommit = "commit-indexed"
	)

	cases := []struct {
		name         string
		arn          string
		stateAddress string
		configKey    string
		wantOrigin   string
		wantDeclared bool
	}{
		{
			name:         "for_each quoted key preserving module count prefix",
			arn:          "arn:aws:s3:::logs-foreach-prod",
			stateAddress: `module.net[0].aws_s3_bucket.logs["prod"]`,
			configKey:    "module.net[0].aws_s3_bucket.logs",
			wantOrigin:   "declared",
			wantDeclared: true,
		},
		{
			name:         "count numeric index",
			arn:          "arn:aws:s3:::logs-count-0",
			stateAddress: "aws_s3_bucket.logs[0]",
			configKey:    "aws_s3_bucket.logs",
			wantOrigin:   "declared",
			wantDeclared: true,
		},
		{
			name:         "collector hashed for_each key suffix preserving dotted module index",
			arn:          "arn:aws:s3:::logs-hashed-key",
			stateAddress: `module.net["a.b"].aws_s3_bucket.logs[key:abc123]`,
			configKey:    `module.net["a.b"].aws_s3_bucket.logs`,
			wantOrigin:   "declared",
			wantDeclared: true,
		},
		{
			name:         "collector count index suffix",
			arn:          "arn:aws:s3:::logs-collector-index",
			stateAddress: "aws_s3_bucket.bucket[index:2]",
			configKey:    "aws_s3_bucket.bucket",
			wantOrigin:   "declared",
			wantDeclared: true,
		},
		{
			name:         "different module instance index must not match",
			arn:          "arn:aws:s3:::logs-wrong-module-idx",
			stateAddress: `module.net[1].aws_s3_bucket.logs["prod"]`,
			configKey:    "module.net[0].aws_s3_bucket.logs",
			wantOrigin:   "applied",
			wantDeclared: false,
		},
	}

	observedRows := make([][]any, 0, len(cases))
	stateMatches := make([][]any, 0, len(cases))
	configRows := make(map[string]*tfconfigstate.ResourceRow, len(cases))
	for _, tc := range cases {
		observedRows = append(observedRows, []any{
			cloud.AWSResourceFactKind,
			tc.arn,
			[]byte(`{"arn":"` + tc.arn + `","resource_type":"aws_s3_bucket","account_id":"111111111111","resource_id":"bucket","region":"us-east-1"}`),
		})
		stateMatches = append(stateMatches, []any{
			tc.arn, stateScopeA, stateGenA, tc.stateAddress, "aws_s3_bucket", "lineage-idx",
		})
		configRows[tc.configKey] = &tfconfigstate.ResourceRow{
			Address:      tc.configKey,
			ResourceType: "aws_s3_bucket",
		}
	}

	db := &fakeExecQueryer{
		execResults: []sql.Result{fakeResultWithRowsAffected{rowsAffected: int64(len(cases))}},
		queryResponses: []queueFakeRows{
			{rows: observedRows},
			{rows: stateMatches},
		},
	}
	loader := PostgresCloudInventoryEvidenceLoader{
		DB:                            db,
		IncludeTerraformStateEvidence: true,
		ConfigResolver: &stubAWSRuntimeDriftConfigResolver{
			anchors: map[string]tfstatebackend.CommitAnchor{
				"s3:backend-indexed": {ScopeID: configScope, CommitID: configCommit},
			},
		},
		OverlaidConfig: func(_ context.Context, scopeID, generationID string) (tfstate.OverlaidConfig, error) {
			if scopeID != configScope || generationID != configCommit {
				return tfstate.OverlaidConfig{}, nil
			}
			return tfstate.NewOverlaidConfig(configRows, nil, nil), nil
		},
	}
	handler := reducercloudinventory.CloudInventoryAdmissionHandler{
		EvidenceLoader: loader,
		Writer:         reducercloudinventory.PostgresCloudInventoryAdmissionWriter{DB: db},
	}
	intent := cloudInventoryAdmissionIntent()
	intent.ScopeID = awsScopeID
	intent.GenerationID = awsGen
	if _, err := handler.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}

	rows := decodeCloudInventoryBatchedRows(t, db.execs)
	byARN := make(map[string]map[string]any, len(rows))
	for _, row := range rows {
		payload := cloudInventoryDecodePayload(t, row.payload)
		raw, _ := payload["raw_identity"].(string)
		byARN[raw] = payload
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload, ok := byARN[tc.arn]
			if !ok {
				t.Fatalf("missing admitted row for %q", tc.arn)
			}
			if got := payload["management_origin"]; got != tc.wantOrigin {
				t.Fatalf("management_origin = %v, want %q", got, tc.wantOrigin)
			}
			if got := payload["has_declared_evidence"]; got != tc.wantDeclared {
				t.Fatalf("has_declared_evidence = %v, want %v", got, tc.wantDeclared)
			}
		})
	}
}

func TestPostgresCloudInventoryEvidenceLoaderExcludesMultiCloudDataMode(t *testing.T) {
	t.Parallel()

	const (
		gcpScope   = "gcp:proj-1:compute"
		gcpGen     = "gen-gcp-1"
		stateScope = "state_snapshot:s3:backend-gcp"
		stateGen   = "gen-state-gcp"
	)
	dataOnlyName := "//compute.googleapis.com/projects/proj-1/zones/us-central1-a/instances/data-only"
	managedName := "//compute.googleapis.com/projects/proj-1/zones/us-central1-a/instances/managed-plus-data"

	db := &fakeExecQueryer{
		execResults: []sql.Result{fakeResultWithRowsAffected{rowsAffected: 2}},
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				{cloud.GCPCloudResourceFactKind, dataOnlyName, []byte(`{"full_resource_name":"` + dataOnlyName + `","asset_type":"compute.googleapis.com/Instance","project_id":"proj-1"}`)},
				{cloud.GCPCloudResourceFactKind, managedName, []byte(`{"full_resource_name":"` + managedName + `","asset_type":"compute.googleapis.com/Instance","project_id":"proj-1"}`)},
			}},
			{rows: [][]any{
				{stateScope, stateGen, "data.google_compute_instance.existing", dataOnlyName, []byte(`{"address":"data.google_compute_instance.existing","mode":"data","type":"google_compute_instance","attributes":{"self_link":"` + dataOnlyName + `"}}`)},
				{stateScope, stateGen, "google_compute_instance.owned", managedName, []byte(`{"address":"google_compute_instance.owned","mode":"managed","type":"google_compute_instance","attributes":{"self_link":"` + managedName + `"}}`)},
				{stateScope, stateGen, "data.google_compute_instance.lookup", managedName, []byte(`{"address":"data.google_compute_instance.lookup","mode":"data","type":"google_compute_instance","attributes":{"self_link":"` + managedName + `"}}`)},
			}},
		},
	}

	handler := reducercloudinventory.CloudInventoryAdmissionHandler{
		EvidenceLoader: PostgresCloudInventoryEvidenceLoader{
			DB:                            db,
			IncludeTerraformStateEvidence: true,
		},
		Writer: reducercloudinventory.PostgresCloudInventoryAdmissionWriter{DB: db},
	}
	intent := cloudInventoryAdmissionIntent()
	intent.ScopeID = gcpScope
	intent.GenerationID = gcpGen
	if _, err := handler.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}

	rows := decodeCloudInventoryBatchedRows(t, db.execs)
	byName := make(map[string]map[string]any, len(rows))
	for _, row := range rows {
		payload := cloudInventoryDecodePayload(t, row.payload)
		raw, _ := payload["raw_identity"].(string)
		byName[raw] = payload
	}
	if got := byName[dataOnlyName]["management_origin"]; got != "observed" {
		t.Fatalf("data-only GCP resource origin = %v, want observed", got)
	}
	if got := byName[managedName]["management_origin"]; got != "applied" {
		t.Fatalf("managed+data GCP resource origin = %v, want applied", got)
	}
}

func TestPostgresCloudInventoryStateLookupSetsBoundedQuerySummaries(t *testing.T) {
	t.Parallel()

	recorder := &summaryRecordingQueryer{fakeExecQueryer: &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{}},
			{rows: [][]any{}},
		},
	}}
	loader := PostgresCloudInventoryEvidenceLoader{DB: recorder}

	if _, err := loader.LoadActiveTerraformStateMatchesByARN(context.Background(), "aws:1:us-east-1", "g1", []string{"arn:aws:s3:::b"}); err != nil {
		t.Fatalf("LoadActiveTerraformStateMatchesByARN error = %v", err)
	}
	if _, err := loader.loadActiveTerraformStateMatchesForMultiCloud(context.Background(), []string{"//compute.googleapis.com/projects/p/zones/z/instances/i"}); err != nil {
		t.Fatalf("loadActiveTerraformStateMatchesForMultiCloud error = %v", err)
	}
	if len(recorder.summaries) != 2 || recorder.summaries[0] != cloudInventoryActiveStateByARNRead || recorder.summaries[1] != cloudInventoryActiveStateMultiCloudRead {
		t.Fatalf("query summaries = %#v, want [%q, %q]", recorder.summaries, cloudInventoryActiveStateByARNRead, cloudInventoryActiveStateMultiCloudRead)
	}
}

func TestNormalizeTerraformGCPIdentityAndInventoryMatchKey(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "www compute v1 self_link",
			in:   "https://www.googleapis.com/compute/v1/projects/proj-live/zones/us-central1-a/instances/vpc-prod",
			want: "//compute.googleapis.com/projects/proj-live/zones/us-central1-a/instances/vpc-prod",
		},
		{
			name: "www compute beta self_link",
			in:   "https://www.googleapis.com/compute/beta/projects/proj-live/global/networks/vpc-prod",
			want: "//compute.googleapis.com/projects/proj-live/global/networks/vpc-prod",
		},
		{
			name: "regional service subdomain v1 self_link",
			in:   "https://container.googleapis.com/v1/projects/proj-live/locations/us-central1/clusters/prod",
			want: "//container.googleapis.com/projects/proj-live/locations/us-central1/clusters/prod",
		},
		{
			name: "already CAI full_resource_name preserved",
			in:   "//compute.googleapis.com/projects/proj-live/zones/us-central1-a/instances/vpc-prod",
			want: "//compute.googleapis.com/projects/proj-live/zones/us-central1-a/instances/vpc-prod",
		},
		{
			name: "non googleapis url preserved unchanged",
			in:   "https://acme.example.com/compute/v1/projects/p/zones/z/instances/i",
			want: "https://acme.example.com/compute/v1/projects/p/zones/z/instances/i",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := clouddrift.NormalizeTerraformGCPIdentity(tc.in); got != tc.want {
				t.Fatalf("NormalizeTerraformGCPIdentity(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if got := cloudInventoryMatchKey(tc.in); got != tc.want {
				t.Fatalf("cloudInventoryMatchKey(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestCloudInventoryMatchKeyForProvider(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		provider string
		rawID    string
		want     string
	}{
		{
			name:     "aws preserves mixed case ARN",
			provider: cloudinventory.ProviderAWS,
			rawID:    "arn:aws:s3:::Example-Bucket",
			want:     "arn:aws:s3:::Example-Bucket",
		},
		{
			name:     "gcp normalizes self_link and preserves case",
			provider: cloudinventory.ProviderGCP,
			rawID:    "https://www.googleapis.com/compute/v1/projects/Proj-Live/zones/us-central1-a/instances/Web-Prod",
			want:     "//compute.googleapis.com/projects/Proj-Live/zones/us-central1-a/instances/Web-Prod",
		},
		{
			name:     "gcp preserves mixed case CAI full_resource_name",
			provider: cloudinventory.ProviderGCP,
			rawID:    "//compute.googleapis.com/projects/Proj-Live/zones/us-central1-a/instances/Web-Prod",
			want:     "//compute.googleapis.com/projects/Proj-Live/zones/us-central1-a/instances/Web-Prod",
		},
		{
			name:     "azure subscription ARM id lowercases",
			provider: cloudinventory.ProviderAzure,
			rawID:    "/subscriptions/Sub-1/resourceGroups/RG-Prod/providers/Microsoft.Compute/virtualMachines/VM-1",
			want:     "/subscriptions/sub-1/resourcegroups/rg-prod/providers/microsoft.compute/virtualmachines/vm-1",
		},
		{
			name:     "azure tenant-scoped management group ARM id lowercases without subscription prefix",
			provider: cloudinventory.ProviderAzure,
			rawID:    "/providers/Microsoft.Management/managementGroups/Prod-Root",
			want:     "/providers/microsoft.management/managementgroups/prod-root",
		},
		{
			name:     "subscription prefix lowercases even without azure provider tag",
			provider: "",
			rawID:    "/subscriptions/Sub-1/resourceGroups/RG-Prod/providers/Microsoft.Storage/storageAccounts/Acct1",
			want:     "/subscriptions/sub-1/resourcegroups/rg-prod/providers/microsoft.storage/storageaccounts/acct1",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cloudInventoryMatchKeyForProvider(tc.provider, tc.rawID); got != tc.want {
				t.Fatalf("cloudInventoryMatchKeyForProvider(%q, %q) = %q, want %q", tc.provider, tc.rawID, got, tc.want)
			}
		})
	}
}

func TestPostgresCloudInventoryEvidenceLoaderOriginMatchingPreservesCaseForAWSAndGCPAndFoldsAzure(t *testing.T) {
	t.Parallel()

	const (
		scopeID    = "cloud:tenant-case"
		genID      = "gen-case-1"
		stateScope = "state_snapshot:s3:backend-case"
		stateGen   = "gen-state-case"
	)

	awsExactARN := "arn:aws:s3:::Example-Bucket"
	awsMismatchObservedARN := "arn:aws:s3:::Case-Mismatch-Bucket"
	awsMismatchStateARN := "arn:aws:s3:::case-mismatch-bucket"
	gcpObservedName := "//compute.googleapis.com/projects/Proj-1/zones/us-central1-a/instances/Web-1"
	gcpStateSelfLink := "https://www.googleapis.com/compute/v1/projects/Proj-1/zones/us-central1-a/instances/Web-1"
	azureObservedID := "/subscriptions/Sub-1/resourceGroups/RG-Prod/providers/Microsoft.Compute/virtualMachines/VM-1"
	azureStateID := "/subscriptions/sub-1/resourcegroups/rg-prod/providers/microsoft.compute/virtualmachines/vm-1"

	db := &fakeExecQueryer{
		execResults: []sql.Result{fakeResultWithRowsAffected{rowsAffected: 4}},
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				{cloud.AWSResourceFactKind, awsExactARN, []byte(`{"arn":"` + awsExactARN + `","resource_type":"aws_s3_bucket","account_id":"111111111111","resource_id":"Example-Bucket","region":"us-east-1"}`)},
				{cloud.AWSResourceFactKind, awsMismatchObservedARN, []byte(`{"arn":"` + awsMismatchObservedARN + `","resource_type":"aws_s3_bucket","account_id":"111111111111","resource_id":"Case-Mismatch-Bucket","region":"us-east-1"}`)},
				{cloud.GCPCloudResourceFactKind, gcpObservedName, []byte(`{"full_resource_name":"` + gcpObservedName + `","asset_type":"compute.googleapis.com/Instance","project_id":"Proj-1"}`)},
				{cloud.AzureCloudResourceFactKind, azureObservedID, []byte(`{"arm_resource_id":"` + azureObservedID + `","resource_type":"microsoft.compute/virtualmachines","subscription_id":"11111111-2222-3333-4444-555555555555","location":"eastus"}`)},
			}},
			// AWS active state matches by ARN.
			{rows: [][]any{
				{awsExactARN, stateScope, stateGen, "aws_s3_bucket.example", "aws_s3_bucket", "lineage-case"},
				{awsMismatchStateARN, stateScope, stateGen, "aws_s3_bucket.mismatch", "aws_s3_bucket", "lineage-case"},
			}},
			// Multi-cloud active state matches (GCP self_link + Azure lowercased ARM id).
			{rows: [][]any{
				{stateScope, stateGen, "google_compute_instance.web", gcpStateSelfLink, []byte(`{"address":"google_compute_instance.web","mode":"managed","type":"google_compute_instance","attributes":{"self_link":"` + gcpStateSelfLink + `"}}`)},
				{stateScope, stateGen, "azurerm_virtual_machine.vm", azureStateID, []byte(`{"address":"azurerm_virtual_machine.vm","mode":"managed","type":"azurerm_virtual_machine","attributes":{"id":"` + azureStateID + `"}}`)},
			}},
		},
	}

	handler := reducercloudinventory.CloudInventoryAdmissionHandler{
		EvidenceLoader: PostgresCloudInventoryEvidenceLoader{
			DB:                            db,
			IncludeTerraformStateEvidence: true,
		},
		Writer: reducercloudinventory.PostgresCloudInventoryAdmissionWriter{DB: db},
	}
	intent := cloudInventoryAdmissionIntent()
	intent.ScopeID = scopeID
	intent.GenerationID = genID
	if _, err := handler.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}

	rows := decodeCloudInventoryBatchedRows(t, db.execs)
	byRaw := make(map[string]map[string]any, len(rows))
	for _, row := range rows {
		payload := cloudInventoryDecodePayload(t, row.payload)
		raw, _ := payload["raw_identity"].(string)
		byRaw[raw] = payload
	}

	if got := byRaw[awsExactARN]["management_origin"]; got != "applied" {
		t.Fatalf("exact mixed-case AWS ARN origin = %v, want applied", got)
	}
	if got := byRaw[awsMismatchObservedARN]["management_origin"]; got != "observed" {
		t.Fatalf("case-mismatched AWS ARN origin = %v, want observed", got)
	}
	if got := byRaw[gcpObservedName]["management_origin"]; got != "applied" {
		t.Fatalf("mixed-case GCP resource matched by self_link origin = %v, want applied", got)
	}
	if got := byRaw[azureObservedID]["management_origin"]; got != "applied" {
		t.Fatalf("case-folded Azure resource origin = %v, want applied", got)
	}
}

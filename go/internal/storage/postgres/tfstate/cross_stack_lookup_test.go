// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	pgarray "github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

func fixtureCrossStackStatePayloadMap(fields map[string]any) []byte {
	raw, err := json.Marshal(fields)
	if err != nil {
		panic(err)
	}
	return raw
}

func TestPostgresCrossStackLookupLoadsDataRemoteStateAndTags(t *testing.T) {
	t.Parallel()

	asgAnchorName := facts.StableID("TerraformStateCorrelationAnchor", map[string]any{"anchor_kind": "name", "value": "asg-app"})
	tgARN := "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/app/123"
	tgAnchorARN := facts.StableID("TerraformStateCorrelationAnchor", map[string]any{"anchor_kind": "arn", "value": tgARN})

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			// 1. ARN-matched state rows (migration 180 lateral probe + snapshot lineage join)
			{rows: [][]any{
				{
					"f-arn-1",
					"state_snapshot:s3:app-hash",
					"gen-state-app",
					"lin-app",
					fixtureCrossStackStatePayloadMap(map[string]any{
						"mode":    "data",
						"type":    "aws_lb_target_group",
						"name":    "shared",
						"address": "data.aws_lb_target_group.shared",
						"attributes": map[string]any{
							"arn": tgARN,
						},
						"correlation_anchors": []any{
							map[string]any{"anchor_kind": "arn", "value_hash": tgAnchorARN},
						},
					}),
				},
			}},
			// 2. ID / physical-anchor matched state rows
			{rows: [][]any{
				{
					"f-anchor-1",
					"state_snapshot:s3:app-hash",
					"gen-state-app",
					"lin-app",
					fixtureCrossStackStatePayloadMap(map[string]any{
						"mode":    "managed",
						"type":    "aws_autoscaling_group",
						"name":    "this",
						"address": "module.app.aws_autoscaling_group.this",
						"module":  "module.app",
						"attributes": map[string]any{
							"name": "asg-app",
						},
						"correlation_anchors": []any{
							map[string]any{"anchor_kind": "name", "value_hash": asgAnchorName},
						},
					}),
				},
			}},
			// 3. Tag candidates: state_resource rows matching CandidateResourceTypes
			{rows: [][]any{
				{
					"f-tag-1",
					"state_snapshot:s3:app-hash",
					"gen-state-app",
					"lin-app",
					fixtureCrossStackStatePayloadMap(map[string]any{
						"mode":    "managed",
						"type":    "aws_autoscaling_group",
						"name":    "tagged",
						"address": "aws_autoscaling_group.tagged",
						"attributes": map[string]any{
							"tags_all": map[string]any{
								"TerraformStack": "payments",
							},
						},
					}),
				},
			}},
			// 4. Tag observation rows in touched active state scopes (4 cols: fact_id, scope_id, generation_id, payload)
			{rows: [][]any{
				{
					"f-obs-1",
					"state_snapshot:s3:app-hash",
					"gen-state-app",
					fixtureCrossStackStatePayloadMap(map[string]any{
						"resource_address": "aws_autoscaling_group.tagged",
						"tag_key":          "Service",
						"tag_value":        "checkout",
					}),
				},
			}},
			// 5. Remote state data sources in touched state scope (5 cols)
			{rows: [][]any{
				{
					"f-remote-1",
					"state_snapshot:s3:app-hash",
					"gen-state-app",
					"lin-app",
					fixtureCrossStackStatePayloadMap(map[string]any{
						"mode":    "data",
						"type":    "terraform_remote_state",
						"name":    "network",
						"address": "data.terraform_remote_state.network",
						"attributes": map[string]any{
							"backend": "s3",
							"config": map[string]any{
								"bucket": "tfstate-org",
								"key":    "network/terraform.tfstate",
								"region": "us-east-1",
							},
							"outputs": map[string]any{
								"vpc_id":     "vpc-111",
								"subnet_ids": []string{"subnet-1", "subnet-2"},
							},
						},
					}),
				},
			}},
			// 6. Batch backend query for both app state scope and network remote_state target
			{rows: [][]any{
				{
					"repo-app",
					"repository:repo-app",
					"gen-repo-app",
					time.Date(2026, time.December, 1, 10, 0, 0, 0, time.UTC),
					"/repos/repo-app",
					[]byte(`[{"backend_kind":"s3","bucket":"tfstate-org","bucket_is_literal":true,"key":"app/terraform.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true,"path":"/repos/repo-app/main.tf","line_number":2}]`),
				},
				{
					"repo-net",
					"repository:repo-net",
					"gen-repo-net",
					time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC),
					"/repos/repo-net",
					[]byte(`[{"backend_kind":"s3","bucket":"tfstate-org","bucket_is_literal":true,"key":"network/terraform.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true,"path":"/repos/repo-net/backend.tf","line_number":5,"uid":"tb-net-uid"}]`),
				},
			}},
			// 7. Modules query for repo-app commit gen-repo-app
			{rows: [][]any{{
				fixtureModuleCallsArray(
					fixtureModuleCallRowWithMeta("app", "terraform-aws-modules/autoscaling/aws", "main.tf", "mod-app-uid", 8),
				),
			}}},
		},
	}

	appHash := expectedLocatorHash("tfstate-org", "app/terraform.tfstate")
	store := NewCrossStackStore(db)
	evidence, err := store.LoadCrossStackEvidence(context.Background(), tfstatecloud.CrossStackQuery{
		CloudARNs:              []string{tgARN},
		CloudResourceIDs:       []string{"asg-app"},
		PhysicalAnchorHashes:   []string{asgAnchorName, tgAnchorARN},
		TagSearchEnabled:       true,
		CandidateResourceTypes: []string{"aws_autoscaling_group", "aws_lb_target_group"},
		TouchedStateScopeIDs:   []string{"state_snapshot:s3:" + appHash},
	})
	if err != nil {
		t.Fatalf("LoadCrossStackEvidence() error = %v", err)
	}
	if len(evidence.DataCloudMatches) != 1 || evidence.DataCloudMatches[0].DataSourceType != "aws_lb_target_group" {
		t.Fatalf("DataCloudMatches = %+v, want 1 data.aws_lb_target_group", evidence.DataCloudMatches)
	}
	if len(evidence.ManagedAnchorMatches) != 1 || evidence.ManagedAnchorMatches[0].ModuleAddress != "module.app" {
		t.Fatalf("ManagedAnchorMatches = %+v, want 1 module.app match", evidence.ManagedAnchorMatches)
	}
	ext := evidence.ExternalModulesByStateScope["state_snapshot:s3:"+appHash]["module.app"]
	if ext.ModuleUID != "mod-app-uid" || ext.ModuleSource != "terraform-aws-modules/autoscaling/aws" {
		t.Fatalf("external module call = %+v, want mod-app-uid", ext)
	}
	if len(evidence.RemoteStateReads) != 1 || evidence.RemoteStateReads[0].TargetBackendUID != "tb-net-uid" {
		t.Fatalf("RemoteStateReads = %+v, want 1 targeting tb-net-uid", evidence.RemoteStateReads)
	}
	if !slices.Equal(evidence.RemoteStateReads[0].OutputNames, []string{"subnet_ids", "vpc_id"}) {
		t.Fatalf("OutputNames = %#v, want sorted [subnet_ids vpc_id]", evidence.RemoteStateReads[0].OutputNames)
	}
	if len(evidence.TagStateCandidates) != 1 || evidence.TagStateCandidates[0].RawTags["Service"] != "checkout" {
		t.Fatalf("TagStateCandidates = %+v, want merged attributes+observation tags", evidence.TagStateCandidates)
	}
}

func TestPostgresCrossStackLookupAmbiguousBackendAndRedactedTags(t *testing.T) {
	t.Parallel()

	netHash := expectedLocatorHash("tfstate-org", "shared/terraform.tfstate")
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			// 1. Tag candidates with redacted attributes tag
			{rows: [][]any{{
				"f-tag-sec",
				"state_snapshot:s3:app-hash",
				"gen-state-app",
				"lin-sec",
				fixtureCrossStackStatePayloadMap(map[string]any{
					"mode":    "managed",
					"type":    "aws_s3_bucket",
					"name":    "sec",
					"address": "aws_s3_bucket.sec",
					"attributes": map[string]any{
						"tags": map[string]any{
							"TerraformStack": map[string]any{"marker": "redacted:hmac-sha256:secret", "reason": "unknown_provider_schema", "source": "terraform_state"},
						},
					},
				}),
			}}},
			// 2. Tag observations also redacted (including redacted tag_key object!)
			{rows: [][]any{
				{
					"f-obs-sec-1",
					"state_snapshot:s3:app-hash",
					"gen-state-app",
					fixtureCrossStackStatePayloadMap(map[string]any{
						"resource_address": "aws_s3_bucket.sec",
						"tag_key":          "Workspace",
						"tag_value":        map[string]any{"marker": "redacted:hmac-sha256:ws", "reason": "unknown_provider_schema", "source": "terraform_state"},
					}),
				},
				{
					"f-obs-sec-2",
					"state_snapshot:s3:app-hash",
					"gen-state-app",
					fixtureCrossStackStatePayloadMap(map[string]any{
						"resource_address": "aws_s3_bucket.sec",
						"tag_key":          map[string]any{"marker": "redacted:hmac-sha256:key", "reason": "unknown_provider_schema", "source": "terraform_state"},
						"tag_value":        map[string]any{"marker": "redacted:hmac-sha256:val", "reason": "unknown_provider_schema", "source": "terraform_state"},
					}),
				},
			}},
			// 3. Remote state data source pointing at ambiguous backend owned by 2 distinct repos
			{rows: [][]any{{
				"f-remote-ambig",
				"state_snapshot:s3:app-hash",
				"gen-state-app",
				"lin-sec",
				fixtureCrossStackStatePayloadMap(map[string]any{
					"mode":    "data",
					"type":    "terraform_remote_state",
					"name":    "shared",
					"address": "data.terraform_remote_state.shared",
					"attributes": map[string]any{
						"backend": "s3",
						"config": map[string]any{
							"bucket": "tfstate-org",
							"key":    "shared/terraform.tfstate",
						},
					},
				}),
			}}},
			// 4. Backend lookup returns two distinct repos claiming the same target backend
			{rows: [][]any{
				{
					"repo-owner-a",
					"repository:repo-owner-a",
					"gen-a",
					time.Date(2026, time.December, 1, 10, 0, 0, 0, time.UTC),
					"/repos/repo-owner-a",
					[]byte(`[{"backend_kind":"s3","bucket":"tfstate-org","bucket_is_literal":true,"key":"shared/terraform.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true,"path":"/repos/repo-owner-a/main.tf","line_number":2}]`),
				},
				{
					"repo-owner-b",
					"repository:repo-owner-b",
					"gen-b",
					time.Date(2026, time.December, 1, 10, 0, 0, 0, time.UTC),
					"/repos/repo-owner-b",
					[]byte(`[{"backend_kind":"s3","bucket":"tfstate-org","bucket_is_literal":true,"key":"shared/terraform.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true,"path":"/repos/repo-owner-b/main.tf","line_number":2}]`),
				},
			}},
		},
	}

	store := NewCrossStackStore(db)
	evidence, err := store.LoadCrossStackEvidence(context.Background(), tfstatecloud.CrossStackQuery{
		TagSearchEnabled:       true,
		CandidateResourceTypes: []string{"aws_s3_bucket"},
		TouchedStateScopeIDs:   []string{"state_snapshot:s3:app-hash"},
	})
	if err != nil {
		t.Fatalf("LoadCrossStackEvidence() error = %v", err)
	}
	if len(evidence.TagStateCandidates) != 0 {
		t.Fatalf("TagStateCandidates = %+v, want 0 when all tags are redacted", evidence.TagStateCandidates)
	}
	if len(evidence.RemoteStateReads) != 1 || !evidence.RemoteStateReads[0].Ambiguous || evidence.RemoteStateReads[0].TargetBackendUID != "" || evidence.RemoteStateReads[0].LocatorHash != netHash {
		t.Fatalf("RemoteStateReads = %+v, want Ambiguous=true, empty TargetBackendUID, locatorHash=%s", evidence.RemoteStateReads, netHash)
	}
}

func TestPostgresCrossStackLookupLoadsRemoteStateWithoutPriorTouchedScopes(t *testing.T) {
	t.Parallel()

	appHash := expectedLocatorHash("tfstate-org", "app/terraform.tfstate")
	netHash := expectedLocatorHash("tfstate-org", "network/terraform.tfstate")
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			// 1. Active state_snapshot remote state rows (loaded even with empty touchedScopes!)
			{rows: [][]any{{
				"f-remote-1",
				"state_snapshot:s3:" + appHash,
				"gen-state-app",
				"lin-app",
				fixtureCrossStackStatePayloadMap(map[string]any{
					"mode":    "data",
					"type":    "terraform_remote_state",
					"name":    "network",
					"address": "data.terraform_remote_state.network",
					"attributes": map[string]any{
						"backend": "s3",
						"config": map[string]any{
							"bucket": "tfstate-org",
							"key":    "network/terraform.tfstate",
						},
					},
				}),
			}}},
			// 2. Batch backend resolution for app state scope + network remote_state target
			{rows: [][]any{
				{
					"repo-app",
					"repository:repo-app",
					"gen-repo-app",
					time.Date(2026, time.December, 1, 10, 0, 0, 0, time.UTC),
					"/repos/repo-app",
					[]byte(`[{"backend_kind":"s3","bucket":"tfstate-org","bucket_is_literal":true,"key":"app/terraform.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true,"path":"/repos/repo-app/main.tf","line_number":2,"uid":"tb-app-uid"}]`),
				},
				{
					"repo-net",
					"repository:repo-net",
					"gen-repo-net",
					time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC),
					"/repos/repo-net",
					[]byte(`[{"backend_kind":"s3","bucket":"tfstate-org","bucket_is_literal":true,"key":"network/terraform.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true,"path":"/repos/repo-net/backend.tf","line_number":5,"uid":"tb-net-uid"}]`),
				},
			}},
		},
	}

	store := NewCrossStackStore(db)
	evidence, err := store.LoadCrossStackEvidence(context.Background(), tfstatecloud.CrossStackQuery{})
	if err != nil {
		t.Fatalf("LoadCrossStackEvidence(empty query) error = %v", err)
	}
	if len(evidence.RemoteStateReads) != 1 {
		t.Fatalf("RemoteStateReads = %+v, want 1 loaded without prior touchedScopes", evidence.RemoteStateReads)
	}
	if got := evidence.RemoteStateReads[0]; got.TargetBackendUID != "tb-net-uid" || got.LocatorHash != netHash {
		t.Fatalf("RemoteStateReads[0] = %+v, want TargetBackendUID=tb-net-uid LocatorHash=%s", got, netHash)
	}
	if len(db.queries) == 0 {
		t.Fatal("expected remote state query to execute")
	}
	if gotScopes, ok := db.queries[0].args[0].(pgarray.StringArray); !ok || len(gotScopes) != 0 {
		t.Fatalf("remote state query $1 = %#v, want empty StringArray to scan all active state_snapshot scopes", db.queries[0].args[0])
	}
}

func TestCrossStackRemoteStateAndVarInputSQLShapes(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"COALESCE(array_length($1::text[], 1), 0) = 0 OR scope.scope_id = ANY($1::text[])",
		"scope.scope_kind = 'state_snapshot'",
		"scope.active_generation_id IS NOT NULL",
		"(fact.domain_family = 'cloud_infra' OR fact.domain_family IS NULL)",
		"page_matches AS MATERIALIZED",
		"LIMIT $2",
	} {
		if !strings.Contains(crossStackRemoteStateSQL, want) {
			t.Fatalf("crossStackRemoteStateSQL missing %q:\n%s", want, crossStackRemoteStateSQL)
		}
	}

	for _, want := range []string{
		"FROM unnest($1::text[], $2::text[]) AS target(scope_id, generation_id)",
		"fact.scope_id = target.scope_id",
		"fact.generation_id = target.generation_id",
		"fact.fact_kind = 'file'",
		"fact.source_system = 'git'",
		"fact.is_tombstone = FALSE",
		"(fact.domain_family = 'code' OR fact.domain_family IS NULL)",
		"%.tfvars",
		"%.tfvars.json",
		"terragrunt_inputs",
	} {
		if !strings.Contains(listBackendVarInputFilesForGenerationsQuery, want) {
			t.Fatalf("listBackendVarInputFilesForGenerationsQuery missing %q:\n%s", want, listBackendVarInputFilesForGenerationsQuery)
		}
	}

	for _, want := range []string{
		"WHERE scope.scope_id = ANY($1::text[])",
		"AND scope.scope_kind = 'state_snapshot'",
	} {
		if !strings.Contains(listStateSnapshotScopeContextSQL, want) {
			t.Fatalf("listStateSnapshotScopeContextSQL missing %q:\n%s", want, listStateSnapshotScopeContextSQL)
		}
	}
}

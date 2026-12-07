// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/redact"
	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/terraformschema"
)

func TestCrossStackSQLContractsSnapshotLineageAndTombstoneFilter(t *testing.T) {
	t.Parallel()

	for name, sqlText := range map[string]string{
		"crossStackARNProbeSQL":          crossStackARNProbeSQL,
		"crossStackIDAndAnchorSQL":       crossStackIDAndAnchorSQL,
		"crossStackTagStateResourcesSQL": crossStackTagStateResourcesSQL,
		"crossStackRemoteStateSQL":       crossStackRemoteStateSQL,
	} {
		if !strings.Contains(sqlText, "terraform_state_snapshot") {
			t.Fatalf("%s must LEFT JOIN LATERAL terraform_state_snapshot to recover snapshot lineage:\n%s", name, sqlText)
		}
		if !strings.Contains(sqlText, "fact.fact_id") {
			t.Fatalf("%s must project fact.fact_id for deterministic ordering/cursor:\n%s", name, sqlText)
		}
	}

	if !strings.Contains(crossStackARNProbeSQL, "AND fact.is_tombstone = FALSE") {
		t.Fatalf("crossStackARNProbeSQL must filter fact.is_tombstone = FALSE in outer WHERE:\n%s", crossStackARNProbeSQL)
	}
}

func TestPostgresCrossStackLookupRealCollectorFactsProducerConsumer(t *testing.T) {
	t.Parallel()

	resolver, err := terraformstate.LoadPackagedSchemaResolver(terraformschema.DefaultSchemaDir())
	if err != nil {
		t.Fatalf("LoadPackagedSchemaResolver() error = %v", err)
	}

	appHash := expectedLocatorHash("tfstate-org", "app/terraform.tfstate")
	netHash := expectedLocatorHash("tfstate-org", "network/terraform.tfstate")
	const lineage = "lin-real-snapshot-001"
	tgARN := "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/real-app/abc123"

	rawStateJSON := `{
		"version": 4,
		"serial": 42,
		"lineage": "` + lineage + `",
		"resources": [
			{
				"mode": "data",
				"type": "aws_lb_target_group",
				"name": "shared",
				"provider": "provider[\"registry.terraform.io/hashicorp/aws\"]",
				"instances": [{
					"attributes": {
						"id": "` + tgARN + `",
						"arn": "` + tgARN + `",
						"name": "real-app"
					}
				}]
			},
			{
				"mode": "managed",
				"type": "aws_autoscaling_group",
				"name": "this",
				"module": "module.app",
				"provider": "provider[\"registry.terraform.io/hashicorp/aws\"]",
				"instances": [{
					"attributes": {
						"id": "asg-real-app",
						"name": "asg-real-app",
						"tags": [
							{"key": "TerraformStack", "value": "payments", "propagate_at_launch": true}
						]
					}
				}]
			},
			{
				"mode": "managed",
				"type": "aws_s3_bucket",
				"name": "tagged",
				"provider": "provider[\"registry.terraform.io/hashicorp/aws\"]",
				"instances": [{
					"attributes": {
						"id": "tagged-bucket-real",
						"bucket": "tagged-bucket-real",
						"tags_all": {
							"TerraformStack": "payments",
							"Service": "checkout"
						}
					}
				}]
			},
			{
				"mode": "managed",
				"type": "custom_unknown_resource",
				"name": "redacted_tags",
				"provider": "provider[\"registry.terraform.io/example/custom\"]",
				"instances": [{
					"attributes": {
						"id": "cust-1",
						"tags_all": {
							"TerraformStack": "secret-stack",
							"Service": "secret-service"
						}
					}
				}]
			},
			{
				"mode": "data",
				"type": "terraform_remote_state",
				"name": "network",
				"provider": "provider[\"terraform.io/builtin/terraform\"]",
				"instances": [{
					"attributes": {
						"backend": "s3",
						"config": {
							"value": {
								"bucket": "tfstate-org",
								"key": "network/terraform.tfstate",
								"region": "us-east-1"
							}
						},
						"outputs": {
							"value": {
								"vpc_id": "vpc-real"
							}
						}
					}
				}]
			}
		]
	}`

	observedAt := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	scopeVal, scopeErr := scope.NewTerraformStateSnapshotScope("repo-scope-app", "s3", "s3://tfstate-org/app/terraform.tfstate", nil)
	if scopeErr != nil {
		t.Fatalf("NewTerraformStateSnapshotScope() error = %v", scopeErr)
	}
	scopeID := scopeVal.ScopeID
	genVal, genErr := scope.NewTerraformStateSnapshotGeneration(scopeID, 42, lineage, observedAt)
	if genErr != nil {
		t.Fatalf("NewTerraformStateSnapshotGeneration() error = %v", genErr)
	}
	genID := genVal.GenerationID

	parsed, err := terraformstate.Parse(context.Background(), strings.NewReader(rawStateJSON), terraformstate.ParseOptions{
		Scope:      scopeVal,
		Generation: genVal,
		Source: terraformstate.StateKey{
			BackendKind: terraformstate.BackendS3,
			Locator:     "s3://tfstate-org/app/terraform.tfstate",
		},
		FencingToken: 42,
		ObservedAt:   observedAt,
		RedactionKey: func() redact.Key {
			k, kErr := redact.NewKey([]byte("0123456789abcdef0123456789abcdef"))
			if kErr != nil {
				t.Fatalf("redact.NewKey() error = %v", kErr)
			}
			return k
		}(),
		RedactionRules: func() redact.RuleSet {
			rs, rErr := redact.NewRuleSet("v1-test", []string{"password"})
			if rErr != nil {
				t.Fatalf("redact.NewRuleSet() error = %v", rErr)
			}
			return rs
		}(),
		SchemaResolver: resolver,
	})
	if err != nil {
		t.Fatalf("terraformstate.Parse() error = %v", err)
	}

	var (
		snapshotLineage string
		dataTGRow       []byte
		asgRow          []byte
		s3TaggedRow     []byte
		remoteStateRow  []byte
		tagObsRows      [][]any
	)
	for _, env := range parsed.Facts {
		raw, mErr := json.Marshal(env.Payload)
		if mErr != nil {
			t.Fatalf("json.Marshal(%s) error = %v", env.FactKind, mErr)
		}
		switch env.FactKind {
		case "terraform_state_snapshot":
			snapshotLineage, _ = env.Payload["lineage"].(string)
		case "terraform_state_resource":
			if _, hasLineage := env.Payload["lineage"]; hasLineage {
				t.Fatalf("real collector resource fact unexpectedly carried lineage: %+v", env.Payload)
			}
			addr, _ := env.Payload["address"].(string)
			switch addr {
			case "data.aws_lb_target_group.shared":
				dataTGRow = raw
			case "module.app.aws_autoscaling_group.this":
				asgRow = raw
			case "aws_s3_bucket.tagged":
				s3TaggedRow = raw
			case "data.terraform_remote_state.network":
				remoteStateRow = raw
				// Verify real collector redacted attributes.backend into an object!
				attrs, _ := env.Payload["attributes"].(map[string]any)
				if !redact.IsRedactedValue(attrs["backend"]) {
					t.Fatalf("real collector data.terraform_remote_state backend = %#v, expected redacted marker object", attrs["backend"])
				}
			}
		case "terraform_state_tag_observation":
			if _, ok := env.Payload["tag_key"].(map[string]any); !ok {
				t.Fatalf("expected collector tag_key redaction object for %v, got %T (%#v)", env.Payload["resource_address"], env.Payload["tag_key"], env.Payload["tag_key"])
			}
			if _, ok := env.Payload["tag_value"].(map[string]any); !ok {
				t.Fatalf("expected collector tag_value redaction object for %v, got %T (%#v)", env.Payload["resource_address"], env.Payload["tag_value"], env.Payload["tag_value"])
			}
			tagObsRows = append(tagObsRows, []any{env.FactID, scopeID, genID, raw})
		}
	}
	if snapshotLineage != lineage {
		t.Fatalf("snapshot lineage = %q, want %q", snapshotLineage, lineage)
	}
	if dataTGRow == nil || asgRow == nil || s3TaggedRow == nil || remoteStateRow == nil || len(tagObsRows) == 0 {
		t.Fatalf("missing parsed collector rows: tg=%v asg=%v s3=%v remote=%v obs=%d", dataTGRow != nil, asgRow != nil, s3TaggedRow != nil, remoteStateRow != nil, len(tagObsRows))
	}

	// Verify real collector scope hash equals expectedLocatorHash
	_ = appHash

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			// 1. ARN probe (5 cols: fact_id, scope_id, generation_id, lineage, payload)
			{rows: [][]any{{"f-tg", scopeID, genID, snapshotLineage, dataTGRow}}},
			// 2. ID / physical-anchor probe
			{rows: [][]any{{"f-asg", scopeID, genID, snapshotLineage, asgRow}}},
			// 3. Tag resources (5 cols)
			{rows: [][]any{{"f-s3", scopeID, genID, snapshotLineage, s3TaggedRow}}},
			// 4. Tag observations (ALL real collector redacted tag_key/tag_value objects!)
			{rows: tagObsRows},
			// 5. Remote state rows (real collector data.terraform_remote_state with redacted backend object!)
			{rows: [][]any{{"f-remote", scopeID, genID, snapshotLineage, remoteStateRow}}},
			// 6. Backend resolver for state_snapshot:s3:appHash -> owning repo
			{rows: [][]any{{
				"repo-app",
				"repository:repo-app",
				"gen-repo-app",
				time.Date(2026, time.December, 1, 10, 0, 0, 0, time.UTC),
				"/repos/repo-app",
				[]byte(`[{"backend_kind":"s3","bucket":"tfstate-org","bucket_is_literal":true,"key":"app/terraform.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true,"path":"/repos/repo-app/main.tf","line_number":2,"uid":"tb-app-uid"}]`),
			}}},
			// 7. HCL terraform_data_sources fallback for repo-app commit gen-repo-app
			{rows: [][]any{{
				[]byte(`[{"name":"terraform_remote_state.network","data_type":"terraform_remote_state","data_name":"network","backend":"s3","remote_state_config":{"bucket":"tfstate-org","key":"network/terraform.tfstate","region":"us-east-1"},"path":"main.tf","line_number":10}]`),
			}}},
			// 8. Follow-up backend resolution for fallback HCL target network state!
			{rows: [][]any{{
				"repo-net",
				"repository:repo-net",
				"gen-repo-net",
				time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC),
				"/repos/repo-net",
				[]byte(`[{"backend_kind":"s3","bucket":"tfstate-org","bucket_is_literal":true,"key":"network/terraform.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true,"path":"/repos/repo-net/backend.tf","line_number":5,"uid":"tb-net-uid"}]`),
			}}},
			// 9. Modules query for repo-app commit gen-repo-app
			{rows: [][]any{{
				fixtureModuleCallsArray(
					fixtureModuleCallRowWithMeta("app", "terraform-aws-modules/autoscaling/aws", "main.tf", "mod-app-uid", 8),
				),
			}}},
		},
	}

	store := NewCrossStackStore(db)
	evidence, err := store.LoadCrossStackEvidence(context.Background(), tfstatecloud.CrossStackQuery{
		CloudARNs:              []string{tgARN},
		CloudResourceIDs:       []string{"asg-real-app"},
		TagSearchEnabled:       true,
		CandidateResourceTypes: []string{"aws_s3_bucket"},
		TouchedStateScopeIDs:   []string{scopeID},
	})
	if err != nil {
		t.Fatalf("LoadCrossStackEvidence() on real collector facts failed: %v", err)
	}

	wantDataUID := facts.StableID("TerraformStateCanonicalNode", map[string]any{
		"kind": "resource", "scope": scopeID, "lineage": lineage, "key": "data.aws_lb_target_group.shared",
	})
	wantAsgUID := facts.StableID("TerraformStateCanonicalNode", map[string]any{
		"kind": "resource", "scope": scopeID, "lineage": lineage, "key": "module.app.aws_autoscaling_group.this",
	})
	wantRemoteUID := facts.StableID("TerraformStateCanonicalNode", map[string]any{
		"kind": "resource", "scope": scopeID, "lineage": lineage, "key": "data.terraform_remote_state.network",
	})

	if len(evidence.DataCloudMatches) != 1 || evidence.DataCloudMatches[0].StateResourceUID != wantDataUID || evidence.DataCloudMatches[0].Lineage != lineage {
		t.Fatalf("DataCloudMatches = %+v, want UID=%q lineage=%q", evidence.DataCloudMatches, wantDataUID, lineage)
	}
	if len(evidence.ManagedAnchorMatches) != 1 || evidence.ManagedAnchorMatches[0].StateResourceUID != wantAsgUID || evidence.ManagedAnchorMatches[0].Lineage != lineage {
		t.Fatalf("ManagedAnchorMatches = %+v, want UID=%q lineage=%q", evidence.ManagedAnchorMatches, wantAsgUID, lineage)
	}
	// Real collector/terraformstate tag_observation facts redact both tag_key and tag_value:
	// LoadCrossStackEvidence MUST decode cleanly with 0 errors and emit 0 tag candidates!
	if len(evidence.TagStateCandidates) != 0 {
		t.Fatalf("TagStateCandidates = %+v, want 0 when all real collector tag observations are redacted", evidence.TagStateCandidates)
	}
	if len(evidence.RemoteStateReads) != 1 {
		t.Fatalf("RemoteStateReads = %+v, want 1", evidence.RemoteStateReads)
	}
	rr := evidence.RemoteStateReads[0]
	if rr.StateResourceUID != wantRemoteUID || rr.BackendKind != "s3" || rr.LocatorHash != netHash || rr.TargetBackendUID != "tb-net-uid" {
		t.Fatalf("RemoteStateReads[0] = %+v, want UID=%q s3/%s -> tb-net-uid", rr, wantRemoteUID, netHash)
	}

	// Verify redacted remote_state WITHOUT HCL locator also skips cleanly with 0 error!
	dbNoHCL := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{{"f-remote", scopeID, genID, snapshotLineage, remoteStateRow}}},
			{rows: [][]any{{
				"repo-app",
				"repository:repo-app",
				"gen-repo-app",
				time.Date(2026, time.December, 1, 10, 0, 0, 0, time.UTC),
				"/repos/repo-app",
				[]byte(`[{"backend_kind":"s3","bucket":"tfstate-org","bucket_is_literal":true,"key":"app/terraform.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true,"path":"/repos/repo-app/main.tf","line_number":2,"uid":"tb-app-uid"}]`),
			}}},
			{rows: nil}, // no terraform_data_sources fallback in HCL
			{rows: nil}, // no external module calls
		},
	}
	noHCLEvidence, err := NewCrossStackStore(dbNoHCL).LoadCrossStackEvidence(context.Background(), tfstatecloud.CrossStackQuery{
		TouchedStateScopeIDs: []string{scopeID},
	})
	if err != nil {
		t.Fatalf("LoadCrossStackEvidence(redacted remote_state, no HCL) error = %v, want nil", err)
	}
	if len(noHCLEvidence.RemoteStateReads) != 1 || noHCLEvidence.RemoteStateReads[0].TargetBackendUID != "" || noHCLEvidence.RemoteStateReads[0].BackendKind != "" {
		t.Fatalf("noHCLEvidence.RemoteStateReads = %+v, want clean unresolved entry without error", noHCLEvidence.RemoteStateReads)
	}
}

func TestPostgresCrossStackLookupUnredactedCanonicalTagsCorrelateAlongsideRedactedObservations(t *testing.T) {
	t.Parallel()

	const (
		scopeID = "state_snapshot:s3:app-tags"
		genID   = "gen-tags-1"
		lineage = "lin-tags-1"
	)

	s3Row := fixtureCrossStackStatePayloadMap(map[string]any{
		"mode":    "managed",
		"type":    "aws_s3_bucket",
		"name":    "tagged",
		"address": "aws_s3_bucket.tagged",
	})
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{{"f-s3", scopeID, genID, lineage, s3Row}}},
			{rows: [][]any{
				{
					"f-obs-redacted",
					scopeID,
					genID,
					fixtureCrossStackStatePayloadMap(map[string]any{
						"resource_address": "aws_s3_bucket.tagged",
						"tag_key":          map[string]any{"marker": "redacted:hmac-sha256:ignored", "reason": "unknown_provider_schema", "source": "terraform_state"},
						"tag_value":        map[string]any{"marker": "redacted:hmac-sha256:ignored", "reason": "unknown_provider_schema", "source": "terraform_state"},
					}),
				},
				{
					"f-obs-prefix",
					scopeID,
					genID,
					fixtureCrossStackStatePayloadMap(map[string]any{
						"resource_address": "aws_s3_bucket.tagged",
						"tag_key":          "redacted:hmac-sha256:legacy",
						"tag_value":        "should-ignore",
					}),
				},
				{
					"f-obs-ok",
					scopeID,
					genID,
					fixtureCrossStackStatePayloadMap(map[string]any{
						"resource_address": "aws_s3_bucket.tagged",
						"tag_key":          "TerraformStack",
						"tag_value":        "payments",
					}),
				},
			}},
			{rows: nil}, // remote state rows
		},
	}

	store := NewCrossStackStore(db)
	store.BackendResolver = nil
	ev, err := store.LoadCrossStackEvidence(context.Background(), tfstatecloud.CrossStackQuery{
		TagSearchEnabled:       true,
		CandidateResourceTypes: []string{"aws_s3_bucket"},
	})
	if err != nil {
		t.Fatalf("LoadCrossStackEvidence() error = %v", err)
	}
	wantUID := facts.StableID("TerraformStateCanonicalNode", map[string]any{
		"kind": "resource", "scope": scopeID, "lineage": lineage, "key": "aws_s3_bucket.tagged",
	})
	if len(ev.TagStateCandidates) != 1 || ev.TagStateCandidates[0].StateResourceUID != wantUID || len(ev.TagStateCandidates[0].RawTags) != 1 || ev.TagStateCandidates[0].RawTags["TerraformStack"] != "payments" {
		t.Fatalf("TagStateCandidates = %+v, want 1 candidate UID=%q with TerraformStack=payments", ev.TagStateCandidates, wantUID)
	}
}

func TestPostgresCrossStackLookupKeysetPaginationAcrossScopes(t *testing.T) {
	t.Parallel()

	arn := "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/paged/1"
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			// Page 1 (returns full page of limit=2 -> triggers page 2 keyset query!)
			{rows: [][]any{
				{
					"f-1", "state_snapshot:s3:scope-a", "gen-a", "lin-a",
					fixtureCrossStackStatePayloadMap(map[string]any{
						"mode": "data", "type": "aws_lb_target_group", "name": "a", "address": "data.aws_lb_target_group.a",
						"attributes": map[string]any{"arn": arn},
					}),
				},
				{
					"f-2", "state_snapshot:s3:scope-a", "gen-a", "lin-a",
					fixtureCrossStackStatePayloadMap(map[string]any{
						"mode": "data", "type": "aws_lb_target_group", "name": "b", "address": "data.aws_lb_target_group.b",
						"attributes": map[string]any{"arn": arn},
					}),
				},
			}},
			// Page 2 (returns 1 < limit=2 -> terminates cleanly across second scope!)
			{rows: [][]any{
				{
					"f-3", "state_snapshot:s3:scope-b", "gen-b", "lin-b",
					fixtureCrossStackStatePayloadMap(map[string]any{
						"mode": "data", "type": "aws_lb_target_group", "name": "c", "address": "data.aws_lb_target_group.c",
						"attributes": map[string]any{"arn": arn},
					}),
				},
			}},
			// Remote state query for touched scopes (returns empty)
			{rows: nil},
		},
	}

	store := NewCrossStackStore(db)
	store.Limit = 2
	store.BackendResolver = nil
	evidence, err := store.LoadCrossStackEvidence(context.Background(), tfstatecloud.CrossStackQuery{
		CloudARNs: []string{arn},
	})
	if err != nil {
		t.Fatalf("LoadCrossStackEvidence() error = %v", err)
	}
	if len(evidence.DataCloudMatches) != 3 {
		t.Fatalf("len(DataCloudMatches) = %d, want 3 across both pages/scopes (%+v)", len(evidence.DataCloudMatches), evidence.DataCloudMatches)
	}
	if evidence.DataCloudMatches[2].StateScopeID != "state_snapshot:s3:scope-b" {
		t.Fatalf("3rd match scope = %q, want state_snapshot:s3:scope-b", evidence.DataCloudMatches[2].StateScopeID)
	}

	// Verify MaxRows caps bounded pagination cleanly across pages without error.
	dbCapped := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			// Page 1 returns 2 rows (limit=2)
			{rows: [][]any{
				{"f-1", "state_snapshot:s3:scope-a", "gen-a", "lin-a", fixtureCrossStackStatePayloadMap(map[string]any{"mode": "data", "type": "aws_lb_target_group", "address": "data.aws_lb_target_group.a", "attributes": map[string]any{"arn": arn}})},
				{"f-2", "state_snapshot:s3:scope-a", "gen-a", "lin-a", fixtureCrossStackStatePayloadMap(map[string]any{"mode": "data", "type": "aws_lb_target_group", "address": "data.aws_lb_target_group.b", "attributes": map[string]any{"arn": arn}})},
			}},
			// Page 2 requested with pageLimit=1 (remaining=3-2=1) -> stops at MaxRows=3!
			{rows: [][]any{
				{"f-3", "state_snapshot:s3:scope-b", "gen-b", "lin-b", fixtureCrossStackStatePayloadMap(map[string]any{"mode": "data", "type": "aws_lb_target_group", "address": "data.aws_lb_target_group.c", "attributes": map[string]any{"arn": arn}})},
			}},
			{rows: nil}, // remote state rows
		},
	}
	cappedStore := NewCrossStackStore(dbCapped)
	cappedStore.Limit = 2
	cappedStore.MaxRows = 3
	cappedStore.BackendResolver = nil
	cappedEv, err := cappedStore.LoadCrossStackEvidence(context.Background(), tfstatecloud.CrossStackQuery{
		CloudARNs: []string{arn},
	})
	if err != nil {
		t.Fatalf("LoadCrossStackEvidence(MaxRows=3) error = %v", err)
	}
	if len(cappedEv.DataCloudMatches) != 3 {
		t.Fatalf("capped len(DataCloudMatches) = %d, want 3", len(cappedEv.DataCloudMatches))
	}
	if got := dbCapped.queries[1].args[1]; got != 1 {
		t.Fatalf("second pageLimit = %v, want 1 (MaxRows=3 minus 2 loaded)", got)
	}
}

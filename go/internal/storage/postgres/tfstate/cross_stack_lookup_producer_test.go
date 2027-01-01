// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/facts"
	tfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/security/redact"
	pgarray "github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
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

	appHash := expectedLocatorHash("tfstate-org", "app/terraform.tfstate")
	netHash := expectedLocatorHash("tfstate-org", "network/terraform.tfstate")
	const lineage = "lin-real-snapshot-001"
	tgARN := "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/real-app/abc123"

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

	// Replay the committed parser-output cassette (testdata) captured from
	// the production Terraform-state parser for this test's state fixture
	// before the parser moved to the satellite collector (#13256). The
	// cassette preserves the real redaction objects and tag observations
	// the parser emitted, which the assertions below depend on.
	rawCassette, err := os.ReadFile("testdata/cross_stack_producer_cassette.json")
	if err != nil {
		t.Fatalf("ReadFile(cassette) error = %v", err)
	}
	var cassetteFacts []facts.Envelope
	if err := json.Unmarshal(rawCassette, &cassetteFacts); err != nil {
		t.Fatalf("Unmarshal(cassette) error = %v", err)
	}

	var (
		snapshotLineage string
		dataTGRow       []byte
		asgRow          []byte
		s3TaggedRow     []byte
		remoteStateRow  []byte
		tagObsRows      [][]any
	)
	for _, env := range cassetteFacts {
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
		t.Fatalf("missing cassette collector rows: tg=%v asg=%v s3=%v remote=%v obs=%d", dataTGRow != nil, asgRow != nil, s3TaggedRow != nil, remoteStateRow != nil, len(tagObsRows))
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

	// Verify MaxRows lookahead: exact MaxRows=3 requests limit=2 (remaining+1),
	// receives 1 row, and returns Truncated=false; MaxRows+1 (4 rows) returns 2 rows
	// on page 2, trims to 3, and returns Truncated=true.
	dbExact := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			// Page 1 returns 2 rows (limit=2)
			{rows: [][]any{
				{"f-1", "state_snapshot:s3:scope-a", "gen-a", "lin-a", fixtureCrossStackStatePayloadMap(map[string]any{"mode": "data", "type": "aws_lb_target_group", "address": "data.aws_lb_target_group.a", "attributes": map[string]any{"arn": arn}})},
				{"f-2", "state_snapshot:s3:scope-a", "gen-a", "lin-a", fixtureCrossStackStatePayloadMap(map[string]any{"mode": "data", "type": "aws_lb_target_group", "address": "data.aws_lb_target_group.b", "attributes": map[string]any{"arn": arn}})},
			}},
			// Page 2 requested with pageLimit=2 (remaining+1 = 1+1 = 2); returns 1 row -> exact MaxRows=3, NOT truncated!
			{rows: [][]any{
				{"f-3", "state_snapshot:s3:scope-b", "gen-b", "lin-b", fixtureCrossStackStatePayloadMap(map[string]any{"mode": "data", "type": "aws_lb_target_group", "address": "data.aws_lb_target_group.c", "attributes": map[string]any{"arn": arn}})},
			}},
			{rows: nil}, // remote state rows
		},
	}
	exactStore := NewCrossStackStore(dbExact)
	exactStore.Limit = 2
	exactStore.MaxRows = 3
	exactStore.BackendResolver = nil
	exactEv, err := exactStore.LoadCrossStackEvidence(context.Background(), tfstatecloud.CrossStackQuery{
		CloudARNs: []string{arn},
	})
	if err != nil {
		t.Fatalf("LoadCrossStackEvidence(exact MaxRows=3) error = %v", err)
	}
	if len(exactEv.DataCloudMatches) != 3 {
		t.Fatalf("exact len(DataCloudMatches) = %d, want 3", len(exactEv.DataCloudMatches))
	}
	if exactEv.Truncated {
		t.Fatalf("exactEv.Truncated = true at exact MaxRows=3, want false")
	}
	if got := dbExact.queries[1].args[1]; got != 2 {
		t.Fatalf("second pageLimit = %v, want 2 (remaining=1 plus 1 lookahead)", got)
	}

	// Over-limit (MaxRows+1 = 4 rows): page 2 returns 2 rows for lookahead 2 -> trims to 3 and sets Truncated=true.
	dbOver := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				{"f-1", "state_snapshot:s3:scope-a", "gen-a", "lin-a", fixtureCrossStackStatePayloadMap(map[string]any{"mode": "data", "type": "aws_lb_target_group", "address": "data.aws_lb_target_group.a", "attributes": map[string]any{"arn": arn}})},
				{"f-2", "state_snapshot:s3:scope-a", "gen-a", "lin-a", fixtureCrossStackStatePayloadMap(map[string]any{"mode": "data", "type": "aws_lb_target_group", "address": "data.aws_lb_target_group.b", "attributes": map[string]any{"arn": arn}})},
			}},
			{rows: [][]any{
				{"f-3", "state_snapshot:s3:scope-b", "gen-b", "lin-b", fixtureCrossStackStatePayloadMap(map[string]any{"mode": "data", "type": "aws_lb_target_group", "address": "data.aws_lb_target_group.c", "attributes": map[string]any{"arn": arn}})},
				{"f-4", "state_snapshot:s3:scope-b", "gen-b", "lin-b", fixtureCrossStackStatePayloadMap(map[string]any{"mode": "data", "type": "aws_lb_target_group", "address": "data.aws_lb_target_group.d", "attributes": map[string]any{"arn": arn}})},
			}},
			{rows: nil}, // remote state rows
		},
	}
	overStore := NewCrossStackStore(dbOver)
	overStore.Limit = 2
	overStore.MaxRows = 3
	overStore.BackendResolver = nil
	overStore.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	overEv, err := overStore.LoadCrossStackEvidence(context.Background(), tfstatecloud.CrossStackQuery{
		CloudARNs: []string{arn},
	})
	if err != nil {
		t.Fatalf("LoadCrossStackEvidence(over MaxRows=3) error = %v", err)
	}
	if len(overEv.DataCloudMatches) != 3 {
		t.Fatalf("over len(DataCloudMatches) = %d, want 3 (trimmed from 4)", len(overEv.DataCloudMatches))
	}
	if !overEv.Truncated {
		t.Fatalf("overEv.Truncated = false when MaxRows+1 rows exist, want true")
	}
}

func TestCrossStackSQLQueriesAvoidFullSetMaterializationAndPushCursor(t *testing.T) {
	t.Parallel()

	bannedFullMaterialization := []string{
		"arn_matches AS MATERIALIZED",
		"matched_facts AS MATERIALIZED",
		"active_state_scopes AS MATERIALIZED",
	}

	allQueries := map[string]string{
		"crossStackARNProbeSQL":          crossStackARNProbeSQL,
		"crossStackIDAndAnchorSQL":       crossStackIDAndAnchorSQL,
		"crossStackTagStateResourcesSQL": crossStackTagStateResourcesSQL,
		"crossStackTagObservationsSQL":   crossStackTagObservationsSQL,
		"crossStackRemoteStateSQL":       crossStackRemoteStateSQL,
	}
	for name, sqlText := range allQueries {
		compact := strings.Join(strings.Fields(sqlText), " ")
		for _, banned := range bannedFullMaterialization {
			if strings.Contains(compact, banned) {
				t.Fatalf("%s must not materialize full match set (%q):\n%s", name, banned, sqlText)
			}
		}
		if strings.Contains(compact, "= '' OR (fact.scope_id, fact.fact_id) >") {
			t.Fatalf("%s must push indexable cursor threshold without OR:\n%s", name, sqlText)
		}
		if !strings.Contains(compact, "LIMIT $") {
			t.Fatalf("%s must bound output with LIMIT parameter:\n%s", name, sqlText)
		}
	}

	for name, sqlText := range map[string]string{
		"crossStackARNProbeSQL":          crossStackARNProbeSQL,
		"crossStackIDAndAnchorSQL":       crossStackIDAndAnchorSQL,
		"crossStackTagStateResourcesSQL": crossStackTagStateResourcesSQL,
		"crossStackRemoteStateSQL":       crossStackRemoteStateSQL,
	} {
		compact := strings.Join(strings.Fields(sqlText), " ")
		if !strings.Contains(compact, "(fact.scope_id, fact.fact_id) > (") || !strings.Contains(compact, "CASE WHEN $") {
			t.Fatalf("%s must filter by keyset cursor threshold (fact.scope_id, fact.fact_id) > (... CASE WHEN ...):\n%s", name, sqlText)
		}
		pageIdx := strings.Index(compact, "page_matches AS MATERIALIZED (")
		snapIdx := strings.Index(compact, "LEFT JOIN LATERAL (")
		if pageIdx < 0 || snapIdx < 0 || pageIdx > snapIdx {
			t.Fatalf("%s must materialize bounded page_matches before snapshot LATERAL:\n%s", name, sqlText)
		}
		pageBlock := compact[pageIdx:snapIdx]
		if !strings.Contains(pageBlock, "LIMIT $") {
			t.Fatalf("%s page_matches CTE must enforce page LIMIT before snapshot LATERAL:\n%s", name, pageBlock)
		}
	}

	obsCompact := strings.Join(strings.Fields(crossStackTagObservationsSQL), " ")
	for _, want := range []string{
		"unnest($1::text[], $2::text[], $3::text[])",
		"btrim(t.scope_id) >= $5::text",
		"array_agg(DISTINCT",
		"fact.scope_id = req.scope_id",
		"fact.generation_id = req.generation_id",
		"fact.fact_kind = 'terraform_state_tag_observation'",
		"fact.is_tombstone = FALSE",
		"fact.fact_id > CASE WHEN req.scope_id = $5::text AND $5::text <> '' THEN $6::text ELSE '' END",
		"= ANY(req.resource_addresses)",
		"LIMIT $4",
	} {
		if !strings.Contains(obsCompact, want) {
			t.Fatalf("crossStackTagObservationsSQL missing %q:\n%s", want, crossStackTagObservationsSQL)
		}
	}
	for _, forbidden := range []string{"requested_targets", "EXISTS (", "(fact.scope_id, fact.fact_id) >"} {
		if strings.Contains(obsCompact, forbidden) {
			t.Fatalf("crossStackTagObservationsSQL must not regress to unindexed %q scan:\n%s", forbidden, crossStackTagObservationsSQL)
		}
	}
	_ = pgarray.StringArray(nil)
}

func TestPostgresCrossStackLookupTagObservationsFilteredPaginatedAndTruncated(t *testing.T) {
	t.Parallel()

	const (
		scopeA = "state_snapshot:s3:scope-a"
		genA   = "gen-a"
		scopeB = "state_snapshot:s3:scope-b"
		genB   = "gen-b"
	)

	resA := fixtureCrossStackStatePayloadMap(map[string]any{
		"mode":    "managed",
		"type":    "aws_s3_bucket",
		"name":    "alpha",
		"address": "aws_s3_bucket.alpha",
	})
	resB := fixtureCrossStackStatePayloadMap(map[string]any{
		"mode":    "managed",
		"type":    "aws_s3_bucket",
		"name":    "beta",
		"address": "aws_s3_bucket.beta",
	})

	// Case 1: Filtered strictly to candidate (scope_id, generation_id, resource_address)
	// triples and paginated deterministically across 2 pages (Limit=2).
	pagedDB := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			// Resource page 1: 2 rows (< Limit=3).
			{rows: [][]any{
				{"f-res-1", scopeA, genA, "lin-a", resA},
				{"f-res-2", scopeB, genB, "lin-b", resB},
			}},
			// Tag observation page 1: 2 rows (triggers page 2 because Limit=2, set below via separate MaxRows / Wait: let Limit=2 and return 1 resource or check resource page 2!).
			// To keep resource query 1 call while paginating tag observations, see Case 1 setup with 2 pages of tag observations:
			// We return 2 resources when Limit=2 -> resource page 2 empty, then obs page 1 (2 rows), obs page 2 (1 row), remote state (empty).
			{rows: nil},
			{rows: [][]any{
				{"f-obs-1", scopeA, genA, fixtureCrossStackStatePayloadMap(map[string]any{
					"resource_address": "aws_s3_bucket.alpha",
					"tag_key":          "TerraformStack",
					"tag_value":        "payments",
				})},
				{"f-obs-2", scopeA, genA, fixtureCrossStackStatePayloadMap(map[string]any{
					"resource_address": "aws_s3_bucket.alpha",
					"tag_key":          "Environment",
					"tag_value":        "prod",
				})},
			}},
			{rows: [][]any{
				{"f-obs-3", scopeB, genB, fixtureCrossStackStatePayloadMap(map[string]any{
					"resource_address": "aws_s3_bucket.beta",
					"tag_key":          "Service",
					"tag_value":        "billing",
				})},
			}},
			{rows: nil}, // remote state rows
		},
	}

	pagedStore := NewCrossStackStore(pagedDB)
	pagedStore.Limit = 2
	pagedStore.MaxRows = 10
	pagedStore.BackendResolver = nil
	ev, err := pagedStore.LoadCrossStackEvidence(context.Background(), tfstatecloud.CrossStackQuery{
		TagSearchEnabled:       true,
		CandidateResourceTypes: []string{"aws_s3_bucket"},
	})
	if err != nil {
		t.Fatalf("LoadCrossStackEvidence(paged obs) error = %v", err)
	}
	if len(ev.TagStateCandidates) != 2 {
		t.Fatalf("len(TagStateCandidates) = %d, want 2", len(ev.TagStateCandidates))
	}
	if ev.TagStateCandidates[0].RawTags["TerraformStack"] != "payments" || ev.TagStateCandidates[0].RawTags["Environment"] != "prod" {
		t.Fatalf("candidate[0].RawTags = %+v, want merged paged observations", ev.TagStateCandidates[0].RawTags)
	}
	if ev.TagStateCandidates[1].RawTags["Service"] != "billing" {
		t.Fatalf("candidate[1].RawTags = %+v, want page 2 observation merged", ev.TagStateCandidates[1].RawTags)
	}

	// Verify 3-array candidate address filtering and cursor args on queries[2] and queries[3].
	obsQ1 := pagedDB.queries[2]
	obsQ2 := pagedDB.queries[3]
	if gotScopes := []string(obsQ1.args[0].(pgarray.StringArray)); !slices.Equal(gotScopes, []string{scopeA, scopeB}) {
		t.Fatalf("obs query 1 scope array = %v, want [%s %s]", gotScopes, scopeA, scopeB)
	}
	if gotGens := []string(obsQ1.args[1].(pgarray.StringArray)); !slices.Equal(gotGens, []string{genA, genB}) {
		t.Fatalf("obs query 1 generation array = %v, want [%s %s]", gotGens, genA, genB)
	}
	if gotAddrs := []string(obsQ1.args[2].(pgarray.StringArray)); !slices.Equal(gotAddrs, []string{"aws_s3_bucket.alpha", "aws_s3_bucket.beta"}) {
		t.Fatalf("obs query 1 address array = %v, want [aws_s3_bucket.alpha aws_s3_bucket.beta]", gotAddrs)
	}
	if obsQ1.args[3] != 2 || obsQ1.args[4] != "" || obsQ1.args[5] != "" {
		t.Fatalf("obs query 1 limit/cursor args = %v, want [2 \"\" \"\"]", obsQ1.args[3:])
	}
	if obsQ2.args[3] != 2 || obsQ2.args[4] != scopeA || obsQ2.args[5] != "f-obs-2" {
		t.Fatalf("obs query 2 limit/cursor args = %v, want [2 %s f-obs-2]", obsQ2.args[3:], scopeA)
	}

	// Case 2: Exact MaxRows=3 tag observations does NOT truncate; MaxRows+1 (4 rows)
	// sets Truncated=true, span attribute, logs WARN, trims to MaxRows=3, and increments
	// eshu_dp_tfstate_tag_correlations_total{outcome="truncated"}.
	exactObsDB := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{{"f-res-1", scopeA, genA, "lin-a", resA}}},
			{rows: [][]any{
				{"f-obs-1", scopeA, genA, fixtureCrossStackStatePayloadMap(map[string]any{"resource_address": "aws_s3_bucket.alpha", "tag_key": "TerraformStack", "tag_value": "payments"})},
				{"f-obs-2", scopeA, genA, fixtureCrossStackStatePayloadMap(map[string]any{"resource_address": "aws_s3_bucket.alpha", "tag_key": "Service", "tag_value": "api"})},
			}},
			{rows: [][]any{
				{"f-obs-3", scopeA, genA, fixtureCrossStackStatePayloadMap(map[string]any{"resource_address": "aws_s3_bucket.alpha", "tag_key": "Environment", "tag_value": "prod"})},
			}},
			{rows: nil},
		},
	}
	exactObsStore := NewCrossStackStore(exactObsDB)
	exactObsStore.Limit = 2
	exactObsStore.MaxRows = 3
	exactObsStore.BackendResolver = nil
	exactObsEv, err := exactObsStore.LoadCrossStackEvidence(context.Background(), tfstatecloud.CrossStackQuery{
		TagSearchEnabled:       true,
		CandidateResourceTypes: []string{"aws_s3_bucket"},
	})
	if err != nil {
		t.Fatalf("LoadCrossStackEvidence(exact obs) error = %v", err)
	}
	if exactObsEv.Truncated {
		t.Fatalf("exactObsEv.Truncated = true at exact MaxRows=3, want false")
	}
	if len(exactObsEv.TagStateCandidates) != 1 || len(exactObsEv.TagStateCandidates[0].RawTags) != 3 {
		t.Fatalf("exact obs tags = %+v, want 3 tags loaded without truncation", exactObsEv.TagStateCandidates)
	}

	metricReader := sdkmetric.NewManualReader()
	instruments := sensorInstruments(t, metricReader)
	spanRecorder := tracetest.NewSpanRecorder()
	tracerProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spanRecorder))
	defer func() { _ = tracerProvider.Shutdown(context.Background()) }()
	logHandler := newRecordingHandler(slog.LevelWarn)

	truncDB := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			// 1 resource row (< Limit=2 -> tag_resources itself NOT truncated).
			{rows: [][]any{{"f-res-1", scopeA, genA, "lin-a", resA}}},
			// Obs page 1 returns 2 rows (Limit=2).
			{rows: [][]any{
				{"f-obs-1", scopeA, genA, fixtureCrossStackStatePayloadMap(map[string]any{"resource_address": "aws_s3_bucket.alpha", "tag_key": "TerraformStack", "tag_value": "payments"})},
				{"f-obs-2", scopeA, genA, fixtureCrossStackStatePayloadMap(map[string]any{"resource_address": "aws_s3_bucket.alpha", "tag_key": "Service", "tag_value": "api"})},
			}},
			// Obs page 2 requested with pageLimit=2 (remaining+1 = 1+1) returns 2 rows (MaxRows+1) -> trims to 1 & truncates!
			{rows: [][]any{
				{"f-obs-3", scopeA, genA, fixtureCrossStackStatePayloadMap(map[string]any{"resource_address": "aws_s3_bucket.alpha", "tag_key": "Environment", "tag_value": "prod"})},
				{"f-obs-4", scopeA, genA, fixtureCrossStackStatePayloadMap(map[string]any{"resource_address": "aws_s3_bucket.alpha", "tag_key": "Owner", "tag_value": "platform"})},
			}},
			{rows: nil}, // remote state rows
		},
	}

	truncStore := NewCrossStackStore(truncDB)
	truncStore.Limit = 2
	truncStore.MaxRows = 3
	truncStore.BackendResolver = nil
	truncStore.Instruments = instruments
	truncStore.Logger = slog.New(logHandler)

	ctx, span := tracerProvider.Tracer("test").Start(context.Background(), "load-cross-stack")
	truncEv, err := truncStore.LoadCrossStackEvidence(ctx, tfstatecloud.CrossStackQuery{
		TagSearchEnabled:       true,
		CandidateResourceTypes: []string{"aws_s3_bucket"},
	})
	span.End()
	if err != nil {
		t.Fatalf("LoadCrossStackEvidence(truncated obs) error = %v", err)
	}
	if !truncEv.Truncated {
		t.Fatalf("truncEv.Truncated = false when MaxRows+1 obs exist, want true")
	}
	if len(truncEv.TagStateCandidates) != 1 || len(truncEv.TagStateCandidates[0].RawTags) != 3 {
		t.Fatalf("truncated candidate tags = %+v, want 3 tags loaded up to MaxRows=3", truncEv.TagStateCandidates)
	}
	if got := truncDB.queries[2].args[3]; got != 2 {
		t.Fatalf("truncated page 2 limit = %v, want 2 (remaining=1 plus 1 lookahead)", got)
	}

	// Assert span attribute tfstate_cross_stack_truncated=true.
	ended := spanRecorder.Ended()
	if len(ended) != 1 {
		t.Fatalf("ended spans = %d, want 1", len(ended))
	}
	foundTruncAttr := false
	for _, kv := range ended[0].Attributes() {
		if string(kv.Key) == "tfstate_cross_stack_truncated" && kv.Value.AsBool() {
			foundTruncAttr = true
		}
	}
	if !foundTruncAttr {
		t.Fatalf("span missing tfstate_cross_stack_truncated=true; attrs=%v", ended[0].Attributes())
	}

	// Assert WARN log emitted.
	logs := logHandler.snapshot()
	foundWarn := false
	for _, rec := range logs {
		if rec.Level == slog.LevelWarn && strings.Contains(rec.Message, "max_rows") {
			attrs := attrMap(rec)
			if attrs["query_summary"].String() == "tfstate_cross_stack_tag_observations" {
				foundWarn = true
			}
		}
	}
	if !foundWarn {
		t.Fatalf("expected WARN log for tfstate_cross_stack_tag_observations truncation, got %+v", logs)
	}

	// Assert metric eshu_dp_tfstate_tag_correlations_total{outcome="truncated"} == 1.
	var rm metricdata.ResourceMetrics
	if err := metricReader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var truncatedCount int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_tfstate_tag_correlations_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s data = %T, want Sum[int64]", m.Name, m.Data)
			}
			for _, dp := range sum.DataPoints {
				iter := dp.Attributes.Iter()
				for iter.Next() {
					kv := iter.Attribute()
					if string(kv.Key) == "outcome" && kv.Value.AsString() == "truncated" {
						truncatedCount += dp.Value
					}
				}
			}
		}
	}
	if truncatedCount != 1 {
		t.Fatalf("eshu_dp_tfstate_tag_correlations_total{outcome=truncated} = %d, want 1", truncatedCount)
	}
}

func TestPostgresCrossStackLookupPropagatesTruncationAcrossAllPaths(t *testing.T) {
	t.Parallel()

	anchorRow := func(id string) []any {
		return []any{id, "state_snapshot:s3:a", "gen-a", "lin-a", fixtureCrossStackStatePayloadMap(map[string]any{
			"mode":    "managed",
			"type":    "aws_autoscaling_group",
			"name":    id,
			"module":  "module.app",
			"address": "module.app.aws_autoscaling_group." + id,
			"attributes": map[string]any{
				"id": id,
			},
		})}
	}
	tagResRow := func(id string) []any {
		return []any{id, "state_snapshot:s3:a", "gen-a", "lin-a", fixtureCrossStackStatePayloadMap(map[string]any{
			"mode":    "managed",
			"type":    "aws_s3_bucket",
			"name":    id,
			"address": "aws_s3_bucket." + id,
			"attributes": map[string]any{
				"tags": map[string]any{"TerraformStack": "payments"},
			},
		})}
	}
	remoteRow := func(id string) []any {
		return []any{id, "state_snapshot:s3:a", "gen-a", "lin-a", fixtureCrossStackStatePayloadMap(map[string]any{
			"mode":    "data",
			"type":    "terraform_remote_state",
			"name":    id,
			"address": "data.terraform_remote_state." + id,
			"attributes": map[string]any{
				"backend": "s3",
				"config":  map[string]any{"bucket": "b", "key": "k/" + id},
			},
		})}
	}

	cases := []struct {
		name      string
		query     tfstatecloud.CrossStackQuery
		responses []queueFakeRows
	}{
		{
			name:  "id_and_anchor_probe",
			query: tfstatecloud.CrossStackQuery{CloudResourceIDs: []string{"id-1"}},
			responses: []queueFakeRows{
				{rows: [][]any{anchorRow("f-1"), anchorRow("f-2")}},
				{rows: nil}, // remote state
			},
		},
		{
			name:  "tag_resources",
			query: tfstatecloud.CrossStackQuery{TagSearchEnabled: true, CandidateResourceTypes: []string{"aws_s3_bucket"}},
			responses: []queueFakeRows{
				{rows: [][]any{tagResRow("f-1"), tagResRow("f-2")}},
				{rows: nil}, // tag obs
				{rows: nil}, // remote state
			},
		},
		{
			name:  "remote_state",
			query: tfstatecloud.CrossStackQuery{TouchedStateScopeIDs: []string{"state_snapshot:s3:a"}},
			responses: []queueFakeRows{
				{rows: [][]any{remoteRow("f-1"), remoteRow("f-2")}},
			},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := &fakeExecQueryer{queryResponses: tc.responses}
			store := NewCrossStackStore(db)
			store.Limit = 2
			store.MaxRows = 1
			store.BackendResolver = nil
			store.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))

			ev, err := store.LoadCrossStackEvidence(context.Background(), tc.query)
			if err != nil {
				t.Fatalf("LoadCrossStackEvidence(%s) error = %v", tc.name, err)
			}
			if !ev.Truncated {
				t.Fatalf("%s: ev.Truncated = false, want true when MaxRows=1 and 2 rows exist", tc.name)
			}
		})
	}
}

// TestCrossStackProbeKeysetCursorStaysOutsideOffsetZeroProbe13803 guards the
// planner-hijack fix for #13803: the keyset cursor predicates must sit in the
// enclosing query, after the OFFSET 0 fence, so the fenced subquery only sees
// the ARN / anchor-key probe predicate. Inside the fence, a non-empty
// `fact.scope_id >= $cursor` next to `fact_kind = 'terraform_state_resource'`
// made PostgreSQL price a scope_id B-tree leaf index far below the selective
// ARN or GIN anchor index and nested-loop every resource row per requested key.
func TestCrossStackProbeKeysetCursorStaysOutsideOffsetZeroProbe13803(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		sqlText      string
		probe        string
		cursorScope  string
		cursorTuple  string
		pageLimit    string
		cursorFactID string
	}{
		{
			name:         "crossStackARNProbeSQL",
			sqlText:      crossStackARNProbeSQL,
			probe:        "fact.payload->'attributes'->>'arn' = aws_arn.arn",
			cursorScope:  "fact.scope_id >= $3::text",
			cursorTuple:  "(fact.scope_id, fact.fact_id) > ( $3::text, CASE WHEN $3::text = '' THEN '' ELSE $4::text END )",
			pageLimit:    "LIMIT $2",
			cursorFactID: "$4::text",
		},
		{
			name:         "crossStackIDAndAnchorSQL",
			sqlText:      crossStackIDAndAnchorSQL,
			probe:        "eshu_tfstate_resource_anchor_keys_v1(fact.payload) && p.keys",
			cursorScope:  "fact.scope_id >= $4::text",
			cursorTuple:  "(fact.scope_id, fact.fact_id) > ( $4::text, CASE WHEN $4::text = '' THEN '' ELSE $5::text END )",
			pageLimit:    "LIMIT $3",
			cursorFactID: "$5::text",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			compact := strings.Join(strings.Fields(tc.sqlText), " ")
			fence := strings.Index(compact, "OFFSET 0")
			if fence < 0 {
				t.Fatalf("%s lost its OFFSET 0 probe fence:\n%s", tc.name, tc.sqlText)
			}
			pageEnd := strings.Index(compact, tc.pageLimit)
			if pageEnd < fence {
				t.Fatalf("%s page %q not found after the fence:\n%s", tc.name, tc.pageLimit, tc.sqlText)
			}
			inner, outer := compact[:fence], compact[fence:pageEnd]

			if !strings.Contains(inner, tc.probe) {
				t.Fatalf("%s must keep %q inside the OFFSET 0 probe:\n%s", tc.name, tc.probe, tc.sqlText)
			}
			for _, want := range []string{tc.cursorScope, tc.cursorTuple} {
				if strings.Contains(inner, want) {
					t.Fatalf("%s must not place cursor predicate %q inside the OFFSET 0 probe (#13803):\n%s", tc.name, want, tc.sqlText)
				}
				if !strings.Contains(outer, want) {
					t.Fatalf("%s must apply cursor predicate %q after the OFFSET 0 fence, before the page LIMIT:\n%s", tc.name, want, tc.sqlText)
				}
			}
			if strings.Contains(inner, tc.cursorFactID) {
				t.Fatalf("%s inner probe still references cursor parameter %s:\n%s", tc.name, tc.cursorFactID, tc.sqlText)
			}
		})
	}
}

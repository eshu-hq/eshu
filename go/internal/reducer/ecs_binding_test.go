// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/redact"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/terraformschema"
)

const ecsBindingTestAccount = "111122223333"

func ecsBindingServiceARN(cluster, name string) string {
	return "arn:aws:ecs:us-east-1:" + ecsBindingTestAccount + ":service/" + cluster + "/" + name
}

func ecsBindingClusterARN(cluster string) string {
	return "arn:aws:ecs:us-east-1:" + ecsBindingTestAccount + ":cluster/" + cluster
}

// ecsBindingServiceEnvelope builds an aws_ecs_service fact payload in the
// shape the ECS scanner emits: ARN identity, cluster_arn/running_count
// attributes, and optional flat anchor tags.
func ecsBindingServiceEnvelope(factID, name, cluster string, extra map[string]any) facts.Envelope {
	payload := map[string]any{
		"account_id":    ecsBindingTestAccount,
		"region":        "us-east-1",
		"resource_type": "aws_ecs_service",
		"resource_id":   ecsBindingServiceARN(cluster, name),
		"arn":           ecsBindingServiceARN(cluster, name),
		"name":          name,
		"state":         "ACTIVE",
		"attributes": map[string]any{
			"cluster_arn":   ecsBindingClusterARN(cluster),
			"running_count": 1,
		},
	}
	for key, value := range extra {
		payload[key] = value
	}
	return workloadCloudAWSResourceEnvelope(factID, payload)
}

// ecsBindingTaskEnvelope builds an aws_ecs_task fact payload for one
// RUNNING task of service name on cluster with the given container digests.
func ecsBindingTaskEnvelope(factID, name, cluster string, digests []string) facts.Envelope {
	containers := make([]any, 0, len(digests))
	for i, digest := range digests {
		containers = append(containers, map[string]any{
			"name":         name,
			"image":        ecsBindingTestAccount + ".dkr.ecr.us-east-1.amazonaws.com/" + name + ":latest",
			"image_digest": digest,
			"runtime_id":   "runtime-" + string(rune('a'+i)),
		})
	}
	return workloadCloudAWSResourceEnvelope(factID, map[string]any{
		"account_id":    ecsBindingTestAccount,
		"region":        "us-east-1",
		"resource_type": "aws_ecs_task",
		"resource_id":   "arn:aws:ecs:us-east-1:" + ecsBindingTestAccount + ":task/" + cluster + "/task-" + name,
		"arn":           "arn:aws:ecs:us-east-1:" + ecsBindingTestAccount + ":task/" + cluster + "/task-" + name,
		"name":          "task-" + name,
		"state":         "RUNNING",
		"attributes": map[string]any{
			"cluster_arn": ecsBindingClusterARN(cluster),
			"group":       "service:" + name,
			"containers":  containers,
		},
	})
}

// ecsBindingDeclaration builds a census TerraformResource declaration for
// an aws_ecs_service with the given raw name/cluster expressions.
func ecsBindingDeclaration(repoID, path, name, rawName, rawCluster string, extra map[string]any) ECSBindingDeclaration {
	metadata := map[string]any{
		"resource_type": "aws_ecs_service",
		"resource_name": name,
		"attributes":    map[string]any{"name": rawName, "cluster": rawCluster},
	}
	for key, value := range extra {
		metadata[key] = value
	}
	return ECSBindingDeclaration{
		RepoID: repoID, Path: path,
		EntityType: "TerraformResource", EntityName: "aws_ecs_service." + name,
		Metadata: metadata,
	}
}

// ecsBindingMatrixCensus is the >10-service spot-check corpus: twelve
// services exercising every matrix leg. See TestExtractWorkloadECSBindingMatrix.
func ecsBindingMatrixCensus() ECSBindingCensusResult {
	const digest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	_ = digest
	return ECSBindingCensusResult{
		Complete: true,
		Declarations: []ECSBindingDeclaration{
			// api: var-default name, literal cluster, own repo (positive).
			ecsBindingDeclaration("repo-app", "main.tf", "api", "var.service_name", `"arn:aws:ecs:us-east-1:111122223333:cluster/prod"`, nil),
			// web: literal declaration in a different repo than the workload (cross-repo positive).
			ecsBindingDeclaration("repo-infra", "services.tf", "web", `"web"`, `"arn:aws:ecs:us-east-1:111122223333:cluster/prod"`, nil),
			// dup: same (name, cluster) claimed by two repos (duplicate).
			ecsBindingDeclaration("repo-app", "dup.tf", "dup", `"dup"`, `"arn:aws:ecs:us-east-1:111122223333:cluster/prod"`, nil),
			ecsBindingDeclaration("repo-infra", "dup.tf", "dup", `"dup"`, `"arn:aws:ecs:us-east-1:111122223333:cluster/prod"`, nil),
			// shared: same name in two clusters (shared-name).
			ecsBindingDeclaration("repo-app", "shared.tf", "shared", `"shared"`, `"arn:aws:ecs:us-east-1:111122223333:cluster/prod"`, nil),
			ecsBindingDeclaration("repo-app", "shared-staging.tf", "shared_staging", `"shared"`, `"arn:aws:ecs:us-east-1:111122223333:cluster/staging"`, nil),
			// foreach-svc: for_each with a literal name (repeat-unresolved).
			ecsBindingDeclaration("repo-app", "fleet.tf", "fleet", `"foreach-svc"`, `"arn:aws:ecs:us-east-1:111122223333:cluster/prod"`, map[string]any{
				"for_each": `var.fleet`,
			}),
			// ghost: declaration with no live service (unobserved; never visited).
			ecsBindingDeclaration("repo-app", "ghost.tf", "ghost", `"ghost"`, `"arn:aws:ecs:us-east-1:111122223333:cluster/prod"`, nil),
			// nocorro: live service but no running task facts (uncorroborated).
			ecsBindingDeclaration("repo-app", "nocorro.tf", "nocorro", `"nocorro"`, `"arn:aws:ecs:us-east-1:111122223333:cluster/prod"`, nil),
			// noenv: live + corroborated but no environment anywhere, two instances (environment-missing).
			ecsBindingDeclaration("repo-app", "noenv.tf", "noenv", `"noenv"`, `"arn:aws:ecs:us-east-1:111122223333:cluster/prod"`, nil),
			// single: no env tags, exactly one instance (single-instance binds).
			ecsBindingDeclaration("repo-app", "single.tf", "single", `"single"`, `"arn:aws:ecs:us-east-1:111122223333:cluster/prod"`, nil),
			// conflict: fact env prod, single instance staging (environment-conflict).
			ecsBindingDeclaration("repo-app", "conflict.tf", "conflict", `"conflict"`, `"arn:aws:ecs:us-east-1:111122223333:cluster/prod"`, nil),
			// anchored: explicit workload anchor owns the service (anchor-path).
			ecsBindingDeclaration("repo-app", "anchored.tf", "anchored", `"anchored"`, `"arn:aws:ecs:us-east-1:111122223333:cluster/prod"`, nil),
			// lonely-svc: name resolves but the cluster stays unknown (unresolved).
			ecsBindingDeclaration("repo-app", "lonely.tf", "lonely", `"lonely-svc"`, "var.missing", nil),
		},
	}
}

// ecsBindingMatrixEnvelopes builds the live AWS-scope facts for the matrix.
func ecsBindingMatrixEnvelopes() []facts.Envelope {
	const digest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	live := []string{"api", "web", "dup", "shared", "foreach-svc", "nocorro", "noenv", "single", "conflict", "anchored", "lonely-svc"}
	envelopes := make([]facts.Envelope, 0, 2*len(live))
	for _, name := range live {
		cluster := "prod"
		if name == "shared" {
			// Only the prod-cluster shared service is live; the staging
			// declaration stays a candidate poison, never a bind.
			envelopes = append(envelopes, ecsBindingServiceEnvelope("fact-svc-"+name+"-prod", name, cluster, map[string]any{"environment": "prod"}))
			envelopes = append(envelopes, ecsBindingTaskEnvelope("fact-task-"+name+"-prod", name, cluster, []string{digest}))
			continue
		}
		extra := map[string]any{"environment": "prod"}
		switch name {
		case "nocorro":
			// Live but no task facts at all.
			envelopes = append(envelopes, ecsBindingServiceEnvelope("fact-svc-"+name, name, cluster, extra))
			continue
		case "noenv", "single":
			extra = nil
		case "anchored":
			extra["workload_id"] = "workload:anchored"
		}
		envelopes = append(envelopes, ecsBindingServiceEnvelope("fact-svc-"+name, name, cluster, extra))
		envelopes = append(envelopes, ecsBindingTaskEnvelope("fact-task-"+name, name, cluster, []string{digest}))
	}
	return envelopes
}

func ecsBindingRowsByService(rows []map[string]any) map[string]map[string]any {
	out := make(map[string]map[string]any, len(rows))
	for _, row := range rows {
		out[anyToString(row["cloud_resource_uid"])] = row
	}
	return out
}

func TestExtractWorkloadECSBindingMatrix(t *testing.T) {
	t.Parallel()

	census := ecsBindingMatrixCensus()
	// The api declaration resolves its name through this same-dir default.
	census.Declarations = append(census.Declarations, ECSBindingDeclaration{
		RepoID: "repo-app", Path: "main.tf",
		EntityType: "TerraformVariable", EntityName: "service_name",
		Metadata: map[string]any{"name": "service_name", "default": `"api"`},
	})
	instances := map[string][]string{
		"api": {"prod"}, "web": {"prod"}, "single": {"staging"}, "conflict": {"staging"},
		"noenv": {"prod", "staging"},
	}

	rows, tally, _, err := ExtractWorkloadECSBindingRows(ecsBindingMatrixEnvelopes(), census, instances)
	if err != nil {
		t.Fatalf("ExtractWorkloadECSBindingRows returned error: %v", err)
	}
	byService := ecsBindingRowsByService(rows)

	// Positive: api (module-computed via variable default) and web
	// (cross-repo literal) bind with the declaration basis and count.
	for _, name := range []string{"api", "web"} {
		row, ok := byService[ecsBindingCloudUID(name)]
		if !ok {
			t.Fatalf("matrix: service %q has no binding row; rows=%d tally=%#v", name, len(rows), tally.skipped)
		}
		if got := anyToString(row["relationship_basis"]); got != ecsBindingBasisDeclaration {
			t.Errorf("matrix: service %q basis = %q, want %q", name, got, ecsBindingBasisDeclaration)
		}
		if got := anyToString(row["workload_id"]); got != name {
			t.Errorf("matrix: service %q workload_id = %q, want bare name %q", name, got, name)
		}
		if got := anyToString(row["environment"]); got == "" {
			t.Errorf("matrix: service %q has empty environment", name)
		}
	}
	// Positive: single binds through its sole instance environment.
	if row, ok := byService[ecsBindingCloudUID("single")]; !ok {
		t.Fatalf("matrix: single-instance service has no binding row; tally=%#v", tally.skipped)
	} else if got := anyToString(row["environment"]); got != "staging" {
		t.Errorf("matrix: single environment = %q, want staging", got)
	}
	if len(rows) != 3 {
		t.Fatalf("matrix: bound %d services, want exactly 3 (api, web, single); tally=%#v", len(rows), tally.skipped)
	}

	// Every ambiguous/negative leg fails closed with its named reason.
	wantSkips := map[string]int{
		ecsBindingSkipDuplicateDeclaration:  1, // dup x2 claims, one live service
		ecsBindingSkipSharedServiceName:     1, // shared prod live, staging declaration poisons
		ecsBindingSkipRepeatUnresolved:      1, // foreach-svc for_each
		ecsBindingSkipAnchorOwned:           1, // anchored explicit workload anchor
		ecsBindingSkipUncorroborated:        1, // nocorro live but no running tasks
		ecsBindingSkipEnvironmentMissing:    1, // noenv two instances, no env signal
		ecsBindingSkipEnvironmentConflict:   1, // conflict fact prod vs instance staging
		ecsBindingSkipDeclarationUnresolved: 1, // lonely-svc cluster var.missing
		ecsBindingSkipServiceUnobserved:     0, // ghost never visited (no live fact)
		ecsBindingSkipDeclarationMissing:    0, // every live service has a declaration here
	}
	for reason, want := range wantSkips {
		if got := tally.skipped[reason]; got != want {
			t.Errorf("matrix: skip %q = %d, want %d (full tally=%#v)", reason, got, want, tally.skipped)
		}
	}
}

func ecsBindingCloudUID(name string) string {
	return cloudjoin.CloudResourceUID(ecsBindingTestAccount, "us-east-1", "aws_ecs_service", ecsBindingServiceARN("prod", name))
}

func TestExtractWorkloadECSBindingTfstatePostgresLookup(t *testing.T) {
	t.Parallel()

	const digest = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	envelopesWithInScopeTfstate := []facts.Envelope{
		ecsBindingServiceEnvelope("fact-svc-tf", "tf", "prod", map[string]any{"environment": "prod"}),
		ecsBindingTaskEnvelope("fact-task-tf", "tf", "prod", []string{digest}),
		{
			FactID:        "fact-tfstate-in-scope",
			StableFactKey: "stable-fact-tfstate-1",
			FactKind:      "terraform_state_resource",
			Payload: map[string]any{
				"address":       "aws_ecs_service.tf",
				"resource_type": "aws_ecs_service",
				"attributes": map[string]any{
					"name":    "tf",
					"cluster": "arn:aws:ecs:us-east-1:111122223333:cluster/prod",
				},
			},
			SourceRef:     facts.Ref{SourceSystem: "terraform-state", SourceRecordID: "tfstate-1"},
			CollectorKind: "terraform_state",
		},
	}

	// Negative: in-scope terraform_state_resource envelopes are ignored; state
	// comes exclusively from the Postgres lookup across active terraform-state
	// scope generations.
	rows, tally, _, err := ExtractWorkloadECSBindingRows(envelopesWithInScopeTfstate, ECSBindingCensusResult{}, map[string][]string{"tf": {"prod"}})
	if err != nil {
		t.Fatalf("ExtractWorkloadECSBindingRows returned error: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("bound %d services from in-scope tfstate envelope, want 0 (must read from Postgres lookup); tally=%#v", len(rows), tally.skipped)
	}

	// Positive: bounded Postgres lookup binds even when declaration census is incomplete.
	rows, tally, _, err = ExtractWorkloadECSBindingRowsWithTfstate(
		envelopesWithInScopeTfstate[:2],
		ECSBindingCensusResult{Complete: false},
		cloudjoin.ECSTfstateResult{
			Complete: true,
			Claims: []cloudjoin.ECSTfstateClaim{{
				Name:       "tf",
				Cluster:    "arn:aws:ecs:us-east-1:111122223333:cluster/prod",
				RepoID:     "repo-infra",
				Path:       "terraform.tfstate",
				Address:    "aws_ecs_service.tf",
				ServiceARN: ecsBindingServiceARN("prod", "tf"),
			}},
		},
		map[string][]string{"tf": {"prod"}},
	)
	if err != nil {
		t.Fatalf("ExtractWorkloadECSBindingRowsWithTfstate returned error: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("tfstate lookup: bound %d services, want 1; tally=%#v", len(rows), tally.skipped)
	}
	if got := anyToString(rows[0]["relationship_basis"]); got != ecsBindingBasisTfstate {
		t.Errorf("tfstate lookup: basis = %q, want %q", got, ecsBindingBasisTfstate)
	}

	// Ambiguous: two distinct tfstate claims for the same service/cluster fail closed.
	ambigRows, ambigTally, _, err := ExtractWorkloadECSBindingRowsWithTfstate(
		envelopesWithInScopeTfstate[:2],
		ECSBindingCensusResult{Complete: false},
		cloudjoin.ECSTfstateResult{
			Complete: true,
			Claims: []cloudjoin.ECSTfstateClaim{
				{Name: "tf", Cluster: "prod", RepoID: "repo-a", Path: "a.tfstate", Address: "aws_ecs_service.tf"},
				{Name: "tf", Cluster: "prod", RepoID: "repo-b", Path: "b.tfstate", Address: "aws_ecs_service.tf"},
			},
		},
		map[string][]string{"tf": {"prod"}},
	)
	if err != nil {
		t.Fatalf("ambiguous tfstate error = %v", err)
	}
	if len(ambigRows) != 0 {
		t.Fatalf("ambiguous tfstate bound %d rows, want 0", len(ambigRows))
	}
	if got := ambigTally.skipped[ecsBindingSkipDuplicateTfstate]; got != 1 {
		t.Errorf("ecs_tfstate_duplicate skips = %d, want 1; tally=%#v", got, ambigTally.skipped)
	}

	// Cross-account / mismatched ServiceARN fails cleanly.
	mismatchRows, _, _, err := ExtractWorkloadECSBindingRowsWithTfstate(
		envelopesWithInScopeTfstate[:2],
		ECSBindingCensusResult{Complete: false},
		cloudjoin.ECSTfstateResult{
			Complete: true,
			Claims: []cloudjoin.ECSTfstateClaim{{
				Name:       "tf",
				Cluster:    "prod",
				ServiceARN: "arn:aws:ecs:us-east-1:999999999999:service/prod/tf",
			}},
		},
		map[string][]string{"tf": {"prod"}},
	)
	if err != nil {
		t.Fatalf("mismatched ServiceARN tfstate error = %v", err)
	}
	if len(mismatchRows) != 0 {
		t.Fatalf("mismatched ServiceARN tfstate bound %d rows, want 0", len(mismatchRows))
	}
}

func TestExtractWorkloadECSBindingTallyFollowsImageTally(t *testing.T) {
	t.Parallel()

	// The tally carries a resolved count plus per-reason skips, mirroring
	// awsCloudImageEdgeTally: an operator can answer "why is service X
	// unbound" from the evaluation summary without a per-edge log line.
	rows, tally, _, err := ExtractWorkloadECSBindingRows(
		ecsBindingMatrixEnvelopes(), ecsBindingMatrixCensus(),
		map[string][]string{"api": {"prod"}},
	)
	if err != nil {
		t.Fatalf("ExtractWorkloadECSBindingRows returned error: %v", err)
	}
	_ = rows
	total := tally.totalSkipped()
	if total == 0 {
		t.Fatalf("matrix tally has no skips; tally=%#v", tally.skipped)
	}
	if len(tally.skipped) < 5 {
		t.Fatalf("matrix tally has %d distinct reasons, want >= 5; tally=%#v", len(tally.skipped), tally.skipped)
	}
}

func TestExtractWorkloadECSBindingNoServicesSkipsCensus(t *testing.T) {
	t.Parallel()

	// Scopes without ECS facts (every repo scope) short-circuit before any
	// census or lookup work: the census is never even consulted.
	rows, tally, _, err := ExtractWorkloadECSBindingRows(
		[]facts.Envelope{workloadCloudAWSResourceEnvelope("fact-other", map[string]any{
			"account_id":    ecsBindingTestAccount,
			"region":        "us-east-1",
			"resource_type": "aws_s3_bucket",
			"resource_id":   "bucket",
		})},
		ECSBindingCensusResult{Declarations: []ECSBindingDeclaration{
			ecsBindingDeclaration("repo-app", "main.tf", "api", `"api"`, `"arn:aws:ecs:us-east-1:111122223333:cluster/prod"`, nil),
		}},
		nil,
	)
	if err != nil {
		t.Fatalf("ExtractWorkloadECSBindingRows returned error: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("non-ECS scope bound %d rows, want 0", len(rows))
	}
	_ = tally
}

func ecsBindingRealTfstateClaimFixture(t *testing.T, repoID string) cloudjoin.ECSTfstateClaim {
	t.Helper()
	resolver, err := terraformstate.LoadPackagedSchemaResolver(terraformschema.DefaultSchemaDir())
	if err != nil {
		t.Fatalf("LoadPackagedSchemaResolver: %v", err)
	}
	key, err := redact.NewKey([]byte("ecs-binding-test-redaction-key"))
	if err != nil {
		t.Fatalf("NewKey: %v", err)
	}
	rules, err := redact.NewRuleSet("tfstate-v1", []string{"password"})
	if err != nil {
		t.Fatalf("NewRuleSet: %v", err)
	}
	stScope, err := scope.NewTerraformStateSnapshotScope("", "s3", "s3://prod-tfstate/orders/terraform.tfstate", nil)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotScope: %v", err)
	}
	observedAt := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	stGen, err := scope.NewTerraformStateSnapshotGeneration(stScope.ScopeID, 42, "lineage-orders", observedAt)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotGeneration: %v", err)
	}
	rawState := `{
		"version": 4,
		"serial": 42,
		"lineage": "lineage-orders",
		"resources": [{
			"module": "module.ecs",
			"mode": "managed",
			"type": "aws_ecs_service",
			"name": "orders",
			"provider": "provider[\"registry.terraform.io/hashicorp/aws\"]",
			"instances": [{
				"schema_version": 0,
				"attributes": {
					"id": "arn:aws:ecs:us-east-1:111122223333:service/prod/orders",
					"name": "orders",
					"cluster": "arn:aws:ecs:us-east-1:111122223333:cluster/prod"
				}
			}]
		}]
	}`
	parsed, err := terraformstate.Parse(context.Background(), strings.NewReader(rawState), terraformstate.ParseOptions{
		Scope:          stScope,
		Generation:     stGen,
		Source:         terraformstate.StateKey{BackendKind: terraformstate.BackendS3, Locator: "s3://prod-tfstate/orders/terraform.tfstate"},
		ObservedAt:     observedAt,
		RedactionKey:   key,
		RedactionRules: rules,
		SchemaResolver: resolver,
		FencingToken:   42,
	})
	if err != nil {
		t.Fatalf("terraformstate.Parse: %v", err)
	}
	for _, env := range parsed.Facts {
		if env.FactKind != "terraform_state_resource" {
			continue
		}
		if _, hasRepo := env.Payload["repo_id"]; hasRepo {
			t.Fatalf("real terraform_state_resource must not have repo_id key: %+v", env.Payload)
		}
		if _, hasPath := env.Payload["path"]; hasPath {
			t.Fatalf("real terraform_state_resource must not have path key: %+v", env.Payload)
		}
		attrs, _ := env.Payload["attributes"].(map[string]any)
		serviceARN, _ := attrs["arn"].(string)
		if serviceARN == "" {
			if id, _ := attrs["id"].(string); strings.HasPrefix(id, "arn:") {
				serviceARN = id
			}
		}
		if serviceARN == "" {
			t.Fatalf("expected ARN in attributes.id, got attributes=%+v", attrs)
		}
		return cloudjoin.ECSTfstateClaim{
			ScopeID:    env.ScopeID,
			Name:       anyToString(attrs["name"]),
			Cluster:    anyToString(attrs["cluster"]),
			RepoID:     repoID,
			Address:    anyToString(env.Payload["address"]),
			ServiceARN: serviceARN,
		}
	}
	t.Fatal("parsed tfstate produced no terraform_state_resource fact")
	return cloudjoin.ECSTfstateClaim{}
}

func TestExtractWorkloadECSBindingRealTfstatePayloadAndCorroboration(t *testing.T) {
	t.Parallel()

	const digest = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	claim := ecsBindingRealTfstateClaimFixture(t, "repo-orders")
	svcNoEnvTag := ecsBindingServiceEnvelope("fact-svc-orders", "orders", "prod", nil)
	taskCorr := ecsBindingTaskEnvelope("fact-task-orders", "orders", "prod", []string{digest})

	// F-04 negative: unique tfstate claim without running ECR task MUST fail closed.
	uncorrRows, uncorrTally, _, err := ExtractWorkloadECSBindingRowsWithTfstate(
		[]facts.Envelope{svcNoEnvTag},
		ECSBindingCensusResult{Complete: true, Declarations: []ECSBindingDeclaration{
			ecsBindingDeclaration("repo-orders", "envs/prod/ecs/main.tf", "orders", `"orders"`, `"prod"`, nil),
		}},
		cloudjoin.ECSTfstateResult{Complete: true, Claims: []cloudjoin.ECSTfstateClaim{claim}},
		map[string][]string{"orders": {"prod"}},
	)
	if err != nil {
		t.Fatalf("uncorroborated tfstate error = %v", err)
	}
	if len(uncorrRows) != 0 || uncorrTally.skipped[ecsBindingSkipUncorroborated] != 1 {
		t.Fatalf("uncorroborated tfstate must skip with %s: rows=%d tally=%#v",
			ecsBindingSkipUncorroborated, len(uncorrRows), uncorrTally.skipped)
	}

	// F-01 positive + Terragrunt env precedence: real tfstate claim (Path="")
	// composes with HCL module declaration + Terragrunt environment input.
	tgCensus := ECSBindingCensusResult{
		Complete: true,
		Declarations: []ECSBindingDeclaration{
			ecsBindingDeclaration("repo-orders", "envs/prod/ecs/main.tf", "orders", `"orders"`, "var.cluster_arn", nil),
			{RepoID: "repo-orders", Path: "envs/prod/ecs/variables.tf", EntityType: "TerraformVariable", EntityName: "cluster_arn", Metadata: map[string]any{"name": "cluster_arn", "default": `"prod"`}},
			{RepoID: "repo-orders", Path: "envs/prod/terragrunt.hcl", EntityType: "TerragruntConfig", EntityName: "terragrunt", Metadata: map[string]any{"terraform_source": "./ecs"}},
			{RepoID: "repo-orders", Path: "envs/prod/terragrunt.hcl", EntityType: "TerragruntInput", EntityName: "environment", Metadata: map[string]any{"name": "environment", "value": `"prod"`}},
		},
	}
	// Match address aws_ecs_service.orders (without EntityName override in helper)
	tgCensus.Declarations[0].EntityName = "aws_ecs_service.orders"
	rows, tally, _, err := ExtractWorkloadECSBindingRowsWithTfstate(
		[]facts.Envelope{svcNoEnvTag, taskCorr},
		tgCensus,
		cloudjoin.ECSTfstateResult{Complete: true, Claims: []cloudjoin.ECSTfstateClaim{claim}},
		nil,
	)
	if err != nil {
		t.Fatalf("real tfstate + terragrunt error = %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("real tfstate + terragrunt: rows=%d want 1; tally=%#v", len(rows), tally.skipped)
	}
	if got := anyToString(rows[0]["relationship_basis"]); got != ecsBindingBasisTfstate {
		t.Errorf("basis = %q, want %q", got, ecsBindingBasisTfstate)
	}
	if got := anyToString(rows[0]["environment"]); got != "prod" {
		t.Errorf("environment = %q, want prod via Terragrunt fallback", got)
	}
	if got := anyToString(rows[0]["declaration_repo_id"]); got != "repo-orders" {
		t.Errorf("declaration_repo_id = %q, want repo-orders", got)
	}
	if got := anyToString(rows[0]["declaration_path"]); got != "envs/prod/ecs/main.tf" {
		t.Errorf("declaration_path = %q, want envs/prod/ecs/main.tf", got)
	}

	// F-01 conflict: Terragrunt input disagrees with AWS service tag -> fail closed.
	svcProdTag := ecsBindingServiceEnvelope("fact-svc-orders-tag", "orders", "prod", map[string]any{"environment": "staging"})
	conflictRows, conflictTally, _, err := ExtractWorkloadECSBindingRowsWithTfstate(
		[]facts.Envelope{svcProdTag, taskCorr},
		tgCensus,
		cloudjoin.ECSTfstateResult{Complete: true, Claims: []cloudjoin.ECSTfstateClaim{claim}},
		nil,
	)
	if err != nil {
		t.Fatalf("conflict tfstate + terragrunt error = %v", err)
	}
	if len(conflictRows) != 0 || conflictTally.skipped[ecsBindingSkipEnvironmentConflict] != 1 {
		t.Fatalf("expected environment conflict fail-closed: rows=%d tally=%#v", len(conflictRows), conflictTally.skipped)
	}

	// F-01 ambiguous backend owner: fail closed.
	ambigClaim := claim
	ambigClaim.RepoID = ""
	ambigClaim.RepoAmbiguous = true
	ambigRows, ambigTally, _, err := ExtractWorkloadECSBindingRowsWithTfstate(
		[]facts.Envelope{svcNoEnvTag, taskCorr},
		tgCensus,
		cloudjoin.ECSTfstateResult{Complete: true, Claims: []cloudjoin.ECSTfstateClaim{ambigClaim}},
		nil,
	)
	if err != nil {
		t.Fatalf("ambiguous repo tfstate error = %v", err)
	}
	if len(ambigRows) != 0 || ambigTally.skipped[ecsBindingSkipDuplicateTfstate] != 1 {
		t.Fatalf("expected ambiguous backend owner fail-closed: rows=%d tally=%#v", len(ambigRows), ambigTally.skipped)
	}
}

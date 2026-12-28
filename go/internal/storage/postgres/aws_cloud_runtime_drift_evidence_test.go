// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/cloudruntime"
	"github.com/eshu-hq/eshu/go/internal/correlation/drift/tfconfigstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fixtures"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
)

type stubAWSRuntimeDriftConfigResolver struct {
	anchors      map[string]tfstatebackend.CommitAnchor
	calls        []string
	err          error
	errByBackend map[string]error
}

func (s *stubAWSRuntimeDriftConfigResolver) ResolveConfigCommitForBackend(
	_ context.Context,
	backendKind string,
	locatorHash string,
) (tfstatebackend.CommitAnchor, error) {
	s.calls = append(s.calls, backendKind+":"+locatorHash)
	if err := s.errByBackend[backendKind+":"+locatorHash]; err != nil {
		return tfstatebackend.CommitAnchor{}, err
	}
	if s.err != nil {
		return tfstatebackend.CommitAnchor{}, s.err
	}
	anchor, ok := s.anchors[backendKind+":"+locatorHash]
	if !ok {
		return tfstatebackend.CommitAnchor{}, tfstatebackend.ErrNoConfigRepoOwnsBackend
	}
	return anchor, nil
}

func TestPostgresAWSCloudRuntimeDriftEvidenceLoaderJoinsCloudStateAndConfig(t *testing.T) {
	t.Parallel()

	const (
		awsScopeID    = "aws:123456789012:us-east-1:lambda"
		awsGeneration = "aws-gen-1"
		stateScopeID  = "state_snapshot:s3:hash-xyz"
		stateGen      = "state-gen-1"
		configScopeID = "repository:infra"
		configGen     = "config-gen-1"
	)
	orphanARN := "arn:aws:iam::123456789012:role/orphan"
	unmanagedARN := "arn:aws:lambda:us-east-1:123456789012:function:unmanaged"
	managedARN := "arn:aws:s3:::managed-bucket"

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				{orphanARN, []byte(`{
					"arn":"` + orphanARN + `",
					"resource_id":"orphan",
					"resource_type":"aws_iam_role",
					"tags":{"Environment":"prod"}
				}`)},
				{unmanagedARN, []byte(`{
					"arn":"` + unmanagedARN + `",
					"resource_id":"unmanaged",
					"resource_type":"aws_lambda_function",
					"tags":{"Owner":"platform"}
				}`)},
				{managedARN, []byte(`{
					"arn":"` + managedARN + `",
					"resource_id":"managed-bucket",
					"resource_type":"aws_s3_bucket",
					"tags":{"Environment":"prod"}
				}`)},
			}},
			{rows: [][]any{
				{stateScopeID, stateGen, "aws_lambda_function.unmanaged", fixtureAWSRuntimeStatePayload(
					"aws_lambda_function.unmanaged", "aws_lambda_function", unmanagedARN,
				)},
				{stateScopeID, stateGen, "aws_s3_bucket.managed", fixtureAWSRuntimeStatePayload(
					"aws_s3_bucket.managed", "aws_s3_bucket", managedARN,
				)},
			}},
			// Module-prefix walk for configScopeID/configGen.
			{rows: [][]any{}},
			// Config-side terraform_resources rows. Only the managed state
			// address is declared; unmanaged stays cloud+state without config.
			{rows: [][]any{{
				fixtures.ConfigResourcesArray(fixtures.ConfigParserRow("aws_s3_bucket", "managed")),
			}}},
		},
	}
	resolver := &stubAWSRuntimeDriftConfigResolver{
		anchors: map[string]tfstatebackend.CommitAnchor{
			"s3:hash-xyz": {
				RepoID:      "infra",
				ScopeID:     configScopeID,
				CommitID:    configGen,
				BackendKind: "s3",
				LocatorHash: "hash-xyz",
			},
		},
	}
	loader := PostgresAWSCloudRuntimeDriftEvidenceLoader{
		DB:             db,
		ConfigResolver: resolver,
	}

	rows, err := loader.LoadAWSCloudRuntimeDriftEvidence(context.Background(), awsScopeID, awsGeneration)
	if err != nil {
		t.Fatalf("LoadAWSCloudRuntimeDriftEvidence() error = %v, want nil", err)
	}
	if got, want := len(rows), 3; got != want {
		t.Fatalf("len(rows) = %d, want %d", got, want)
	}
	byARN := make(map[string]bool, len(rows))
	for _, row := range rows {
		byARN[row.ARN] = true
		switch row.ARN {
		case orphanARN:
			if row.Cloud == nil || row.State != nil || row.Config != nil {
				t.Fatalf("orphan row = %#v, want cloud only", row)
			}
			if got, want := row.Cloud.Tags["Environment"], "prod"; got != want {
				t.Fatalf("orphan cloud tag = %q, want %q", got, want)
			}
		case unmanagedARN:
			if row.Cloud == nil || row.State == nil || row.Config != nil {
				t.Fatalf("unmanaged row = %#v, want cloud+state only", row)
			}
			if got, want := row.State.Address, "aws_lambda_function.unmanaged"; got != want {
				t.Fatalf("unmanaged state address = %q, want %q", got, want)
			}
		case managedARN:
			if row.Cloud == nil || row.State == nil || row.Config == nil {
				t.Fatalf("managed row = %#v, want cloud+state+config", row)
			}
			if got, want := row.Config.Address, "aws_s3_bucket.managed"; got != want {
				t.Fatalf("managed config address = %q, want %q", got, want)
			}
		default:
			t.Fatalf("unexpected row ARN %q", row.ARN)
		}
	}
	for _, arn := range []string{orphanARN, unmanagedARN, managedARN} {
		if !byARN[arn] {
			t.Fatalf("missing row for ARN %q", arn)
		}
	}
	if got, want := resolver.calls, []string{"s3:hash-xyz"}; len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("resolver calls = %#v, want %#v", got, want)
	}
	if got, want := len(db.queries), 4; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
	stateJoin := db.queries[1]
	if !strings.Contains(stateJoin.query, "jsonb_array_elements_text($3::jsonb)") {
		t.Fatalf("state join is not bounded by AWS ARN allowlist:\n%s", stateJoin.query)
	}
	if got, want := stateJoin.args[0], awsScopeID; got != want {
		t.Fatalf("state join aws scope arg = %v, want %v", got, want)
	}
	if got, want := stateJoin.args[1], awsGeneration; got != want {
		t.Fatalf("state join aws generation arg = %v, want %v", got, want)
	}
}

func TestPostgresAWSCloudRuntimeDriftEvidenceLoaderMarksUnknownAndAmbiguousMatches(t *testing.T) {
	t.Parallel()

	const (
		awsScopeID       = "aws:123456789012:us-east-1:lambda"
		awsGeneration    = "aws-gen-1"
		unknownScopeID   = "state_snapshot:s3:missing-owner"
		ambiguousScopeID = "state_snapshot:s3:ambiguous-owner"
		stateGen         = "state-gen-1"
	)
	unknownARN := "arn:aws:lambda:us-east-1:123456789012:function:unknown"
	ambiguousARN := "arn:aws:s3:::ambiguous-bucket"

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				{unknownARN, []byte(`{
					"arn":"` + unknownARN + `",
					"resource_id":"unknown",
					"resource_type":"aws_lambda_function"
				}`)},
				{ambiguousARN, []byte(`{
					"arn":"` + ambiguousARN + `",
					"resource_id":"ambiguous-bucket",
					"resource_type":"aws_s3_bucket"
				}`)},
			}},
			{rows: [][]any{
				{unknownScopeID, stateGen, "aws_lambda_function.unknown", fixtureAWSRuntimeStatePayload(
					"aws_lambda_function.unknown", "aws_lambda_function", unknownARN,
				)},
				{ambiguousScopeID, stateGen, "aws_s3_bucket.ambiguous_a", fixtureAWSRuntimeStatePayload(
					"aws_s3_bucket.ambiguous_a", "aws_s3_bucket", ambiguousARN,
				)},
				{ambiguousScopeID, stateGen, "aws_s3_bucket.ambiguous_b", fixtureAWSRuntimeStatePayload(
					"aws_s3_bucket.ambiguous_b", "aws_s3_bucket", ambiguousARN,
				)},
			}},
		},
	}
	resolver := &stubAWSRuntimeDriftConfigResolver{
		errByBackend: map[string]error{
			"s3:ambiguous-owner": tfstatebackend.ErrAmbiguousBackendOwner,
		},
	}
	loader := PostgresAWSCloudRuntimeDriftEvidenceLoader{
		DB:             db,
		ConfigResolver: resolver,
	}

	rows, err := loader.LoadAWSCloudRuntimeDriftEvidence(context.Background(), awsScopeID, awsGeneration)
	if err != nil {
		t.Fatalf("LoadAWSCloudRuntimeDriftEvidence() error = %v, want nil", err)
	}
	if got, want := len(rows), 2; got != want {
		t.Fatalf("len(rows) = %d, want %d", got, want)
	}
	for _, row := range rows {
		switch row.ARN {
		case unknownARN:
			if got, want := row.FindingKind, cloudruntime.FindingKindUnknownCloudResource; got != want {
				t.Fatalf("unknown row FindingKind = %q, want %q", got, want)
			}
			if row.Config != nil {
				t.Fatalf("unknown row Config = %#v, want nil", row.Config)
			}
		case ambiguousARN:
			if got, want := row.FindingKind, cloudruntime.FindingKindAmbiguousCloudResource; got != want {
				t.Fatalf("ambiguous row FindingKind = %q, want %q", got, want)
			}
			if !stringSliceContains(row.WarningFlags, "ambiguous_terraform_state_owner") {
				t.Fatalf("ambiguous row warnings = %#v, want state-owner warning", row.WarningFlags)
			}
		default:
			t.Fatalf("unexpected ARN %q", row.ARN)
		}
	}
}

func TestPostgresAWSCloudRuntimeDriftEvidenceLoaderSkipsStateJoinWithoutAWSRows(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{{rows: [][]any{}}},
	}
	loader := PostgresAWSCloudRuntimeDriftEvidenceLoader{
		DB:             db,
		ConfigResolver: &stubAWSRuntimeDriftConfigResolver{},
	}

	rows, err := loader.LoadAWSCloudRuntimeDriftEvidence(context.Background(), "aws:scope", "aws-gen")
	if err != nil {
		t.Fatalf("LoadAWSCloudRuntimeDriftEvidence() error = %v, want nil", err)
	}
	if len(rows) != 0 {
		t.Fatalf("len(rows) = %d, want 0", len(rows))
	}
	if got, want := len(db.queries), 1; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
}

func TestPostgresAWSCloudRuntimeDriftEvidenceLoaderRedactsDecodeFailureResourceLogs(t *testing.T) {
	t.Parallel()

	rawARN := "arn:aws:lambda:us-east-1:123456789012:function:prod-payments-secret-sync"
	var logs bytes.Buffer
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{{rows: [][]any{
			{rawARN, []byte(`{"arn":`)},
		}}},
	}
	loader := PostgresAWSCloudRuntimeDriftEvidenceLoader{
		DB:     db,
		Logger: slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})),
	}

	rows, err := loader.LoadAWSCloudRuntimeDriftEvidence(context.Background(), "aws:scope", "aws-gen")
	if err != nil {
		t.Fatalf("LoadAWSCloudRuntimeDriftEvidence() error = %v, want nil", err)
	}
	if len(rows) != 0 {
		t.Fatalf("len(rows) = %d, want 0 after decode skip", len(rows))
	}
	logText := logs.String()
	for _, leaked := range []string{rawARN, "prod-payments-secret-sync", `"resource.identity":`} {
		if strings.Contains(logText, leaked) {
			t.Fatalf("decode failure log leaked %q:\n%s", leaked, logText)
		}
	}
	for _, want := range []string{
		"resource.fingerprint",
		"resource.identity_kind",
		"aws_arn",
		"resource.type",
		"lambda:function",
		"aws_resource_payload_decode",
	} {
		if !strings.Contains(logText, want) {
			t.Fatalf("decode failure log missing %q:\n%s", want, logText)
		}
	}
}

// TestPostgresAWSCloudRuntimeDriftEvidenceLoaderFlagsDegradedContainerImages
// proves the loader surfaces "container_images_unreadable" on a row whose
// Terraform-state container_definitions attribute exists but could not be
// read -- the terraform-state collector's fail-closed redaction marker
// (a JSON object in place of the expected JSON string) is exactly this shape
// (#5837). Without this test, deleting containerImagesUnreadableWarning's
// body (aws_cloud_runtime_drift_value_attributes.go:166) changes nothing any
// test observes.
func TestPostgresAWSCloudRuntimeDriftEvidenceLoaderFlagsDegradedContainerImages(t *testing.T) {
	t.Parallel()

	const (
		awsScopeID    = "aws:123456789012:us-east-1:ecs"
		awsGeneration = "aws-gen-1"
		stateScopeID  = "state_snapshot:s3:degraded-owner"
		stateGen      = "state-gen-1"
	)
	taskDefARN := "arn:aws:ecs:us-east-1:123456789012:task-definition/prod-worker:3"

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				{taskDefARN, []byte(`{
					"arn":"` + taskDefARN + `",
					"resource_id":"prod-worker",
					"resource_type":"aws_ecs_task_definition"
				}`)},
			}},
			{rows: [][]any{
				{stateScopeID, stateGen, "aws_ecs_task_definition.worker", []byte(`{
					"address":"aws_ecs_task_definition.worker",
					"mode":"managed",
					"type":"aws_ecs_task_definition",
					"name":"worker",
					"attributes":{
						"arn":"` + taskDefARN + `",
						"container_definitions":{"redacted":true}
					}
				}`)},
			}},
		},
	}
	loader := PostgresAWSCloudRuntimeDriftEvidenceLoader{
		DB:             db,
		ConfigResolver: &stubAWSRuntimeDriftConfigResolver{},
	}

	rows, err := loader.LoadAWSCloudRuntimeDriftEvidence(context.Background(), awsScopeID, awsGeneration)
	if err != nil {
		t.Fatalf("LoadAWSCloudRuntimeDriftEvidence() error = %v, want nil", err)
	}
	if got, want := len(rows), 1; got != want {
		t.Fatalf("len(rows) = %d, want %d", got, want)
	}
	row := rows[0]
	if row.State == nil || !row.State.ContainerImagesDegraded {
		t.Fatalf("row.State = %#v, want ContainerImagesDegraded=true", row.State)
	}
	if !stringSliceContains(row.WarningFlags, "container_images_unreadable") {
		t.Fatalf("row.WarningFlags = %#v, want container_images_unreadable", row.WarningFlags)
	}
	if stringSliceContains(row.WarningFlags, "container_images_truncated") {
		t.Fatalf("row.WarningFlags = %#v, want no truncation warning for a degraded (not truncated) row", row.WarningFlags)
	}
}

func TestPostgresAWSCloudRuntimeDriftEvidenceLoaderRequiresDatabase(t *testing.T) {
	t.Parallel()

	_, err := PostgresAWSCloudRuntimeDriftEvidenceLoader{}.LoadAWSCloudRuntimeDriftEvidence(
		context.Background(),
		"aws:scope",
		"aws-gen",
	)
	if err == nil {
		t.Fatal("LoadAWSCloudRuntimeDriftEvidence() error = nil, want missing database error")
	}
}

func TestPostgresAWSCloudRuntimeDriftEvidenceLoaderNilResolverMarksUnknown(t *testing.T) {
	t.Parallel()

	loader := PostgresAWSCloudRuntimeDriftEvidenceLoader{DB: reanchorDriftDB()}
	rows, err := loader.LoadAWSCloudRuntimeDriftEvidence(context.Background(), "aws:scope", "aws-gen")
	if err != nil {
		t.Fatalf("LoadAWSCloudRuntimeDriftEvidence() error = %v, want nil", err)
	}
	if len(rows) != 1 || rows[0].FindingKind != cloudruntime.FindingKindUnknownCloudResource {
		t.Fatalf("rows = %#v, want single unknown cloud resource when ConfigResolver is nil", rows)
	}
}

func TestPostgresAWSCloudRuntimeDriftEvidenceLoaderWrapsUnexpectedResolverError(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("resolver db offline")
	resolver := &stubAWSRuntimeDriftConfigResolver{err: sentinel}
	loader := PostgresAWSCloudRuntimeDriftEvidenceLoader{DB: reanchorDriftDB(), ConfigResolver: resolver}
	_, err := loader.LoadAWSCloudRuntimeDriftEvidence(context.Background(), "aws:scope", "aws-gen")
	if !errors.Is(err, sentinel) {
		t.Fatalf("LoadAWSCloudRuntimeDriftEvidence() error = %v, want wrapped %v", err, sentinel)
	}
	if got := len(resolver.calls); got != 1 {
		t.Fatalf("resolver calls = %d, want 1", got)
	}
}

func fixtureAWSRuntimeStatePayload(address, resourceType, arn string) []byte {
	return []byte(`{
		"address":"` + address + `",
		"mode":"managed",
		"type":"` + resourceType + `",
		"name":"runtime",
		"attributes":{"arn":"` + arn + `"}
	}`)
}

func stringSliceContains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestPostgresAWSCloudRuntimeDriftEvidenceLoaderResolvesExternalRegistryModuleAndPreservesMissingModule(t *testing.T) {
	t.Parallel()

	const (
		awsScopeID    = "aws:123456789012:us-east-1:rds"
		awsGeneration = "aws-gen-ext-1"
		stateScopeID  = "state_snapshot:s3:hash-ext"
		stateGen      = "state-gen-ext-1"
		configScopeID = "repository:stack-infra"
		configGen     = "config-gen-ext-1"
	)
	registryARN := "arn:aws:rds:us-east-1:123456789012:db:cluster-inst-0"
	deletedModARN := "arn:aws:s3:::orphaned-module-bucket"
	localDeletedARN := "arn:aws:s3:::local-deleted-bucket"

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				{registryARN, []byte(`{"arn":"` + registryARN + `","resource_id":"cluster-inst-0","resource_type":"aws_rds_cluster_instance"}`)},
				{deletedModARN, []byte(`{"arn":"` + deletedModARN + `","resource_id":"orphaned-module-bucket","resource_type":"aws_s3_bucket"}`)},
				{localDeletedARN, []byte(`{"arn":"` + localDeletedARN + `","resource_id":"local-deleted-bucket","resource_type":"aws_s3_bucket"}`)},
			}},
			{rows: [][]any{
				{stateScopeID, stateGen, "module.db_cluster.aws_rds_cluster_instance.this[0]", fixtureAWSRuntimeStatePayload(
					"module.db_cluster.aws_rds_cluster_instance.this[0]", "aws_rds_cluster_instance", registryARN,
				)},
				{stateScopeID, stateGen, "module.deleted_mod.aws_s3_bucket.x", fixtureAWSRuntimeStatePayload(
					"module.deleted_mod.aws_s3_bucket.x", "aws_s3_bucket", deletedModARN,
				)},
				{stateScopeID, stateGen, "module.local_mod.aws_s3_bucket.deleted", fixtureAWSRuntimeStatePayload(
					"module.local_mod.aws_s3_bucket.deleted", "aws_s3_bucket", localDeletedARN,
				)},
			}},
			// Module calls declared in owning stack repo.
			{rows: [][]any{{[]byte(`[
				{"name":"db_cluster","source":"registry.example/org/rds-cluster/aws","path":"main.tf","uid":"mod-uid-db-cluster","line_number":10},
				{"name":"local_mod","source":"./modules/local","path":"main.tf","uid":"mod-uid-local","line_number":20}
			]`)}}},
			// Config-side terraform_resources rows: neither the opaque registry resource
			// nor the deleted local-module resource is declared as a local terraform_resource.
			{rows: [][]any{}},
		},
	}
	resolver := &stubAWSRuntimeDriftConfigResolver{
		anchors: map[string]tfstatebackend.CommitAnchor{
			"s3:hash-ext": {
				RepoID:      "stack-infra",
				ScopeID:     configScopeID,
				CommitID:    configGen,
				BackendKind: "s3",
				LocatorHash: "hash-ext",
			},
		},
	}
	loader := PostgresAWSCloudRuntimeDriftEvidenceLoader{
		DB:             db,
		ConfigResolver: resolver,
	}

	rows, err := loader.LoadAWSCloudRuntimeDriftEvidence(context.Background(), awsScopeID, awsGeneration)
	if err != nil {
		t.Fatalf("LoadAWSCloudRuntimeDriftEvidence() error = %v, want nil", err)
	}
	if len(rows) != 3 {
		t.Fatalf("len(rows) = %d, want 3", len(rows))
	}
	byARN := map[string]cloudruntime.AddressedRow{}
	for _, r := range rows {
		byARN[r.ARN] = r
	}

	regRow := byARN[registryARN]
	if regRow.Config == nil {
		t.Fatalf("external registry module row Config = nil, want resolved module backing")
	}
	if kind := cloudruntime.Classify(regRow.Cloud, regRow.State, regRow.Config); kind != "" {
		t.Fatalf("external registry module Classify() = %q, want empty (not unmanaged_cloud_resource)", kind)
	}

	deletedRow := byARN[deletedModARN]
	if deletedRow.Config != nil {
		t.Fatalf("removed module call row Config = %#v, want nil", deletedRow.Config)
	}
	if kind := cloudruntime.Classify(deletedRow.Cloud, deletedRow.State, deletedRow.Config); kind != cloudruntime.FindingKindUnmanagedCloudResource {
		t.Fatalf("removed module call Classify() = %q, want %q", kind, cloudruntime.FindingKindUnmanagedCloudResource)
	}

	localDelRow := byARN[localDeletedARN]
	if localDelRow.Config != nil {
		t.Fatalf("deleted local-module resource row Config = %#v, want nil", localDelRow.Config)
	}
	if kind := cloudruntime.Classify(localDelRow.Cloud, localDelRow.State, localDelRow.Config); kind != cloudruntime.FindingKindUnmanagedCloudResource {
		t.Fatalf("deleted local-module resource Classify() = %q, want %q", kind, cloudruntime.FindingKindUnmanagedCloudResource)
	}
}

func TestPostgresAWSCloudRuntimeDriftEvidenceLoaderResolvesCrossRepoGitModuleAndAmbiguity(t *testing.T) {
	t.Parallel()

	const (
		awsScopeID    = "aws:123456789012:us-east-1:rds"
		awsGeneration = "aws-gen-git-1"
		stateScopeID  = "state_snapshot:s3:hash-git"
		stateGen      = "state-gen-git-1"
		configScopeID = "repository:stack-infra"
		configGen     = "config-gen-git-1"
	)
	indexedGitARN := "arn:aws:rds:us-east-1:123456789012:db:git-indexed-0"
	unindexedGitARN := "arn:aws:s3:::git-unindexed-bucket"
	ambiguousModARN := "arn:aws:s3:::ambiguous-module-bucket"
	orphanARN := "arn:aws:s3:::truly-orphaned-bucket"

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			// 1. AWS runtime resources
			{rows: [][]any{
				{indexedGitARN, []byte(`{"arn":"` + indexedGitARN + `","resource_id":"git-indexed-0","resource_type":"aws_rds_cluster_instance"}`)},
				{unindexedGitARN, []byte(`{"arn":"` + unindexedGitARN + `","resource_id":"git-unindexed-bucket","resource_type":"aws_s3_bucket"}`)},
				{ambiguousModARN, []byte(`{"arn":"` + ambiguousModARN + `","resource_id":"ambiguous-module-bucket","resource_type":"aws_s3_bucket"}`)},
				{orphanARN, []byte(`{"arn":"` + orphanARN + `","resource_id":"truly-orphaned-bucket","resource_type":"aws_s3_bucket"}`)},
			}},
			// 2. Active terraform state resources
			{rows: [][]any{
				{stateScopeID, stateGen, "module.rds.aws_rds_cluster_instance.this[0]", fixtureAWSRuntimeStatePayload(
					"module.rds.aws_rds_cluster_instance.this[0]", "aws_rds_cluster_instance", indexedGitARN,
				)},
				{stateScopeID, stateGen, "module.unindexed_git.aws_s3_bucket.logs", fixtureAWSRuntimeStatePayload(
					"module.unindexed_git.aws_s3_bucket.logs", "aws_s3_bucket", unindexedGitARN,
				)},
				{stateScopeID, stateGen, "module.dup_mod.aws_s3_bucket.x", fixtureAWSRuntimeStatePayload(
					"module.dup_mod.aws_s3_bucket.x", "aws_s3_bucket", ambiguousModARN,
				)},
			}},
			// 3. Owning repo terraform_modules
			{rows: [][]any{{[]byte(`[
				{"name":"rds","source":"git::https://github.com/org/tf-rds.git//modules/cluster?ref=v1.0","path":"main.tf","uid":"mod-uid-rds","line_number":10},
				{"name":"unindexed_git","source":"git::https://github.com/org/not-indexed.git","path":"main.tf","uid":"mod-uid-unindexed","line_number":20},
				{"name":"dup_mod","source":"registry.example/org/mod-a/aws","path":"a/main.tf","uid":"mod-uid-dup-a","line_number":5},
				{"name":"dup_mod","source":"registry.example/org/mod-b/aws","path":"b/main.tf","uid":"mod-uid-dup-b","line_number":5}
			]`)}}},
			// 4. Owning repo terraform_resources (none for external modules)
			{rows: [][]any{}},
			// 5. Active git repository scopes (loaded lazily once for external_git calls)
			{rows: [][]any{
				{"repository:tf-rds", "tf-rds", "gen-rds-1", "https://github.com/org/tf-rds.git", "org/tf-rds"},
			}},
			// 6. Indexed module repo terraform_modules
			{rows: [][]any{}},
			// 7. Indexed module repo terraform_resources under modules/cluster
			{rows: [][]any{{[]byte(`[
				{"name":"aws_rds_cluster_instance.this","resource_type":"aws_rds_cluster_instance","resource_name":"this","path":"modules/cluster/main.tf","lang":"hcl","line_number":1}
			]`)}}},
		},
	}
	resolver := &stubAWSRuntimeDriftConfigResolver{
		anchors: map[string]tfstatebackend.CommitAnchor{
			"s3:hash-git": {
				RepoID:      "stack-infra",
				ScopeID:     configScopeID,
				CommitID:    configGen,
				BackendKind: "s3",
				LocatorHash: "hash-git",
			},
		},
	}
	loader := PostgresAWSCloudRuntimeDriftEvidenceLoader{DB: db, ConfigResolver: resolver}

	rows, err := loader.LoadAWSCloudRuntimeDriftEvidence(context.Background(), awsScopeID, awsGeneration)
	if err != nil {
		t.Fatalf("LoadAWSCloudRuntimeDriftEvidence() error = %v", err)
	}
	byARN := map[string]cloudruntime.AddressedRow{}
	for _, r := range rows {
		byARN[r.ARN] = r
	}

	gitIndexed := byARN[indexedGitARN]
	if gitIndexed.Config == nil || gitIndexed.Config.ModuleBacking == nil {
		t.Fatalf("indexed git module row Config = %#v, want cross-repo ModuleBacking", gitIndexed.Config)
	}
	if gitIndexed.Config.ScopeID != "repository:tf-rds" || gitIndexed.Config.ModuleBacking.ResolvedResourceRepoID != "tf-rds" {
		t.Fatalf("indexed git module Config = %#v, want ScopeID=repository:tf-rds ResolvedResourceRepoID=tf-rds", gitIndexed.Config)
	}
	if kind := cloudruntime.Classify(gitIndexed.Cloud, gitIndexed.State, gitIndexed.Config); kind != "" {
		t.Fatalf("indexed git module Classify() = %q, want empty", kind)
	}

	gitFallback := byARN[unindexedGitARN]
	if gitFallback.Config == nil || gitFallback.Config.ModuleBacking == nil {
		t.Fatalf("unindexed git module fallback Config = %#v, want owning TerraformModule backing", gitFallback.Config)
	}
	if gitFallback.Config.ScopeID != configScopeID || gitFallback.Config.Address != "module.unindexed_git" || gitFallback.Config.ModuleBacking.ResolvedResourceRepoID != "" {
		t.Fatalf("unindexed git fallback Config = %#v, want owning module declaration fallback", gitFallback.Config)
	}
	if kind := cloudruntime.Classify(gitFallback.Cloud, gitFallback.State, gitFallback.Config); kind != "" {
		t.Fatalf("unindexed git module Classify() = %q, want empty", kind)
	}

	ambRow := byARN[ambiguousModARN]
	if ambRow.FindingKind != cloudruntime.FindingKindAmbiguousCloudResource {
		t.Fatalf("ambiguous module FindingKind = %q, want %q", ambRow.FindingKind, cloudruntime.FindingKindAmbiguousCloudResource)
	}
	if !stringSliceContains(ambRow.WarningFlags, "ambiguous_terraform_module_call") {
		t.Fatalf("ambiguous module WarningFlags = %#v, want ambiguous_terraform_module_call", ambRow.WarningFlags)
	}

	orphanRow := byARN[orphanARN]
	if kind := cloudruntime.Classify(orphanRow.Cloud, orphanRow.State, orphanRow.Config); kind != cloudruntime.FindingKindOrphanedCloudResource {
		t.Fatalf("orphan row Classify() = %q, want %q", kind, cloudruntime.FindingKindOrphanedCloudResource)
	}
}

func TestPostgresAWSCloudRuntimeDriftEvidenceLoaderHandlesSecondaryModuleGenerationMismatch(t *testing.T) {
	t.Parallel()

	const (
		awsScopeID    = "aws:123456789012:us-east-1:rds"
		awsGeneration = "aws-gen-sec-1"
		stateScopeID  = "state_snapshot:s3:hash-sec"
		stateGen      = "state-gen-sec-1"
		configScopeID = "repository:stack-infra"
		configGen     = "config-gen-sec-1"
	)
	arn1 := "arn:aws:rds:us-east-1:123456789012:db:reanchor-ok"
	arn2 := "arn:aws:rds:us-east-1:123456789012:db:persistent-mismatch"

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			// 1. AWS runtime resources
			{rows: [][]any{
				{arn1, []byte(`{"arn":"` + arn1 + `","resource_id":"reanchor-ok","resource_type":"aws_rds_cluster_instance"}`)},
				{arn2, []byte(`{"arn":"` + arn2 + `","resource_id":"persistent-mismatch","resource_type":"aws_rds_cluster_instance"}`)},
			}},
			// 2. Active terraform state resources
			{rows: [][]any{
				{stateScopeID, stateGen, "module.rds_ok.aws_rds_cluster_instance.this[0]", fixtureAWSRuntimeStatePayload(
					"module.rds_ok.aws_rds_cluster_instance.this[0]", "aws_rds_cluster_instance", arn1,
				)},
				{stateScopeID, stateGen, "module.rds_racy.aws_rds_cluster_instance.this[0]", fixtureAWSRuntimeStatePayload(
					"module.rds_racy.aws_rds_cluster_instance.this[0]", "aws_rds_cluster_instance", arn2,
				)},
			}},
			// 3. Active git repository scopes
			{rows: [][]any{
				{"repository:tf-rds-ok", "tf-rds-ok", "gen-ok-stale", "https://github.com/org/tf-rds-ok.git", "org/tf-rds-ok"},
				{"repository:tf-rds-racy", "tf-rds-racy", "gen-racy-1", "https://github.com/org/tf-rds-racy.git", "org/tf-rds-racy"},
			}},
		},
	}

	stackModules, err := tfstate.ModuleEntriesFromPayloads([][]byte{[]byte(`[
		{"name":"rds_ok","source":"git::https://github.com/org/tf-rds-ok.git","path":"main.tf","uid":"mod-uid-ok","line_number":10},
		{"name":"rds_racy","source":"git::https://github.com/org/tf-rds-racy.git","path":"main.tf","uid":"mod-uid-racy","line_number":20}
	]`)})
	if err != nil {
		t.Fatalf("ModuleEntriesFromPayloads() error = %v", err)
	}

	overlaid := func(_ context.Context, scopeID, generationID string) (tfstate.OverlaidConfig, error) {
		switch scopeID {
		case configScopeID:
			return tfstate.NewOverlaidConfig(map[string]*tfconfigstate.ResourceRow{}, nil, nil).WithModuleEntries(stackModules), nil
		case "repository:tf-rds-ok":
			if generationID == "gen-ok-stale" {
				return tfstate.OverlaidConfig{}, &DriftConfigGenerationMismatchError{
					ScopeID:          scopeID,
					AnchorGeneration: generationID,
					ActiveGeneration: "gen-ok-live",
				}
			}
			return tfstate.NewOverlaidConfig(map[string]*tfconfigstate.ResourceRow{
				"aws_rds_cluster_instance.this": {
					Address:      "aws_rds_cluster_instance.this",
					ResourceType: "aws_rds_cluster_instance",
				},
			}, nil, nil), nil
		case "repository:tf-rds-racy":
			return tfstate.OverlaidConfig{}, &DriftConfigGenerationMismatchError{
				ScopeID:          scopeID,
				AnchorGeneration: generationID,
				ActiveGeneration: "gen-racy-moving",
			}
		default:
			t.Fatalf("unexpected OverlaidConfig scope %q", scopeID)
			return tfstate.OverlaidConfig{}, nil
		}
	}

	resolver := &stubAWSRuntimeDriftConfigResolver{
		anchors: map[string]tfstatebackend.CommitAnchor{
			"s3:hash-sec": {
				RepoID:      "stack-infra",
				ScopeID:     configScopeID,
				CommitID:    configGen,
				BackendKind: "s3",
				LocatorHash: "hash-sec",
			},
		},
	}

	loader := PostgresAWSCloudRuntimeDriftEvidenceLoader{
		DB:             db,
		ConfigResolver: resolver,
		OverlaidConfig: overlaid,
	}
	rows, err := loader.LoadAWSCloudRuntimeDriftEvidence(context.Background(), awsScopeID, awsGeneration)
	if err != nil {
		t.Fatalf("LoadAWSCloudRuntimeDriftEvidence() error = %v, want nil (secondary module generation mismatch must not fail primary stack)", err)
	}
	byARN := map[string]cloudruntime.AddressedRow{}
	for _, r := range rows {
		byARN[r.ARN] = r
	}
	if got := byARN[arn1].Config; got == nil || got.ModuleBacking == nil || got.ModuleBacking.ResolvedResourceRepoID != "tf-rds-ok" {
		t.Fatalf("arn1 Config = %#v, want re-anchored cross-repo resource from tf-rds-ok", got)
	}
	if got := byARN[arn2].Config; got == nil || got.ModuleBacking == nil || got.Address != "module.rds_racy" || got.ModuleBacking.ResolvedResourceRepoID != "" {
		t.Fatalf("arn2 Config = %#v, want clean fallback to owning module declaration module.rds_racy", got)
	}
}

// stubBatchAWSRuntimeDriftConfigResolver proves one batched anchor
// resolution serves every state snapshot in a drift run.
type stubBatchAWSRuntimeDriftConfigResolver struct {
	stubAWSRuntimeDriftConfigResolver
	batchCalls int
	batchKeys  []tfstatebackend.BackendLocatorKey
	batchErr   error
}

func (s *stubBatchAWSRuntimeDriftConfigResolver) ResolveConfigCommitsForBackends(
	ctx context.Context,
	keys []tfstatebackend.BackendLocatorKey,
) (map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution, error) {
	s.batchCalls++
	s.batchKeys = append([]tfstatebackend.BackendLocatorKey(nil), keys...)
	if s.batchErr != nil {
		return nil, s.batchErr
	}
	out := make(map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution, len(keys))
	for _, key := range keys {
		// Resolve directly from the anchor map so singular call counts stay
		// attributable to the loader, not this stub.
		anchor, ok := s.anchors[key.BackendKind+":"+key.LocatorHash]
		if !ok {
			out[key] = tfstatebackend.BackendCommitResolution{Err: tfstatebackend.ErrNoConfigRepoOwnsBackend}
			continue
		}
		out[key] = tfstatebackend.BackendCommitResolution{Anchor: anchor}
	}
	return out, nil
}

func TestPostgresAWSCloudRuntimeDriftEvidenceLoaderBatchesAnchorsAndCachesConfig(t *testing.T) {
	t.Parallel()
	const (
		awsScopeID    = "aws:123456789012:us-east-1:lambda"
		awsGeneration = "aws-gen-batch-1"
		monoScope     = "repository:mono"
		monoGen       = "mono-gen-1"
		otherScope    = "repository:other"
		otherGen      = "other-gen-1"
	)
	type snap struct{ scope, hash, arn string }
	snaps := []snap{
		{"state_snapshot:s3:hash-qa", "hash-qa", "arn:aws:lambda:us-east-1:123456789012:function:qa"},
		{"state_snapshot:s3:hash-prod", "hash-prod", "arn:aws:lambda:us-east-1:123456789012:function:prod"},
		{"state_snapshot:s3:hash-qa2", "hash-qa2", "arn:aws:lambda:us-east-1:123456789012:function:qa2"},
		{"state_snapshot:s3:hash-o1", "hash-o1", "arn:aws:lambda:us-east-1:123456789012:function:o1"},
		{"state_snapshot:s3:hash-o2", "hash-o2", "arn:aws:lambda:us-east-1:123456789012:function:o2"},
	}
	var cloudRows, stateRows [][]any
	for _, s := range snaps {
		cloudRows = append(cloudRows, []any{s.arn, []byte(`{"arn":"` + s.arn + `","resource_id":"x","resource_type":"aws_lambda_function"}`)})
		addr := "module.api_gateway_package_manager.aws_lambda_function.this"
		stateRows = append(stateRows, []any{s.scope, "state-gen-1", addr, fixtureAWSRuntimeStatePayload(addr, "aws_lambda_function", s.arn)})
	}
	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: cloudRows}, {rows: stateRows}}}
	monoAnchor := func(hash, backendPath string) tfstatebackend.CommitAnchor {
		return tfstatebackend.CommitAnchor{RepoID: "mono", ScopeID: monoScope, CommitID: monoGen, BackendKind: "s3", LocatorHash: hash, BackendRelativePath: backendPath}
	}
	resolver := &stubBatchAWSRuntimeDriftConfigResolver{stubAWSRuntimeDriftConfigResolver: stubAWSRuntimeDriftConfigResolver{
		anchors: map[string]tfstatebackend.CommitAnchor{
			"s3:hash-qa":   monoAnchor("hash-qa", "environments/qa/backend.tf"),
			"s3:hash-prod": monoAnchor("hash-prod", "environments/prod/backend.tf"),
			"s3:hash-qa2":  monoAnchor("hash-qa2", "environments/qa/backend.tf"),
			"s3:hash-o1":   {RepoID: "other", ScopeID: otherScope, CommitID: otherGen, BackendKind: "s3", LocatorHash: "hash-o1", BackendRelativePath: "backend.tf"},
			"s3:hash-o2":   {RepoID: "other", ScopeID: otherScope, CommitID: otherGen, BackendKind: "s3", LocatorHash: "hash-o2", BackendRelativePath: "backend.tf"},
		},
	}}
	monoModules, err := tfstate.ModuleEntriesFromPayloads([][]byte{[]byte(`[
		{"name":"api_gateway_package_manager","source":"terraform-aws-modules/apigateway-v2/aws","path":"environments/dev/resources.tf","uid":"mod-dev","line_number":10},
		{"name":"api_gateway_package_manager","source":"terraform-aws-modules/apigateway-v2/aws","path":"environments/qa/resources.tf","uid":"mod-qa","line_number":10},
		{"name":"api_gateway_package_manager","source":"terraform-aws-modules/apigateway-v2/aws","path":"environments/prod/resources.tf","uid":"mod-prod","line_number":10}
	]`)})
	if err != nil {
		t.Fatalf("ModuleEntriesFromPayloads() error = %v", err)
	}
	otherModules, err := tfstate.ModuleEntriesFromPayloads([][]byte{[]byte(`[
		{"name":"api_gateway_package_manager","source":"terraform-aws-modules/apigateway-v2/aws","path":"main.tf","uid":"mod-other","line_number":10}
	]`)})
	if err != nil {
		t.Fatalf("ModuleEntriesFromPayloads(other) error = %v", err)
	}
	overlayCalls := map[string]int{}
	sharedMaster := map[string]*tfconfigstate.ResourceRow{}
	overlaid := func(_ context.Context, scopeID, generationID string) (tfstate.OverlaidConfig, error) {
		overlayCalls[scopeID+"\x00"+generationID]++
		switch scopeID {
		case monoScope:
			return tfstate.NewOverlaidConfig(sharedMaster, nil, nil).WithModuleEntries(monoModules), nil
		case otherScope:
			return tfstate.NewOverlaidConfig(map[string]*tfconfigstate.ResourceRow{}, nil, nil).WithModuleEntries(otherModules), nil
		default:
			t.Fatalf("unexpected OverlaidConfig scope %q", scopeID)
			return tfstate.OverlaidConfig{}, nil
		}
	}
	loader := PostgresAWSCloudRuntimeDriftEvidenceLoader{DB: db, ConfigResolver: resolver, OverlaidConfig: overlaid}
	rows, err := loader.LoadAWSCloudRuntimeDriftEvidence(context.Background(), awsScopeID, awsGeneration)
	if err != nil {
		t.Fatalf("LoadAWSCloudRuntimeDriftEvidence() error = %v", err)
	}
	if resolver.batchCalls != 1 {
		t.Fatalf("ResolveConfigCommitsForBackends calls = %d, want 1", resolver.batchCalls)
	}
	if len(resolver.calls) != 0 {
		t.Fatalf("singular ResolveConfigCommitForBackend calls = %v, want none", resolver.calls)
	}
	wantKeys := []tfstatebackend.BackendLocatorKey{
		{BackendKind: "s3", LocatorHash: "hash-o1"},
		{BackendKind: "s3", LocatorHash: "hash-o2"},
		{BackendKind: "s3", LocatorHash: "hash-prod"},
		{BackendKind: "s3", LocatorHash: "hash-qa"},
		{BackendKind: "s3", LocatorHash: "hash-qa2"},
	}
	if len(resolver.batchKeys) != len(wantKeys) {
		t.Fatalf("batch keys = %+v, want %+v", resolver.batchKeys, wantKeys)
	}
	for i, want := range wantKeys {
		if resolver.batchKeys[i] != want {
			t.Fatalf("batchKeys[%d] = %+v, want %+v (deterministic sorted-scope order)", i, resolver.batchKeys[i], want)
		}
	}
	if got := overlayCalls[monoScope+"\x00"+monoGen]; got != 1 {
		t.Fatalf("mono OverlaidConfig calls = %d, want 1 per distinct (scope, commit)", got)
	}
	if got := overlayCalls[otherScope+"\x00"+otherGen]; got != 1 {
		t.Fatalf("other OverlaidConfig calls = %d, want 1", got)
	}
	if len(sharedMaster) != 0 {
		t.Fatalf("cached master config map mutated by per-scope attach: %+v", sharedMaster)
	}
	byARN := map[string]cloudruntime.AddressedRow{}
	for _, r := range rows {
		byARN[r.ARN] = r
	}
	wantModuleUID := map[string]string{
		snaps[0].arn: "mod-qa", snaps[1].arn: "mod-prod", snaps[2].arn: "mod-qa",
		snaps[3].arn: "mod-other", snaps[4].arn: "mod-other",
	}
	for arn, wantUID := range wantModuleUID {
		row := byARN[arn]
		if row.Config == nil || row.Config.ModuleBacking == nil {
			t.Fatalf("%s Config = %#v, want module-backed config", arn, row.Config)
		}
		if row.Config.ModuleBacking.ModuleUID != wantUID {
			t.Fatalf("%s ModuleUID = %q, want %q (stack-scoped, non-aliased)", arn, row.Config.ModuleBacking.ModuleUID, wantUID)
		}
		if row.FindingKind == cloudruntime.FindingKindAmbiguousCloudResource {
			t.Fatalf("%s unexpectedly ambiguous: %+v", arn, row.WarningFlags)
		}
	}
	if got := len(db.queries); got != 2 {
		t.Fatalf("db queries = %d, want 2 (cloud + state only; config via cache)", got)
	}
}

func TestPostgresAWSCloudRuntimeDriftEvidenceLoaderWrapsBatchResolverError(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("batch resolver offline")
	resolver := &stubBatchAWSRuntimeDriftConfigResolver{batchErr: sentinel}
	loader := PostgresAWSCloudRuntimeDriftEvidenceLoader{DB: reanchorDriftDB(), ConfigResolver: resolver}
	_, err := loader.LoadAWSCloudRuntimeDriftEvidence(context.Background(), "aws:scope", "aws-gen")
	if !errors.Is(err, sentinel) {
		t.Fatalf("LoadAWSCloudRuntimeDriftEvidence() error = %v, want wrapped %v", err, sentinel)
	}
	if resolver.batchCalls != 1 || len(resolver.calls) != 0 {
		t.Fatalf("batchCalls=%d singular=%v, want 1 batch and no singular fallback", resolver.batchCalls, resolver.calls)
	}
}

func TestLoadConfigBundleForAnchorWithStateInitializesNilBundleCache(t *testing.T) {
	t.Parallel()
	anchor := tfstatebackend.CommitAnchor{RepoID: "mono", ScopeID: "repository:mono", CommitID: "gen-1", BackendKind: "s3", LocatorHash: "h1", BackendRelativePath: "backend.tf"}
	overlayCalls := 0
	loader := PostgresAWSCloudRuntimeDriftEvidenceLoader{
		OverlaidConfig: func(_ context.Context, _, _ string) (tfstate.OverlaidConfig, error) {
			overlayCalls++
			return tfstate.NewOverlaidConfig(map[string]*tfconfigstate.ResourceRow{
				"aws_s3_bucket.b": {Address: "aws_s3_bucket.b", ResourceType: "aws_s3_bucket"},
			}, nil, nil), nil
		},
	}
	state := &awsConfigLoadState{}
	first, err := loader.loadConfigBundleForAnchorWithState(context.Background(), anchor, state)
	if err != nil || first.byAddress["aws_s3_bucket.b"] == nil {
		t.Fatalf("first bundle = %+v, %v", first, err)
	}
	second, err := loader.loadConfigBundleForAnchorWithState(context.Background(), anchor, state)
	if err != nil || second.byAddress["aws_s3_bucket.b"] == nil {
		t.Fatalf("second bundle = %+v, %v", second, err)
	}
	if overlayCalls != 1 {
		t.Fatalf("OverlaidConfig calls = %d, want 1 (nil bundles map must initialize and cache)", overlayCalls)
	}
	first.byAddress["aws_s3_bucket.injected"] = &cloudruntime.ResourceRow{Address: "aws_s3_bucket.injected"}
	if _, leaked := second.byAddress["aws_s3_bucket.injected"]; leaked {
		t.Fatal("per-scope byAddress maps alias each other")
	}
}

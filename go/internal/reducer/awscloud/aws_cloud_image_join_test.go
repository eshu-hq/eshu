// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscloud

import (
	"testing"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// TestExtractAWSCloudImageEdgeRowsResolvesLambdaDigest is the positive case:
// an exact registry+repository@digest reference on a resolved
// lambda_function_uses_image relationship, with its source CloudResource
// present in the join index, produces exactly one edge row targeting the
// deterministic :ContainerImage uid.
func TestExtractAWSCloudImageEdgeRowsResolvesLambdaDigest(t *testing.T) {
	t.Parallel()

	fnARN := "arn:aws:lambda:us-east-1:123456789012:function:demo"
	resources := []facts.Envelope{
		awsResourceEnvelope(map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_lambda_function", "resource_id": fnARN, "arn": fnARN,
		}),
	}
	relationships := []facts.Envelope{
		awsRelationshipEnvelope(map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"relationship_type":  lambdaFunctionUsesImageRelationshipType,
			"source_resource_id": fnARN, "source_arn": fnARN,
			"target_resource_id": "123456789012.dkr.ecr.us-east-1.amazonaws.com/demo:latest",
			"target_type":        "container_image",
			"attributes": map[string]any{
				"package_type":       "Image",
				"resolved_image_uri": "123456789012.dkr.ecr.us-east-1.amazonaws.com/demo@sha256:cc",
			},
		}),
	}

	rows, tally, quarantined, err := ExtractAWSCloudImageEdgeRows(resources, relationships)
	if err != nil {
		t.Fatalf("ExtractAWSCloudImageEdgeRows() error = %v, want nil", err)
	}
	if len(quarantined) != 0 {
		t.Fatalf("quarantined = %v, want none", quarantined)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1", len(rows))
	}
	row := rows[0]
	wantUID, ok := containerImageNodeUIDFromDigestRef("123456789012.dkr.ecr.us-east-1.amazonaws.com/demo@sha256:cc")
	if !ok {
		t.Fatalf("containerImageNodeUIDFromDigestRef() ok = false")
	}
	if got := payloadcore.AnyToString(row["target_uid"]); got != wantUID {
		t.Fatalf("target_uid = %q, want %q", got, wantUID)
	}
	if got := payloadcore.AnyToString(row["resolution_mode"]); got != awsCloudImageResolutionMode {
		t.Fatalf("resolution_mode = %q, want %q", got, awsCloudImageResolutionMode)
	}
	if tally.resolved != 1 {
		t.Fatalf("tally.resolved = %d, want 1", tally.resolved)
	}
}

// TestExtractAWSCloudImageEdgeRowsSkipsECSTaskDefinitionAsPostgresOnlyPolicy
// is the negative case for the #5472 EXACT-ONLY policy decision: a tag-only
// ecs_task_definition_uses_image relationship never produces a row, even when
// its source resolves, and is tallied under the policy-skip reason rather than
// counted as an unresolved failure.
func TestExtractAWSCloudImageEdgeRowsSkipsECSTaskDefinitionAsPostgresOnlyPolicy(t *testing.T) {
	t.Parallel()

	tdARN := "arn:aws:ecs:us-east-1:123456789012:task-definition/demo:1"
	resources := []facts.Envelope{
		awsResourceEnvelope(map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_ecs_task_definition", "resource_id": tdARN, "arn": tdARN,
		}),
	}
	relationships := []facts.Envelope{
		awsRelationshipEnvelope(map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"relationship_type":  ecsTaskDefinitionUsesImageRelationshipType,
			"source_resource_id": tdARN, "source_arn": tdARN,
			"target_resource_id": "123456789012.dkr.ecr.us-east-1.amazonaws.com/demo:latest",
			"target_type":        "container_image",
		}),
	}

	rows, tally, _, err := ExtractAWSCloudImageEdgeRows(resources, relationships)
	if err != nil {
		t.Fatalf("ExtractAWSCloudImageEdgeRows() error = %v, want nil", err)
	}
	if len(rows) != 0 {
		t.Fatalf("len(rows) = %d, want 0 (tag-only stays postgres-only)", len(rows))
	}
	if got := tally.skipped[awsCloudImageSkipTagOnlyPostgresOnly]; got != 1 {
		t.Fatalf("tally.skipped[tag_only_postgres_only_policy] = %d, want 1", got)
	}
}

// TestExtractAWSCloudImageEdgeRowsSkipsAmbiguousUnresolvedDigest is the
// ambiguous case: a lambda_function_uses_image relationship with no
// resolved_image_uri (a non-container-image function, or one AWS has not yet
// resolved a digest for) never produces a fabricated or guessed edge.
func TestExtractAWSCloudImageEdgeRowsSkipsAmbiguousUnresolvedDigest(t *testing.T) {
	t.Parallel()

	fnARN := "arn:aws:lambda:us-east-1:123456789012:function:demo"
	resources := []facts.Envelope{
		awsResourceEnvelope(map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_lambda_function", "resource_id": fnARN, "arn": fnARN,
		}),
	}
	relationships := []facts.Envelope{
		awsRelationshipEnvelope(map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"relationship_type":  lambdaFunctionUsesImageRelationshipType,
			"source_resource_id": fnARN, "source_arn": fnARN,
			"target_resource_id": "123456789012.dkr.ecr.us-east-1.amazonaws.com/demo:latest",
			"target_type":        "container_image",
			"attributes": map[string]any{
				"package_type": "Image",
			},
		}),
	}

	rows, tally, _, err := ExtractAWSCloudImageEdgeRows(resources, relationships)
	if err != nil {
		t.Fatalf("ExtractAWSCloudImageEdgeRows() error = %v, want nil", err)
	}
	if len(rows) != 0 {
		t.Fatalf("len(rows) = %d, want 0", len(rows))
	}
	if got := tally.skipped[awsCloudImageSkipNoDigest]; got != 1 {
		t.Fatalf("tally.skipped[no_resolved_digest] = %d, want 1", got)
	}
}

// TestExtractAWSCloudImageEdgeRowsSkipsUnresolvedSource proves a source
// endpoint that was not scanned in this generation degrades gracefully
// (counted, not fabricated).
func TestExtractAWSCloudImageEdgeRowsSkipsUnresolvedSource(t *testing.T) {
	t.Parallel()

	fnARN := "arn:aws:lambda:us-east-1:123456789012:function:demo"
	relationships := []facts.Envelope{
		awsRelationshipEnvelope(map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"relationship_type":  lambdaFunctionUsesImageRelationshipType,
			"source_resource_id": fnARN, "source_arn": fnARN,
			"target_resource_id": "123456789012.dkr.ecr.us-east-1.amazonaws.com/demo:latest",
			"target_type":        "container_image",
			"attributes": map[string]any{
				"resolved_image_uri": "123456789012.dkr.ecr.us-east-1.amazonaws.com/demo@sha256:cc",
			},
		}),
	}

	rows, tally, _, err := ExtractAWSCloudImageEdgeRows(nil, relationships)
	if err != nil {
		t.Fatalf("ExtractAWSCloudImageEdgeRows() error = %v, want nil", err)
	}
	if len(rows) != 0 {
		t.Fatalf("len(rows) = %d, want 0", len(rows))
	}
	if got := tally.skipped[awsCloudImageSkipSourceUnresolved]; got != 1 {
		t.Fatalf("tally.skipped[source_unresolved] = %d, want 1", got)
	}
}

// TestExtractAWSCloudImageEdgeRowsIgnoresUnrelatedRelationshipTypes proves a
// third-party relationship_type (out of this domain's scope) is silently
// ignored rather than skipped/tallied — it belongs to a different domain.
func TestExtractAWSCloudImageEdgeRowsIgnoresUnrelatedRelationshipTypes(t *testing.T) {
	t.Parallel()

	fnARN := "arn:aws:lambda:us-east-1:123456789012:function:demo"
	roleARN := "arn:aws:iam::123456789012:role/demo"
	relationships := []facts.Envelope{
		awsRelationshipEnvelope(map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"relationship_type":  "lambda_function_uses_execution_role",
			"source_resource_id": fnARN, "source_arn": fnARN,
			"target_resource_id": roleARN, "target_arn": roleARN,
			"target_type": "aws_iam_role",
		}),
	}

	rows, tally, _, err := ExtractAWSCloudImageEdgeRows(nil, relationships)
	if err != nil {
		t.Fatalf("ExtractAWSCloudImageEdgeRows() error = %v, want nil", err)
	}
	if len(rows) != 0 {
		t.Fatalf("len(rows) = %d, want 0", len(rows))
	}
	if tally.totalSkipped() != 0 {
		t.Fatalf("tally.totalSkipped() = %d, want 0 (out-of-scope type is ignored, not skipped)", tally.totalSkipped())
	}
}

func TestContainerImageNodeUIDFromDigestRef(t *testing.T) {
	t.Parallel()

	t.Run("valid digest reference", func(t *testing.T) {
		got, ok := containerImageNodeUIDFromDigestRef(
			"123456789012.dkr.ecr.us-east-1.amazonaws.com/demo@sha256:cc",
		)
		if !ok {
			t.Fatal("ok = false, want true")
		}
		want := "oci-descriptor://123456789012.dkr.ecr.us-east-1.amazonaws.com/demo@sha256:cc"
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("registry, repository, and digest are lowercased to match the OCI registry collector's normalization", func(t *testing.T) {
		// internal/collector/oci/registry/identity.go NormalizeRepositoryIdentity (digest rules
		// moved to the extracted satellite with #10620) unconditionally lowercase the scanned registry,
		// repository, and digest before computing the real :ContainerImage
		// node's repository_id/descriptor identity. resolved_image_uri comes
		// straight from the Lambda GetFunction API response and is never run
		// through that collector normalization, so this function must
		// lowercase independently or a mixed-case registry/repository/digest
		// would compute a uid that can never MATCH the real node.
		got, ok := containerImageNodeUIDFromDigestRef("Registry.Example.Com/Demo@SHA256:CC")
		if !ok {
			t.Fatal("ok = false, want true")
		}
		want := "oci-descriptor://registry.example.com/demo@sha256:cc"
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("tag-only reference (no digest) is not resolvable", func(t *testing.T) {
		_, ok := containerImageNodeUIDFromDigestRef("demo:latest")
		if ok {
			t.Fatal("ok = true, want false for a tag-only reference")
		}
	})

	t.Run("empty reference is not resolvable", func(t *testing.T) {
		_, ok := containerImageNodeUIDFromDigestRef("")
		if ok {
			t.Fatal("ok = true, want false for an empty reference")
		}
	})

	t.Run("digest-only reference with no repository is not resolvable", func(t *testing.T) {
		_, ok := containerImageNodeUIDFromDigestRef("@sha256:cc")
		if ok {
			t.Fatal("ok = true, want false for an empty repository portion")
		}
	})
}

func TestExtractAWSCloudImageEdgeRowsResolvesECSTaskSingleDigest(t *testing.T) {
	t.Parallel()

	taskARN := "arn:aws:ecs:us-east-1:123456789012:task/demo/task-1"
	resources := []facts.Envelope{
		awsResourceEnvelope(map[string]any{
			"account_id":    "123456789012",
			"region":        "us-east-1",
			"resource_type": "aws_ecs_task",
			"resource_id":   taskARN,
			"arn":           taskARN,
			"attributes": map[string]any{
				"containers": []any{
					map[string]any{
						"name":         "app",
						"image":        "123456789012.dkr.ecr.us-east-1.amazonaws.com/api:v1.2.3",
						"image_digest": "sha256:aaaa",
					},
				},
			},
		}),
	}

	rows, tally, quarantined, err := ExtractAWSCloudImageEdgeRows(resources, nil)
	if err != nil {
		t.Fatalf("ExtractAWSCloudImageEdgeRows() error = %v, want nil", err)
	}
	if len(quarantined) != 0 {
		t.Fatalf("quarantined = %v, want none", quarantined)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1 (%+v)", len(rows), rows)
	}
	wantUID, ok := containerImageNodeUIDFromDigestRef("123456789012.dkr.ecr.us-east-1.amazonaws.com/api@sha256:aaaa")
	if !ok {
		t.Fatal("containerImageNodeUIDFromDigestRef() ok = false")
	}
	if got := payloadcore.AnyToString(rows[0]["target_uid"]); got != wantUID {
		t.Fatalf("target_uid = %q, want %q", got, wantUID)
	}
	if got := payloadcore.AnyToString(rows[0]["relationship_type"]); got != "RUNS_IMAGE" {
		t.Fatalf("relationship_type = %q, want RUNS_IMAGE", got)
	}
	if tally.resolved != 1 {
		t.Fatalf("tally.resolved = %d, want 1", tally.resolved)
	}
}

func TestExtractAWSCloudImageEdgeRowsResolvesECSTaskMultipleContainersWithSidecar(t *testing.T) {
	t.Parallel()

	taskARN := "arn:aws:ecs:us-east-1:123456789012:task/demo/task-sidecar"
	fnARN := "arn:aws:lambda:us-east-1:123456789012:function:demo"
	resources := []facts.Envelope{
		awsResourceEnvelope(map[string]any{
			"account_id":    "123456789012",
			"region":        "us-east-1",
			"resource_type": "aws_ecs_task",
			"resource_id":   taskARN,
			"arn":           taskARN,
			"attributes": map[string]any{
				"containers": []any{
					map[string]any{
						"name":         "app",
						"image":        "123456789012.dkr.ecr.us-east-1.amazonaws.com/api:v1.2.3",
						"image_digest": "sha256:aaaa",
					},
					map[string]any{
						"name":         "envoy-sidecar",
						"image":        "Registry.Example.Com:5000/Sidecar/Envoy:1.30@SHA256:BBBB",
						"image_digest": "SHA256:BBBB",
					},
					map[string]any{
						"name":  "tag-only-init",
						"image": "123456789012.dkr.ecr.us-east-1.amazonaws.com/init:latest",
					},
					map[string]any{
						"name":         "app-duplicate-worker",
						"image":        "123456789012.dkr.ecr.us-east-1.amazonaws.com/api:v1.2.3",
						"image_digest": "sha256:aaaa",
					},
				},
			},
		}),
		awsResourceEnvelope(map[string]any{
			"account_id":    "123456789012",
			"region":        "us-east-1",
			"resource_type": "aws_lambda_function",
			"resource_id":   fnARN,
			"arn":           fnARN,
		}),
	}
	relationships := []facts.Envelope{
		awsRelationshipEnvelope(map[string]any{
			"account_id":         "123456789012",
			"region":             "us-east-1",
			"relationship_type":  lambdaFunctionUsesImageRelationshipType,
			"source_resource_id": fnARN,
			"source_arn":         fnARN,
			"target_resource_id": "123456789012.dkr.ecr.us-east-1.amazonaws.com/fn:latest",
			"target_type":        "container_image",
			"attributes": map[string]any{
				"resolved_image_uri": "123456789012.dkr.ecr.us-east-1.amazonaws.com/fn@sha256:cccc",
			},
		}),
	}

	rows, tally, quarantined, err := ExtractAWSCloudImageEdgeRows(resources, relationships)
	if err != nil {
		t.Fatalf("ExtractAWSCloudImageEdgeRows() error = %v, want nil", err)
	}
	if len(quarantined) != 0 {
		t.Fatalf("quarantined = %v, want none", quarantined)
	}
	// Two distinct digest-resolved containers (app + sidecar) on ECS task plus
	// one Lambda edge = 3 rows total; tag-only container skipped, duplicate app digest deduped.
	if len(rows) != 3 {
		t.Fatalf("len(rows) = %d, want 3 (%+v)", len(rows), rows)
	}
	gotTargets := map[string]string{}
	for _, row := range rows {
		relType := payloadcore.AnyToString(row["relationship_type"])
		target := payloadcore.AnyToString(row["target_uid"])
		gotTargets[relType+"|"+target] = payloadcore.AnyToString(row["source_uid"])
	}
	wantAppUID := "oci-descriptor://123456789012.dkr.ecr.us-east-1.amazonaws.com/api@sha256:aaaa"
	wantSidecarUID := "oci-descriptor://registry.example.com:5000/sidecar/envoy@sha256:bbbb"
	wantFnUID := "oci-descriptor://123456789012.dkr.ecr.us-east-1.amazonaws.com/fn@sha256:cccc"
	if gotTargets["RUNS_IMAGE|"+wantAppUID] == "" {
		t.Fatalf("missing RUNS_IMAGE row for app digest %s; got %+v", wantAppUID, gotTargets)
	}
	if gotTargets["RUNS_IMAGE|"+wantSidecarUID] == "" {
		t.Fatalf("missing RUNS_IMAGE row for sidecar digest %s; got %+v", wantSidecarUID, gotTargets)
	}
	if gotTargets["lambda_function_uses_image|"+wantFnUID] == "" {
		t.Fatalf("missing lambda_function_uses_image row for fn digest %s; got %+v", wantFnUID, gotTargets)
	}
	if got := tally.skipped[awsCloudImageSkipNoDigest]; got != 1 {
		t.Fatalf("tally.skipped[no_resolved_digest] = %d, want 1", got)
	}
}

func TestExtractAWSCloudImageEdgeRowsECSTaskSkipsDigestConflictAndQuarantinesMalformed(t *testing.T) {
	t.Parallel()

	goodTaskARN := "arn:aws:ecs:us-east-1:123456789012:task/demo/good"
	badTaskARN := "arn:aws:ecs:us-east-1:123456789012:task/demo/bad"
	resources := []facts.Envelope{
		awsResourceEnvelope(map[string]any{
			"account_id":    "123456789012",
			"region":        "us-east-1",
			"resource_type": "aws_ecs_task",
			"resource_id":   goodTaskARN,
			"arn":           goodTaskARN,
			"attributes": map[string]any{
				"containers": []any{
					map[string]any{
						"name":         "conflict",
						"image":        "123456789012.dkr.ecr.us-east-1.amazonaws.com/api@sha256:1111",
						"image_digest": "sha256:2222",
					},
					map[string]any{
						"name":         "blank-image",
						"image":        "",
						"image_digest": "sha256:3333",
					},
					map[string]any{
						"name":         "ok",
						"image":        "123456789012.dkr.ecr.us-east-1.amazonaws.com/ok:v1",
						"image_digest": "sha256:4444",
					},
				},
			},
		}),
		awsResourceEnvelope(map[string]any{
			"account_id":    "123456789012",
			"region":        "us-east-1",
			"resource_type": "aws_ecs_task",
			"resource_id":   badTaskARN,
			"arn":           badTaskARN,
			"attributes": map[string]any{
				"containers": "not-a-slice",
			},
		}),
	}

	rows, tally, quarantined, err := ExtractAWSCloudImageEdgeRows(resources, nil)
	if err != nil {
		t.Fatalf("ExtractAWSCloudImageEdgeRows() error = %v, want nil", err)
	}
	if len(quarantined) != 1 {
		t.Fatalf("len(quarantined) = %d, want 1 (%+v)", len(quarantined), quarantined)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1", len(rows))
	}
	if got := tally.skipped[awsCloudImageSkipUnparseableRef]; got != 2 {
		t.Fatalf("tally.skipped[unparseable_digest_ref] = %d, want 2", got)
	}
}

func TestExtractAWSCloudImageEdgeRowsIgnoresTombstones(t *testing.T) {
	t.Parallel()

	taskARN := "arn:aws:ecs:us-east-1:123456789012:task/demo/tomb"
	tombTaskEnv := awsResourceEnvelope(map[string]any{
		"account_id":    "123456789012",
		"region":        "us-east-1",
		"resource_type": "aws_ecs_task",
		"resource_id":   taskARN,
		"arn":           taskARN,
		"attributes": map[string]any{
			"containers": []any{
				map[string]any{
					"name":         "app",
					"image":        "123456789012.dkr.ecr.us-east-1.amazonaws.com/app@sha256:1234",
					"image_digest": "sha256:1234",
				},
			},
		},
	})
	tombTaskEnv.FactID = "fact-tomb-task"
	tombTaskEnv.IsTombstone = true

	fnARN := "arn:aws:lambda:us-east-1:123456789012:function:tomb-fn"
	fnResource := awsResourceEnvelope(map[string]any{
		"account_id": "123456789012", "region": "us-east-1",
		"resource_type": "aws_lambda_function",
		"resource_id":   fnARN, "arn": fnARN,
	})
	tombRelEnv := awsRelationshipEnvelope(map[string]any{
		"account_id": "123456789012", "region": "us-east-1",
		"relationship_type":  lambdaFunctionUsesImageRelationshipType,
		"source_resource_id": fnARN, "source_arn": fnARN,
		"target_resource_id": "123456789012.dkr.ecr.us-east-1.amazonaws.com/fn:latest",
		"target_type":        "container_image",
		"attributes": map[string]any{
			"resolved_image_uri": "123456789012.dkr.ecr.us-east-1.amazonaws.com/fn@sha256:abcd",
		},
	})
	tombRelEnv.FactID = "fact-tomb-rel"
	tombRelEnv.IsTombstone = true

	rows, tally, quarantined, err := ExtractAWSCloudImageEdgeRows(
		[]facts.Envelope{tombTaskEnv, fnResource},
		[]facts.Envelope{tombRelEnv},
	)
	if err != nil {
		t.Fatalf("ExtractAWSCloudImageEdgeRows() error = %v, want nil", err)
	}
	if len(quarantined) != 0 {
		t.Fatalf("quarantined = %+v, want none", quarantined)
	}
	if len(rows) != 0 {
		t.Fatalf("len(rows) = %d, want 0 for tombstoned resource/relationship facts (%+v)", len(rows), rows)
	}
	if tally.resolved != 0 || tally.totalSkipped() != 0 {
		t.Fatalf("tally = %+v, want all zero for tombstones", tally)
	}
}

func TestContainerImageNodeUIDFromECSTaskContainerNormalizesRegistries(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		image      string
		digest     string
		wantUID    string
		wantOK     bool
		wantReason awsCloudImageEdgeSkipReason
	}{
		{
			name:    "ECR repository uppercased path",
			image:   "123456789012.dkr.ecr.us-east-1.amazonaws.com/Team/API:v1.2.3",
			digest:  "sha256:1111",
			wantUID: "oci-descriptor://123456789012.dkr.ecr.us-east-1.amazonaws.com/team/api@sha256:1111",
			wantOK:  true,
		},
		{
			name:    "GHCR repository",
			image:   "ghcr.io/MyOrg/App:v2",
			digest:  "sha256:2222",
			wantUID: "oci-descriptor://ghcr.io/myorg/app@sha256:2222",
			wantOK:  true,
		},
		{
			name:    "Docker Hub official shorthand with digest",
			image:   "nginx@sha256:3333",
			digest:  "sha256:3333",
			wantUID: "oci-descriptor://docker.io/library/nginx@sha256:3333",
			wantOK:  true,
		},
		{
			name:    "Docker Hub official shorthand with tag",
			image:   "NGINX:1.25",
			digest:  "SHA256:3333",
			wantUID: "oci-descriptor://docker.io/library/nginx@sha256:3333",
			wantOK:  true,
		},
		{
			name:    "Docker Hub explicit host official shorthand",
			image:   "docker.io/nginx:1.25",
			digest:  "sha256:3333",
			wantUID: "oci-descriptor://docker.io/library/nginx@sha256:3333",
			wantOK:  true,
		},
		{
			name:    "Docker Hub org shorthand with digest",
			image:   "myorg/app@sha256:4444",
			digest:  "sha256:4444",
			wantUID: "oci-descriptor://docker.io/myorg/app@sha256:4444",
			wantOK:  true,
		},
		{
			name:    "Docker Hub org shorthand with tag",
			image:   "MyOrg/App:v1",
			digest:  "sha256:4444",
			wantUID: "oci-descriptor://docker.io/myorg/app@sha256:4444",
			wantOK:  true,
		},
		{
			name:       "bare registry host without repository",
			image:      "ghcr.io",
			digest:     "sha256:5555",
			wantOK:     false,
			wantReason: awsCloudImageSkipUnparseableRef,
		},
		{
			name:       "empty repository segment",
			image:      "myorg//app:v1",
			digest:     "sha256:6666",
			wantOK:     false,
			wantReason: awsCloudImageSkipUnparseableRef,
		},
		{
			name:       "trailing colon without tag",
			image:      "nginx:",
			digest:     "sha256:7777",
			wantOK:     false,
			wantReason: awsCloudImageSkipUnparseableRef,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotUID, gotReason, gotOK := containerImageNodeUIDFromECSTaskContainer(
				awsv1.ResourceECSTaskContainerImage{
					Image:       tc.image,
					ImageDigest: tc.digest,
				},
			)
			if gotOK != tc.wantOK {
				t.Fatalf("ok = %v, want %v (uid=%q reason=%q)", gotOK, tc.wantOK, gotUID, gotReason)
			}
			if gotUID != tc.wantUID {
				t.Fatalf("uid = %q, want %q", gotUID, tc.wantUID)
			}
			if gotReason != tc.wantReason {
				t.Fatalf("reason = %q, want %q", gotReason, tc.wantReason)
			}
		})
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func TestExtractTargetResourcesAliasesFallbacksGuardsAndQuarantine(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		// ECR populated via attributes.repository_uri (no explicit name).
		{
			FactID:   "ecr-uri",
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    testAccount,
				"region":        testRegion,
				"resource_type": ResourceTypeECRRepository,
				"resource_id":   "arn:aws:ecr:" + testRegion + ":" + testAccount + ":repository/team/from-uri",
				"arn":           "arn:aws:ecr:" + testRegion + ":" + testAccount + ":repository/team/from-uri",
				"attributes": map[string]any{
					"repository_uri": testECRHost + "/team/from-uri",
				},
			},
		},
		// ECR populated via ARN fallback (neither name nor repository_uri).
		{
			FactID:   "ecr-arn",
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    testAccount,
				"region":        testRegion,
				"resource_type": ResourceTypeECRRepository,
				"resource_id":   "arn:aws:ecr:" + testRegion + ":" + testAccount + ":repository/team/from-arn",
				"arn":           "arn:aws:ecr:" + testRegion + ":" + testAccount + ":repository/team/from-arn",
			},
		},
		// Lambda using legacy alias "lambda.function" with valid private ECR image.
		lambdaFactEnvelope("lambda-alias", "lambda.function", "alias-fn", testECRHost+"/team/alias:v1", testECRHost+"/team/alias@sha256:1111"),
		// Lambda with valid ResolvedImageURI but third-party ImageURI -> must reject!
		lambdaFactEnvelope("lambda-dual-bad", ResourceTypeLambdaFunction, "dual-bad-fn", "ghcr.io/org/app:v1", testECRHost+"/team/dual:v1@sha256:2222"),
		// Zip Lambda (no image URI) -> should not request workflow hosts/keys.
		lambdaFactEnvelope("lambda-zip", ResourceTypeLambdaFunction, "zip-only-fn", "", ""),
		// Non-target S3 bucket -> ignored cleanly.
		{
			FactID:   "s3-ignored",
			FactKind: cloud.AWSResourceFactKind,
			Payload: map[string]any{
				"account_id":    testAccount,
				"region":        testRegion,
				"resource_type": "aws_s3_bucket",
				"resource_id":   "arn:aws:s3:::my-bucket",
				"name":          "my-bucket",
			},
		},
		// Malformed payload -> quarantined per-fact without failing valid siblings.
		{
			FactID:   "malformed-1",
			FactKind: cloud.AWSResourceFactKind,
			Payload:  map[string]any{"account_id": 12345},
		},
	}

	targets, quarantined, err := ExtractTargetResources(envelopes)
	if err != nil {
		t.Fatalf("ExtractTargetResources() error = %v", err)
	}
	if len(quarantined) != 1 || quarantined[0].FactID != "malformed-1" {
		t.Fatalf("quarantined = %+v, want 1 fact (malformed-1)", quarantined)
	}
	if len(targets) != 5 {
		t.Fatalf("len(targets) = %d, want 5; targets=%+v", len(targets), targets)
	}

	byName := make(map[string]TargetResource, len(targets))
	for _, tgt := range targets {
		byName[tgt.Name] = tgt
	}
	if got := byName["team/from-uri"]; got.ECRRepoKey != testECRHost+"/team/from-uri" || got.OCIRepoUID != "oci-registry://"+testECRHost+"/team/from-uri" {
		t.Fatalf("from-uri target = %+v", got)
	}
	if got := byName["team/from-arn"]; got.ECRRepoName != "team/from-arn" {
		t.Fatalf("from-arn target = %+v", got)
	}
	if got := byName["alias-fn"]; got.ResourceType != ResourceTypeLambdaFunction || got.ImageRejected || got.ParsedLambdaECR == nil {
		t.Fatalf("alias-fn target = %+v, want canonical aws_lambda_function with parsed private ECR ref", got)
	}
	if got := byName["dual-bad-fn"]; !got.ImageRejected || got.ParsedLambdaECR != nil {
		t.Fatalf("dual-bad-fn target = %+v, want ImageRejected=true and ParsedLambdaECR=nil when ImageURI is third-party", got)
	}

	req, hosts, ecrKeys := BuildGraphEvidenceRequest(targets)
	if !slices.Contains(req.ECRIaCMatchNames, "team/from-uri") || slices.Contains(req.ECRIaCMatchNames, "alias-fn") {
		t.Fatalf("ECRIaCMatchNames = %v, want ECR names only", req.ECRIaCMatchNames)
	}
	if !slices.Contains(req.LambdaIaCMatchNames, "alias-fn") || slices.Contains(req.LambdaIaCMatchNames, "team/from-uri") {
		t.Fatalf("LambdaIaCMatchNames = %v, want Lambda names only", req.LambdaIaCMatchNames)
	}
	if len(hosts) != 1 || hosts[0] != testECRHost {
		t.Fatalf("hosts = %v, want [%s]", hosts, testECRHost)
	}
	if !slices.Contains(ecrKeys, testECRHost+"/team/alias") || slices.Contains(ecrKeys, testECRHost+"/team/dual") {
		t.Fatalf("ecrKeys = %v, want valid private ECR keys excluding rejected dual-bad-fn", ecrKeys)
	}

	// Zip-only Lambda targets should emit zero workflow hosts/keys.
	zipReq, zipHosts, zipKeys := BuildGraphEvidenceRequest([]TargetResource{byName["zip-only-fn"]})
	if len(zipHosts) != 0 || len(zipKeys) != 0 || len(zipReq.LambdaIaCMatchNames) != 1 {
		t.Fatalf("zip-only request = (%+v, hosts=%v, keys=%v), want 0 workflow hosts/keys", zipReq, zipHosts, zipKeys)
	}
}

type recordedGraphCall struct {
	cypher string
	params map[string]any
}

type recordingGraphRunner struct {
	calls   []recordedGraphCall
	handler func(cypher string, params map[string]any) ([]map[string]any, error)
}

func (r *recordingGraphRunner) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	r.calls = append(r.calls, recordedGraphCall{cypher: cypher, params: params})
	if r.handler != nil {
		return r.handler(cypher, params)
	}
	return nil, nil
}

func TestNeo4jEvidenceReaderLoadsAllLegsWithTypedIaCAndPerRepoProfiles(t *testing.T) {
	t.Parallel()

	ociUID := "oci-registry://" + testECRHost + "/orders"
	runner := &recordingGraphRunner{
		handler: func(cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "MATCH (oci:OciRegistryRepository"):
				return []map[string]any{{"oci_repo_uid": ociUID}}, nil
			case strings.Contains(cypher, "MATCH (img)-[:BUILT_FROM]->(r:Repository)"):
				return []map[string]any{{"oci_repo_uid": ociUID, "repo_id": "repo:orders"}}, nil
			case strings.Contains(cypher, "AWS_lambda_function_uses_image"):
				return []map[string]any{{"lambda_uid": "cr:lambda:fn", "repo_id": "repo:fn", "image_digest": "sha256:abc", "image_repository_id": ociUID}}, nil
			case strings.Contains(cypher, "MATCHES_STATE"):
				return []map[string]any{{"resource_uid": "cr:ecr:orders", "repo_id": "repo:tf-state", "match_key": "arn:aws:ecr:..."}}, nil
			case strings.Contains(cypher, "MATCH (tr:TerraformResource"):
				resType := params["resource_type"].(string)
				addrs := params["match_addresses"].([]string)
				if resType == ResourceTypeECRRepository {
					if !slices.Contains(addrs, "aws_ecr_repository.orders") {
						t.Errorf("ECR TF addresses = %v, want aws_ecr_repository.orders", addrs)
					}
					// Simulate real HCL graph: only aws_ecr_repository.orders matches, NOT aws_s3_bucket.orders!
					return []map[string]any{
						{"match_address": "aws_ecr_repository.orders", "repo_id": "repo:tf-ecr"},
						{"match_address": "aws_s3_bucket.orders", "repo_id": "repo:wrong-s3"},
					}, nil
				}
				return []map[string]any{{"match_address": "aws_lambda_function.orders", "repo_id": "repo:tf-lambda"}}, nil
			case strings.Contains(cypher, "MATCH (cf:CloudFormationResource"):
				cfnTypes := params["cfn_resource_types"].([]string)
				if slices.Contains(cfnTypes, "AWS::ECR::Repository") {
					if slices.Contains(cfnTypes, "AWS::S3::Bucket") || slices.Contains(cfnTypes, "AWS::Lambda::Function") {
						t.Errorf("ECR CFN types = %v, must only contain AWS::ECR::Repository", cfnTypes)
					}
					return []map[string]any{{"match_name": "orders", "repo_id": "repo:cfn-ecr"}}, nil
				}
				if !slices.Contains(cfnTypes, "AWS::Lambda::Function") || !slices.Contains(cfnTypes, "AWS::Serverless::Function") {
					t.Errorf("Lambda CFN types = %v, want AWS::Lambda::Function and AWS::Serverless::Function", cfnTypes)
				}
				return []map[string]any{{"match_name": "orders", "repo_id": "repo:cfn-sam"}}, nil
			case strings.Contains(cypher, "MATCH (app)-[:DEPLOYS_FROM]->(r:Repository)"):
				return []map[string]any{{"oci_repo_uid": ociUID, "app_uid": "app-1", "repo_id": "repo:gitops"}}, nil
			case strings.Contains(cypher, "WorkloadInstance"):
				return []map[string]any{{"resource_uid": "cr:lambda:fn", "repo_id": "repo:workload-owner"}}, nil
			case strings.Contains(cypher, "per_repo_limit_plus_one"):
				return []map[string]any{
					{
						"repo_id":              "repo:gitops",
						"app_uids":             []any{"app-1", "app-2"},
						"image_repository_ids": []any{ociUID, "oci-registry://" + testECRHost + "/other"},
						"built_from_repo_ids":  []any{"repo:orders", "repo:other"},
						"truncated":            false,
					},
					{
						"repo_id":              "repo:workload-owner",
						"app_uids":             []any{},
						"image_repository_ids": []any{},
						"built_from_repo_ids":  []any{},
						"truncated":            false,
					},
				}, nil
			default:
				return nil, nil
			}
		},
	}

	reader := Neo4jEvidenceReader{Graph: runner}
	snap, err := reader.LoadEvidence(context.Background(), GraphEvidenceRequest{
		OCIRepoUIDs:         []string{ociUID},
		LambdaUIDs:          []string{"cr:lambda:fn"},
		ResourceUIDs:        []string{"cr:ecr:orders", "cr:lambda:fn"},
		ECRIaCMatchNames:    []string{"orders"},
		LambdaIaCMatchNames: []string{"orders"},
	})
	if err != nil {
		t.Fatalf("LoadEvidence() error = %v", err)
	}
	if _, ok := snap.ExistingOCIRepoUIDs[ociUID]; !ok {
		t.Fatal("ExistingOCIRepoUIDs missing ociUID")
	}
	if got := snap.OCIRepoBuiltFrom[ociUID]; !slices.Equal(got, []string{"repo:orders"}) {
		t.Fatalf("OCIRepoBuiltFrom = %v, want [repo:orders]", got)
	}
	if got := snap.IaCByResourceUID["cr:ecr:orders"]; len(got) != 1 || got[0].RepositoryID != "repo:tf-state" {
		t.Fatalf("IaCByResourceUID = %+v, want repo:tf-state", got)
	}
	// ECR IaC must have repo:tf-ecr + repo:cfn-ecr and MUST drop wrong-type aws_s3_bucket.orders!
	ecrDecls := snap.IaCByMatchName[IaCMatchKey{ResourceType: ResourceTypeECRRepository, MatchName: "orders"}]
	if len(ecrDecls) != 2 {
		t.Fatalf("ECR IaC declarations = %+v, want 2 (tf-ecr + cfn-ecr, excluding aws_s3_bucket)", ecrDecls)
	}
	for _, d := range ecrDecls {
		if d.RepositoryID == "repo:wrong-s3" {
			t.Fatalf("wrong-type aws_s3_bucket declaration leaked into ECR IaC: %+v", d)
		}
	}
	// Lambda IaC must be cleanly isolated in its own namespace.
	lambdaDecls := snap.IaCByMatchName[IaCMatchKey{ResourceType: ResourceTypeLambdaFunction, MatchName: "orders"}]
	if len(lambdaDecls) != 2 {
		t.Fatalf("Lambda IaC declarations = %+v, want 2 (tf-lambda + cfn-sam)", lambdaDecls)
	}
	if got := snap.WorkloadUsesByResourceUID["cr:lambda:fn"]; !slices.Equal(got, []string{"repo:workload-owner"}) {
		t.Fatalf("WorkloadUsesByResourceUID = %v, want [repo:workload-owner]", got)
	}
	if !snap.GitOpsRepoProfiles["repo:gitops"].IsSharedControlRepo() {
		t.Fatalf("repo:gitops profile = %+v, want IsSharedControlRepo()=true", snap.GitOpsRepoProfiles["repo:gitops"])
	}
	if p, ok := snap.GitOpsRepoProfiles["repo:workload-owner"]; !ok || p.Truncated || p.IsSharedControlRepo() {
		t.Fatalf("repo:workload-owner profile = %+v (ok=%v), want present, non-truncated, non-shared", p, ok)
	}
}

func TestNeo4jEvidenceReaderSetsTruncationFlagsAtLimitPlusOne(t *testing.T) {
	t.Parallel()

	ociUID := "oci-registry://" + testECRHost + "/orders"
	runner := &recordingGraphRunner{
		handler: func(cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "MATCH (img)-[:BUILT_FROM]->(r:Repository)"):
				// RowLimit=1 -> query requests limit=2; return 2 rows -> truncated!
				if got := params["limit"]; got != 2 {
					t.Errorf("limit param = %v, want RowLimit+1 = 2", got)
				}
				return []map[string]any{
					{"oci_repo_uid": ociUID, "repo_id": "repo:a"},
					{"oci_repo_uid": ociUID, "repo_id": "repo:b"},
				}, nil
			case strings.Contains(cypher, "AWS_lambda_function_uses_image"):
				return []map[string]any{
					{"lambda_uid": "cr:lambda:1", "repo_id": "repo:a"},
					{"lambda_uid": "cr:lambda:1", "repo_id": "repo:b"},
				}, nil
			case strings.Contains(cypher, "MATCHES_STATE"):
				return []map[string]any{
					{"resource_uid": "cr:ecr:1", "repo_id": "repo:a"},
					{"resource_uid": "cr:ecr:1", "repo_id": "repo:b"},
				}, nil
			case strings.Contains(cypher, "MATCH (cf:CloudFormationResource"):
				return []map[string]any{
					{"match_name": "orders", "repo_id": "repo:a"},
					{"match_name": "orders", "repo_id": "repo:b"},
				}, nil
			case strings.Contains(cypher, "MATCH (app)-[:DEPLOYS_FROM]->(r:Repository)"):
				return []map[string]any{
					{"oci_repo_uid": ociUID, "app_uid": "app-1", "repo_id": "repo:noisy"},
					{"oci_repo_uid": ociUID, "app_uid": "app-2", "repo_id": "repo:clean"},
				}, nil
			case strings.Contains(cypher, "WorkloadInstance"):
				return []map[string]any{
					{"resource_uid": "cr:ecr:1", "repo_id": "repo:a"},
					{"resource_uid": "cr:ecr:1", "repo_id": "repo:b"},
				}, nil
			case strings.Contains(cypher, "per_repo_limit_plus_one"):
				return []map[string]any{
					{"repo_id": "repo:noisy", "app_uids": []any{"app-1"}, "truncated": true},
				}, nil
			default:
				return nil, nil
			}
		},
	}

	reader := Neo4jEvidenceReader{Graph: runner, RowLimit: 1, GitOpsPerRepoLimit: 5}
	snap, err := reader.LoadEvidence(context.Background(), GraphEvidenceRequest{
		OCIRepoUIDs:      []string{ociUID},
		LambdaUIDs:       []string{"cr:lambda:1"},
		ResourceUIDs:     []string{"cr:ecr:1"},
		ECRIaCMatchNames: []string{"orders"},
	})
	if err != nil {
		t.Fatalf("LoadEvidence() error = %v", err)
	}
	if !snap.Truncated.OCIRepoBuiltFrom ||
		!snap.Truncated.LambdaBuiltFrom ||
		!snap.Truncated.IaCStateMatched ||
		!snap.Truncated.IaCByMatchName ||
		!snap.Truncated.GitOpsECRBridges ||
		!snap.Truncated.WorkloadUses {
		t.Fatalf("Truncated flags = %+v, want all graph leg truncation flags true", snap.Truncated)
	}
	if !snap.GitOpsRepoProfiles["repo:noisy"].Truncated {
		t.Fatalf("repo:noisy profile = %+v, want Truncated=true", snap.GitOpsRepoProfiles["repo:noisy"])
	}
}

func TestChunkStringsEdgeCases(t *testing.T) {
	t.Parallel()

	if got := chunkStrings(nil, 2); got != nil {
		t.Fatalf("chunkStrings(nil, 2) = %#v, want nil", got)
	}
	if got := chunkStrings([]string{}, 2); got != nil {
		t.Fatalf("chunkStrings(empty, 2) = %#v, want nil", got)
	}
	if got := chunkStrings([]string{"a", "b"}, 0); len(got) != 1 || !slices.Equal(got[0], []string{"a", "b"}) {
		t.Fatalf("chunkStrings(2 items, 0) = %#v, want single default-sized chunk [a b]", got)
	}
	if got := chunkStrings([]string{"a", "b"}, -3); len(got) != 1 || !slices.Equal(got[0], []string{"a", "b"}) {
		t.Fatalf("chunkStrings(2 items, -3) = %#v, want single default-sized chunk [a b]", got)
	}
	got := chunkStrings([]string{"a", "b", "c", "d", "e"}, 2)
	if len(got) != 3 || !slices.Equal(got[0], []string{"a", "b"}) || !slices.Equal(got[1], []string{"c", "d"}) || !slices.Equal(got[2], []string{"e"}) {
		t.Fatalf("chunkStrings(5 items, 2) = %#v, want [[a b] [c d] [e]]", got)
	}
}

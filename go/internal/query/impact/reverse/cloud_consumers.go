// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reverse

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// CloudConsumerRelTypes is the closed allowlist of AWS cloud-to-cloud
// relationship types (written by the AWS relationship reducer as
// AWS_<relationship_type>) whose source resource consumes, triggers,
// invokes, or routes to the target resource. Only these incoming edges count
// as verified cloud consumers in investigate_resource; structural edges
// (subnets, roles, KMS keys, log groups) never do.
var CloudConsumerRelTypes = []string{
	"AWS_apigateway_api_integrates_with_resource",
	"AWS_appsync_data_source_targets_resource",
	"AWS_bedrock_action_group_uses_lambda",
	"AWS_codepipeline_action_targets_lambda_function",
	"AWS_cognito_user_pool_uses_lambda_trigger",
	"AWS_config_rule_evaluated_by_lambda",
	"AWS_eventbridge_rule_targets_resource",
	"AWS_firehose_delivery_stream_uses_lambda_transform",
	"AWS_firehose_stream_uses_lambda_transform",
	"AWS_lambda_event_source_mapping_targets_function",
	"AWS_secretsmanager_secret_uses_rotation_lambda",
	"AWS_sns_topic_delivers_to_resource",
	"AWS_stepfunctions_state_machine_references_resource",
	"AWS_vpclattice_target_group_targets_lambda",
}

// CloudConsumersCypher reads bounded incoming cloud-to-cloud consumer edges
// for a CloudResource anchor. The relationship type union is a static
// allowlist, never caller text. anchor is the caller-rendered resource
// identity predicate (the CloudResource uid/arn index seek). A scoped
// caller's grant binds on consumer.repo_id in WHERE before LIMIT $limit so
// cross-tenant consumers cannot consume limit slots (#5167); bind the grant
// arrays with access.GraphParams.
func CloudConsumersCypher(anchor string, access querycontract.RepositoryAccessFilter) string {
	return fmt.Sprintf(`MATCH (consumer:CloudResource)-[rel:%s]->(resource:CloudResource)
WHERE (%s)%s
RETURN DISTINCT coalesce(consumer.uid, consumer.id, '') AS consumer_uid,
       coalesce(consumer.name, '') AS consumer_name,
       coalesce(consumer.resource_type, '') AS consumer_resource_type,
       coalesce(consumer.arn, '') AS consumer_arn,
       coalesce(consumer.account_id, '') AS consumer_account_id,
       coalesce(consumer.region, '') AS consumer_region,
       coalesce(consumer.repo_id, '') AS consumer_repo_id,
       type(rel) AS relationship_type,
       coalesce(rel.relationship_type, '') AS aws_relationship_type
ORDER BY relationship_type, consumer_uid
LIMIT $limit`, strings.Join(CloudConsumerRelTypes, "|"), anchor,
		access.GraphPredicateOnProperty("consumer", "repo_id"))
}

// DerivedBuildCypher reads the derived workflow-deploy-target
// DERIVED_OWNED_BY edges for a CloudResource anchor. A scoped caller's grant
// binds on repo.id in WHERE before LIMIT $limit (#5167); bind the grant
// arrays with access.GraphParams.
func DerivedBuildCypher(anchor string, access querycontract.RepositoryAccessFilter) string {
	return fmt.Sprintf(`MATCH (resource:CloudResource)-[rel:DERIVED_OWNED_BY]->(repo:Repository)
WHERE (%s)
  AND rel.match_basis = '%s'%s
RETURN DISTINCT repo.id AS repo_id,
       coalesce(repo.name, '') AS repo_name,
       coalesce(rel.match_key, '') AS match_key,
       rel.evidence_refs AS evidence_refs,
       rel.confidence AS confidence
ORDER BY repo_id
LIMIT $limit`, anchor, DerivedBuildResolutionPath,
		access.GraphPredicateOnProperty("repo", "id"))
}

// CloudEvidence is the CloudResource-only evidence read beside the workload
// and provenance-path sections of a resource investigation.
type CloudEvidence struct {
	Consumers          []map[string]any
	ConsumersSaturated bool
	DerivedBuilds      []map[string]any
}

// cloudAnchorParams copies the caller's anchor params and binds the row
// limit plus the scoped grant arrays for one cloud read. The copy keeps the
// two concurrent reads from sharing a map.
func cloudAnchorParams(
	anchorParams map[string]any,
	limit int,
	access querycontract.RepositoryAccessFilter,
) map[string]any {
	params := make(map[string]any, len(anchorParams)+1)
	for key, value := range anchorParams {
		params[key] = value
	}
	params["limit"] = limit + 1
	return access.GraphParams(params)
}

// LoadCloudEvidence reads incoming cloud consumers and derived workflow
// deploy-target build repositories for one CloudResource anchor, concurrently.
func LoadCloudEvidence(
	ctx context.Context,
	graph querycontract.GraphQuery,
	anchor string,
	anchorParams map[string]any,
	limit int,
	access querycontract.RepositoryAccessFilter,
) (CloudEvidence, error) {
	var (
		out                     CloudEvidence
		wg                      sync.WaitGroup
		consumerErr, derivedErr error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		out.Consumers, out.ConsumersSaturated, consumerErr = LoadCloudConsumers(ctx, graph, anchor, anchorParams, limit, access)
	}()
	go func() {
		defer wg.Done()
		out.DerivedBuilds, derivedErr = LoadDerivedBuilds(ctx, graph, anchor, anchorParams, limit, access)
	}()
	wg.Wait()
	if consumerErr != nil {
		return CloudEvidence{}, consumerErr
	}
	if derivedErr != nil {
		return CloudEvidence{}, derivedErr
	}
	return out, nil
}

// LoadCloudConsumers reads the verified incoming cloud consumers of one
// CloudResource anchor. The grant binds in the Cypher WHERE before the
// limit; the Go ImpactRepoIDAllowed check stays as defense in depth.
func LoadCloudConsumers(
	ctx context.Context,
	graph querycontract.GraphQuery,
	anchor string,
	anchorParams map[string]any,
	limit int,
	access querycontract.RepositoryAccessFilter,
) ([]map[string]any, bool, error) {
	rows, err := graph.Run(ctx, CloudConsumersCypher(anchor, access), cloudAnchorParams(anchorParams, limit, access))
	if err != nil {
		return nil, false, fmt.Errorf("load resource cloud consumers: %w", err)
	}
	consumers := make([]map[string]any, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		uid := querycontract.StringVal(row, "consumer_uid")
		relType := querycontract.StringVal(row, "relationship_type")
		if uid == "" || relType == "" {
			continue
		}
		// A consumer CloudResource carries no repository grant key unless
		// its repo_id is set, so a scoped caller sees only consumers whose
		// repo_id is granted (ImpactRepoIDAllowed denies an empty key).
		repoID := querycontract.StringVal(row, "consumer_repo_id")
		if !deployment.ImpactRepoIDAllowed(repoID, access) {
			continue
		}
		key := relType + "\x00" + uid
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		consumers = append(consumers, querycontract.CompactStringMap(map[string]any{
			"consumer_uid":           uid,
			"consumer_name":          querycontract.StringVal(row, "consumer_name"),
			"consumer_resource_type": querycontract.StringVal(row, "consumer_resource_type"),
			"consumer_arn":           querycontract.StringVal(row, "consumer_arn"),
			"account_id":             querycontract.StringVal(row, "consumer_account_id"),
			"region":                 querycontract.StringVal(row, "consumer_region"),
			"repo_id":                repoID,
			"relationship_type":      relType,
			"aws_relationship_type":  querycontract.StringVal(row, "aws_relationship_type"),
			"direction":              "incoming",
		}))
	}
	sort.SliceStable(consumers, func(i, j int) bool {
		ki := querycontract.StringVal(consumers[i], "relationship_type") + "\x00" + querycontract.StringVal(consumers[i], "consumer_uid")
		kj := querycontract.StringVal(consumers[j], "relationship_type") + "\x00" + querycontract.StringVal(consumers[j], "consumer_uid")
		return ki < kj
	})
	if len(consumers) > limit {
		return consumers[:limit], true, nil
	}
	return consumers, false, nil
}

// LoadDerivedBuilds reads the derived workflow deploy-target build
// repositories of one CloudResource anchor, grant-bound before the limit.
func LoadDerivedBuilds(
	ctx context.Context,
	graph querycontract.GraphQuery,
	anchor string,
	anchorParams map[string]any,
	limit int,
	access querycontract.RepositoryAccessFilter,
) ([]map[string]any, error) {
	rows, err := graph.Run(ctx, DerivedBuildCypher(anchor, access), cloudAnchorParams(anchorParams, limit, access))
	if err != nil {
		return nil, fmt.Errorf("load resource derived build repositories: %w", err)
	}
	builds := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		repoID := querycontract.StringVal(row, "repo_id")
		if repoID == "" || !deployment.ImpactRepoIDAllowed(repoID, access) {
			continue
		}
		build := map[string]any{
			"repo_id":       repoID,
			"repo_name":     querycontract.StringVal(row, "repo_name"),
			"match_key":     querycontract.StringVal(row, "match_key"),
			"evidence_refs": querycontract.StringSliceVal(row, "evidence_refs"),
		}
		if confidence := row["confidence"]; confidence != nil {
			build["confidence_score"] = confidence
		}
		builds = append(builds, build)
	}
	return builds, nil
}

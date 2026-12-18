// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// ResourceInvestigationCloudConsumerRelTypes is the closed allowlist of AWS
// cloud-to-cloud relationship types (written by the AWS relationship
// reducer as AWS_<relationship_type>) whose source resource consumes,
// triggers, invokes, or routes to the target resource. Only these incoming
// edges count as verified cloud consumers in investigate_resource; structural
// edges (subnets, roles, KMS keys, log groups) never do.
var ResourceInvestigationCloudConsumerRelTypes = []string{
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

// resourceInvestigationDerivedBuildMatchBasis is the DERIVED_OWNED_BY
// match_basis the cloud resource ownership reducer stamps for a static GitHub
// Actions `aws lambda update-function-code` deploy target (#12978). It is the
// only derived ownership basis that names a build/deploy source repository.
const resourceInvestigationDerivedBuildMatchBasis = "workflow_lambda_deploy_target"

// ResourceInvestigationCloudConsumersCypher reads bounded incoming
// cloud-to-cloud consumer edges for a CloudResource anchor. The relationship
// type union is a static allowlist, never caller text, and the anchor uses the
// CloudResource uid/arn index seek from ResourceInvestigationCandidateAnchor.
func ResourceInvestigationCloudConsumersCypher(selected *ResourceInvestigationCandidate) string {
	anchor := ResourceInvestigationCandidateAnchor("resource", selected)
	return fmt.Sprintf(`MATCH (consumer:CloudResource)-[rel:%s]->(resource:CloudResource)
WHERE (%s)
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
LIMIT $limit`, strings.Join(ResourceInvestigationCloudConsumerRelTypes, "|"), anchor)
}

// ResourceInvestigationDerivedBuildCypher reads the derived
// workflow-deploy-target DERIVED_OWNED_BY edges for a CloudResource anchor.
func ResourceInvestigationDerivedBuildCypher(selected *ResourceInvestigationCandidate) string {
	anchor := ResourceInvestigationCandidateAnchor("resource", selected)
	return fmt.Sprintf(`MATCH (resource:CloudResource)-[rel:DERIVED_OWNED_BY]->(repo:Repository)
WHERE (%s)
  AND rel.match_basis = '%s'
RETURN DISTINCT repo.id AS repo_id,
       coalesce(repo.name, '') AS repo_name,
       coalesce(rel.match_key, '') AS match_key,
       rel.evidence_refs AS evidence_refs,
       rel.confidence AS confidence
ORDER BY repo_id
LIMIT $limit`, anchor, resourceInvestigationDerivedBuildMatchBasis)
}

// resourceInvestigationCloudEvidence is the CloudResource-only evidence read
// beside the workload and provenance-path sections.
type resourceInvestigationCloudEvidence struct {
	consumers          []map[string]any
	consumersSaturated bool
	derivedBuilds      []map[string]any
}

// loadResourceInvestigationSectionsWithCloud loads the workload and
// provenance-path sections concurrently with the CloudResource cloud
// evidence, so the handler keeps one bounded read phase.
func (h *Handler) loadResourceInvestigationSectionsWithCloud(
	ctx context.Context,
	req ResourceInvestigationRequest,
	selected *ResourceInvestigationCandidate,
	access querycontract.RepositoryAccessFilter,
) ([]map[string]any, bool, []map[string]any, bool, []map[string]any, bool, resourceInvestigationCloudEvidence, error) {
	var (
		cloudEvidence resourceInvestigationCloudEvidence
		cloudErr      error
		cloudDone     = make(chan struct{})
	)
	go func() {
		defer close(cloudDone)
		cloudEvidence, cloudErr = h.loadResourceInvestigationCloudEvidence(ctx, req, selected, access)
	}()
	workloads, workloadsTruncated, incomingPaths, incomingTruncated, outgoingPaths, outgoingTruncated, err := h.loadResourceInvestigationSections(ctx, req, selected, access)
	<-cloudDone
	if err == nil {
		err = cloudErr
	}
	return workloads, workloadsTruncated, incomingPaths, incomingTruncated, outgoingPaths, outgoingTruncated, cloudEvidence, err
}

// loadResourceInvestigationCloudEvidence reads incoming cloud consumers and
// derived workflow deploy-target build repositories for a CloudResource
// anchor. Other anchor labels read nothing.
func (h *Handler) loadResourceInvestigationCloudEvidence(
	ctx context.Context,
	req ResourceInvestigationRequest,
	selected *ResourceInvestigationCandidate,
	access querycontract.RepositoryAccessFilter,
) (resourceInvestigationCloudEvidence, error) {
	var out resourceInvestigationCloudEvidence
	if selected == nil || resourceInvestigationAnchorLabel(selected) != "CloudResource" {
		return out, nil
	}
	var (
		wg                      sync.WaitGroup
		consumerErr, derivedErr error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		out.consumers, out.consumersSaturated, consumerErr = h.resourceInvestigationCloudConsumers(ctx, req, selected, access)
	}()
	go func() {
		defer wg.Done()
		out.derivedBuilds, derivedErr = h.resourceInvestigationDerivedBuilds(ctx, req, selected, access)
	}()
	wg.Wait()
	if consumerErr != nil {
		return resourceInvestigationCloudEvidence{}, consumerErr
	}
	if derivedErr != nil {
		return resourceInvestigationCloudEvidence{}, derivedErr
	}
	return out, nil
}

func (h *Handler) resourceInvestigationCloudConsumers(
	ctx context.Context,
	req ResourceInvestigationRequest,
	selected *ResourceInvestigationCandidate,
	access querycontract.RepositoryAccessFilter,
) ([]map[string]any, bool, error) {
	rows, err := h.Neo4j.Run(ctx, ResourceInvestigationCloudConsumersCypher(selected), ResourceInvestigationAnchorParams(selected, map[string]any{
		"limit": req.Limit + 1,
	}))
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
	consumers, truncated := trimImpactRows(consumers, req.Limit)
	return consumers, truncated, nil
}

func (h *Handler) resourceInvestigationDerivedBuilds(
	ctx context.Context,
	req ResourceInvestigationRequest,
	selected *ResourceInvestigationCandidate,
	access querycontract.RepositoryAccessFilter,
) ([]map[string]any, error) {
	rows, err := h.Neo4j.Run(ctx, ResourceInvestigationDerivedBuildCypher(selected), ResourceInvestigationAnchorParams(selected, map[string]any{
		"limit": req.Limit + 1,
	}))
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

// withCloudConsumers pages the cloud consumer section with the same offset
// window as the workload and provenance sections.
func (p *resourceInvestigationPage) withCloudConsumers(consumers []map[string]any, saturated bool) {
	p.consumers = p.pager.page(consumers, saturated)
}

// attachResourceInvestigationCloudConsumers adds cloud_consumers and clears
// the resource_usage_relationship_missing marker (and its limitation text)
// when verified cloud consumers exist. With neither workloads nor cloud
// consumers the marker stays.
func attachResourceInvestigationCloudConsumers(resp map[string]any, consumers []map[string]any) {
	if len(consumers) == 0 {
		return
	}
	resp["cloud_consumers"] = consumers
	resp["cloud_consumer_count"] = len(consumers)
	if missing, ok := resp["missing_evidence"].([]string); ok {
		kept := make([]string, 0, len(missing))
		for _, marker := range missing {
			if marker != "resource_usage_relationship_missing" {
				kept = append(kept, marker)
			}
		}
		resp["missing_evidence"] = kept
	}
	if limitations, ok := resp["limitations"].([]string); ok {
		kept := make([]string, 0, len(limitations))
		for _, limitation := range limitations {
			if limitation != resourceInvestigationUsageMissingLimitation {
				kept = append(kept, limitation)
			}
		}
		resp["limitations"] = kept
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workload

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	workloadid "github.com/eshu-hq/eshu/go/internal/contract/workload/id"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/workloadinstance"
)

const (
	workloadCloudResolutionModeRuntimeProvenance = "runtime_provenance"
	workloadCloudSkipProvenanceAmbiguous         = "provenance_workload_ambiguous"
	workloadCloudSkipProvenanceEnvMissing        = "provenance_environment_missing"
	workloadCloudSkipProvenanceEnvConflict       = "provenance_environment_conflict"
	workloadCloudSkipProvenanceInvalidInstance   = "provenance_instance_id_invalid"
)

// workloadCloudRelationshipAnchors lists each row's (workload, environment).
func workloadCloudRelationshipAnchors(rows []map[string]any) []workloadinstance.Anchor {
	anchors := make([]workloadinstance.Anchor, 0, len(rows))
	for _, row := range rows {
		anchors = append(anchors, workloadinstance.Anchor{WorkloadID: anyToString(row["workload_id"]), Environment: anyToString(row["environment"])})
	}
	return anchors
}

// workloadCloudRelationshipReadyRows counts the rows whose WorkloadInstance
// exists, which are the rows the writer's MATCH binds. With no lookup every
// row counts.
func workloadCloudRelationshipReadyRows(rows []map[string]any, eval workloadinstance.Evaluation) int {
	if len(eval.Missing) == 0 {
		return len(rows)
	}
	ready := 0
	for _, anchor := range workloadCloudRelationshipAnchors(rows) {
		if _, ok := eval.Existing[anchor]; ok {
			ready++
		}
	}
	return ready
}

type provenanceResourceCandidate struct {
	cloudUID        string
	imageAnchorUIDs []string
	envValues       map[string]struct{}
	envConflict     bool
	factID          string
	stableFactKey   string
	sourceSystem    string
	sourceRecordID  string
	collectorKind   string
}

type provenanceReadyLookup struct {
	base  workloadinstance.ExistenceLookup
	ready map[workloadinstance.Anchor]struct{}
}

func (l provenanceReadyLookup) ExistingAnchors(
	ctx context.Context,
	anchors []workloadinstance.Anchor,
) (map[workloadinstance.Anchor]struct{}, error) {
	out := make(map[workloadinstance.Anchor]struct{}, len(anchors))
	if l.base != nil {
		baseExisting, err := l.base.ExistingAnchors(ctx, anchors)
		if err != nil {
			return nil, err
		}
		for anchor := range baseExisting {
			out[anchor] = struct{}{}
		}
	}
	for _, anchor := range anchors {
		if _, ok := l.ready[anchor]; ok {
			out[anchor] = struct{}{}
		}
	}
	return out, nil
}

func provenanceInstanceAnchorSet(instances []workloadinstance.ProvenanceInstanceRow) map[workloadinstance.Anchor]struct{} {
	set := make(map[workloadinstance.Anchor]struct{}, len(instances))
	for _, inst := range instances {
		set[workloadinstance.Anchor{WorkloadID: inst.WorkloadID, Environment: inst.Environment}] = struct{}{}
	}
	return set
}

// appendProvenanceWorkloadRows resolves corroborated ECS services and Lambda
// functions via exact RUNS_IMAGE -> BUILT_FROM and APPLIED_AS <- MATCHES_STATE
// chains, minting unambiguous WorkloadInstance rows and enabling USES edges
// while failing closed on any ambiguity or environment conflict.
func (h WorkloadCloudRelationshipMaterializationHandler) appendProvenanceWorkloadRows(
	ctx context.Context,
	envelopes []facts.Envelope,
	rows []map[string]any,
	tally *workloadCloudRelationshipTally,
) ([]map[string]any, []workloadinstance.ProvenanceInstanceRow, string, error) {
	if h.ProvenanceWorkloads == nil || len(envelopes) == 0 {
		return rows, nil, "", nil
	}

	anchorOwned := make(map[string]struct{}, len(rows))
	existingRowsByUID := make(map[string][]map[string]any, len(rows))
	for _, row := range rows {
		uid := anyToString(row["cloud_resource_uid"])
		if uid == "" {
			continue
		}
		if anyToString(row["resolution_mode"]) == workloadCloudRelationshipModeWorkload {
			anchorOwned[uid] = struct{}{}
		}
		existingRowsByUID[uid] = append(existingRowsByUID[uid], row)
	}

	candidates := extractProvenanceCandidates(envelopes, anchorOwned)
	if len(candidates) == 0 {
		return rows, nil, "", nil
	}

	targets := make([]workloadinstance.ProvenanceTarget, 0, len(candidates))
	for _, cand := range candidates {
		targets = append(targets, workloadinstance.ProvenanceTarget{
			CloudResourceUID: cand.cloudUID,
			ImageAnchorUIDs:  cand.imageAnchorUIDs,
		})
	}
	foundByUID, err := h.ProvenanceWorkloads.LookupProvenanceWorkloads(ctx, targets)
	if err != nil {
		return nil, nil, "", fmt.Errorf("lookup provenance workloads for cloud resources: %w", err)
	}

	merged := make([]map[string]any, 0, len(rows)+len(candidates))
	merged = append(merged, rows...)
	seenEdges := make(map[string]struct{}, len(rows)+len(candidates))
	for _, row := range rows {
		key := anyToString(row["workload_id"]) + "\x00" + anyToString(row["environment"]) + "\x00" + anyToString(row["cloud_resource_uid"])
		seenEdges[key] = struct{}{}
	}

	instancesByID := make(map[string]workloadinstance.ProvenanceInstanceRow)
	provenanceEdgesAdded := 0
	for _, cand := range candidates {
		cands := foundByUID[cand.cloudUID]
		if len(cands) == 0 {
			continue
		}
		if len(cands) != 1 {
			tally.skipped[workloadCloudSkipProvenanceAmbiguous]++
			continue
		}
		w := cands[0]

		// If ecs_binding already bound this resource to the same unique
		// Workload, ensure the WorkloadInstance exists when absent on graph
		// or provenance-owned, without duplicating the USES edge.
		if existingRows := existingRowsByUID[cand.cloudUID]; len(existingRows) > 0 {
			for _, er := range existingRows {
				if anyToString(er["workload_id"]) != w.WorkloadID {
					continue
				}
				env := strings.TrimSpace(anyToString(er["environment"]))
				if env == "" || !shouldEmitProvenanceInstance(w, env) {
					continue
				}
				if instID := workloadid.NewWorkloadInstanceID(w.RepoID, w.WorkloadName, env).String(); instID != "" {
					addProvenanceInstanceRow(instancesByID, instID, w, env)
				}
			}
			continue
		}

		if w.ConfigEnvConflict || cand.envConflict {
			tally.skipped[workloadCloudSkipProvenanceEnvConflict]++
			continue
		}

		env, skipReason, ok := resolveProvenanceEnvironment(cand.envValues, w)
		if !ok {
			tally.skipped[skipReason]++
			continue
		}
		instanceID := workloadid.NewWorkloadInstanceID(w.RepoID, w.WorkloadName, env).String()
		if instanceID == "" {
			tally.skipped[workloadCloudSkipProvenanceInvalidInstance]++
			continue
		}
		if shouldEmitProvenanceInstance(w, env) {
			addProvenanceInstanceRow(instancesByID, instanceID, w, env)
		}

		edgeKey := w.WorkloadID + "\x00" + env + "\x00" + cand.cloudUID
		if _, dup := seenEdges[edgeKey]; dup {
			continue
		}
		seenEdges[edgeKey] = struct{}{}
		basis, reason := provenanceBasisAndReason(w.Source)
		merged = append(merged, map[string]any{
			"workload_id":           w.WorkloadID,
			"cloud_resource_uid":    cand.cloudUID,
			"relationship_type":     string(edgetype.Uses),
			"resolution_mode":       workloadCloudResolutionModeRuntimeProvenance,
			"environment":           env,
			"relationship_basis":    basis,
			"service_anchor_source": workloadCloudResolutionModeRuntimeProvenance,
			"service_anchor_reason": reason,
			"source_fact_id":        cand.factID,
			"stable_fact_key":       cand.stableFactKey,
			"source_system":         cand.sourceSystem,
			"source_record_id":      cand.sourceRecordID,
			"collector_kind":        cand.collectorKind,
		})
		provenanceEdgesAdded++
	}

	sort.Slice(merged, func(i, j int) bool {
		left := anyToString(merged[i]["workload_id"]) + "@" + anyToString(merged[i]["environment"]) + "->" + anyToString(merged[i]["cloud_resource_uid"])
		right := anyToString(merged[j]["workload_id"]) + "@" + anyToString(merged[j]["environment"]) + "->" + anyToString(merged[j]["cloud_resource_uid"])
		if left != right {
			return left < right
		}
		return anyToString(merged[i]["resolution_mode"]) < anyToString(merged[j]["resolution_mode"])
	})

	instanceRows := make([]workloadinstance.ProvenanceInstanceRow, 0, len(instancesByID))
	for _, row := range instancesByID {
		instanceRows = append(instanceRows, row)
	}
	sort.Slice(instanceRows, func(i, j int) bool {
		return instanceRows[i].InstanceID < instanceRows[j].InstanceID
	})

	if len(instanceRows) == 0 && provenanceEdgesAdded == 0 {
		return merged, nil, "", nil
	}
	summary := fmt.Sprintf("; %d provenance workload instance(s), %d provenance USES edge(s)", len(instanceRows), provenanceEdgesAdded)
	return merged, instanceRows, summary, nil
}

func addProvenanceInstanceRow(
	byID map[string]workloadinstance.ProvenanceInstanceRow,
	instanceID string,
	w workloadinstance.ProvenanceCandidateWorkload,
	env string,
) {
	if _, exists := byID[instanceID]; exists {
		return
	}
	byID[instanceID] = workloadinstance.ProvenanceInstanceRow{
		InstanceID:     instanceID,
		WorkloadID:     w.WorkloadID,
		WorkloadName:   w.WorkloadName,
		WorkloadKind:   w.WorkloadKind,
		Classification: w.Classification,
		Environment:    env,
		RepoID:         w.RepoID,
		Provenance:     string(w.Source),
	}
}

func shouldEmitProvenanceInstance(w workloadinstance.ProvenanceCandidateWorkload, env string) bool {
	if slices.Contains(w.ProvenanceEnvironments, env) {
		return true
	}
	return !slices.Contains(w.ExistingEnvironments, env)
}

func resolveProvenanceEnvironment(
	resourceEnvs map[string]struct{},
	w workloadinstance.ProvenanceCandidateWorkload,
) (string, string, bool) {
	merged := make(map[string]struct{}, len(resourceEnvs)+1)
	for env := range resourceEnvs {
		merged[env] = struct{}{}
	}
	if cfgEnv := strings.TrimSpace(w.ConfigEnvironment); cfgEnv != "" {
		merged[cfgEnv] = struct{}{}
	}
	if len(merged) > 1 {
		return "", workloadCloudSkipProvenanceEnvConflict, false
	}
	if len(merged) == 1 {
		for env := range merged {
			return env, "", true
		}
	}
	if len(w.ExistingEnvironments) == 1 {
		if env := strings.TrimSpace(w.ExistingEnvironments[0]); env != "" && !slices.Contains(w.ProvenanceEnvironments, env) {
			return env, "", true
		}
	}
	return "", workloadCloudSkipProvenanceEnvMissing, false
}

func provenanceBasisAndReason(source workloadinstance.ProvenanceSourceKind) (basis, reason string) {
	switch source {
	case workloadinstance.ProvenanceSourceImageAndApplied:
		return "image_and_applied_state_workload", "runtime_image_and_iac_state"
	case workloadinstance.ProvenanceSourceAppliedState:
		return "terraform_applied_state_workload", "iac_applied_state_config"
	default:
		return "image_built_from_workload", "runtime_image_built_from"
	}
}

func extractProvenanceCandidates(
	envelopes []facts.Envelope,
	anchorOwned map[string]struct{},
) []provenanceResourceCandidate {
	tasksByService := provenanceRunningTasksByService(envelopes)
	byUID := make(map[string]provenanceResourceCandidate)

	for _, env := range envelopes {
		if env.FactKind != cloud.AWSResourceFactKind || env.IsTombstone {
			continue
		}
		resource, err := schemadecode.DecodeAWSResource(env)
		if err != nil {
			continue
		}
		accountID := strings.TrimSpace(resource.AccountID)
		region := strings.TrimSpace(resource.Region)
		resourceID := strings.TrimSpace(resource.ResourceID)
		resourceType := strings.TrimSpace(resource.ResourceType)
		if accountID == "" || region == "" || resourceID == "" || resourceType == "" {
			continue
		}
		cloudUID := cloudjoin.CloudResourceUID(accountID, region, resourceType, resourceID)
		if _, owned := anchorOwned[cloudUID]; owned {
			continue
		}
		if _, dup := byUID[cloudUID]; dup {
			continue
		}

		var imageAnchors []string
		switch strings.ToLower(resourceType) {
		case "aws_ecs_service":
			attrs := nestedResourceAttributes(resource.Attributes)
			clusterARN := payloadcore.PayloadStr(attrs, "cluster_arn")
			name := strings.TrimSpace(payloadcore.DerefString(resource.Name))
			if name == "" {
				name = ecsBindingShortServiceName(payloadcore.DerefString(resource.ARN))
			}
			if clusterARN == "" || name == "" {
				continue
			}
			taskUIDs := tasksByService[ecsBindingTaskKey{cluster: clusterARN, group: "service:" + name}]
			if len(taskUIDs) == 0 {
				// Fail closed for uncorroborated ECS services.
				continue
			}
			imageAnchors = append(append([]string(nil), taskUIDs...), cloudUID)
		case "aws_lambda_function":
			imageAnchors = []string{cloudUID}
		default:
			continue
		}

		envValues, conflict := provenanceResourceEnvironments(resource)
		byUID[cloudUID] = provenanceResourceCandidate{
			cloudUID:        cloudUID,
			imageAnchorUIDs: imageAnchors,
			envValues:       envValues,
			envConflict:     conflict,
			factID:          env.FactID,
			stableFactKey:   env.StableFactKey,
			sourceSystem:    env.SourceRef.SourceSystem,
			sourceRecordID:  env.SourceRef.SourceRecordID,
			collectorKind:   env.CollectorKind,
		}
	}

	out := make([]provenanceResourceCandidate, 0, len(byUID))
	for _, cand := range byUID {
		out = append(out, cand)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].cloudUID < out[j].cloudUID
	})
	return out
}

func provenanceRunningTasksByService(envelopes []facts.Envelope) map[ecsBindingTaskKey][]string {
	tasksByService := make(map[ecsBindingTaskKey][]string)
	for _, env := range envelopes {
		if env.FactKind != cloud.AWSResourceFactKind || env.IsTombstone {
			continue
		}
		resource, err := schemadecode.DecodeAWSResource(env)
		if err != nil {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(resource.ResourceType)) {
		case "aws_ecs_task", "ecs.task":
		default:
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(payloadcore.DerefString(resource.State)), "RUNNING") {
			continue
		}
		attrs := nestedResourceAttributes(resource.Attributes)
		clusterARN := payloadcore.PayloadStr(attrs, "cluster_arn")
		group := payloadcore.PayloadStr(attrs, "group")
		if clusterARN == "" || group == "" {
			continue
		}
		taskAttrs, err := awsv1.DecodeResourceECSTaskAttributes(resource)
		if err != nil {
			continue
		}
		hasDigest := false
		for _, c := range taskAttrs.Containers {
			if strings.TrimSpace(c.ImageDigest) != "" {
				hasDigest = true
				break
			}
		}
		if !hasDigest {
			continue
		}
		taskUID := cloudjoin.CloudResourceUID(
			strings.TrimSpace(resource.AccountID),
			strings.TrimSpace(resource.Region),
			strings.TrimSpace(resource.ResourceType),
			strings.TrimSpace(resource.ResourceID),
		)
		if taskUID == "" {
			continue
		}
		key := ecsBindingTaskKey{cluster: clusterARN, group: group}
		if !slices.Contains(tasksByService[key], taskUID) {
			tasksByService[key] = append(tasksByService[key], taskUID)
		}
	}
	for key := range tasksByService {
		sort.Strings(tasksByService[key])
	}
	return tasksByService
}

func nestedResourceAttributes(attrs map[string]any) map[string]any {
	if nested, ok := attrs["attributes"].(map[string]any); ok {
		return nested
	}
	return nil
}

func provenanceResourceEnvironments(resource awsv1.Resource) (map[string]struct{}, bool) {
	vals := make(map[string]struct{})
	if anchorAttrs, err := awsv1.DecodeResourceAnchorAttributes(resource); err == nil {
		if env := strings.TrimSpace(anchorAttrs.Environment); env != "" {
			vals[env] = struct{}{}
		}
	}
	if nested := nestedResourceAttributes(resource.Attributes); nested != nil {
		if env := strings.TrimSpace(payloadcore.PayloadStr(nested, "environment")); env != "" {
			vals[env] = struct{}{}
		}
	}
	if resource.Tags != nil {
		for _, key := range []string{"environment", "Environment", "env", "Env"} {
			if env := strings.TrimSpace((*resource.Tags)[key]); env != "" {
				vals[env] = struct{}{}
			}
		}
	}
	return vals, len(vals) > 1
}

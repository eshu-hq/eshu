// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package internetexposure

import (
	"sort"
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// ECRRuntimeRefKind identifies a runtime workload referencing an ECR image digest.
type ECRRuntimeRefKind string

const (
	// ECRRuntimeRefECSTask identifies an active Amazon ECS task reference.
	ECRRuntimeRefECSTask ECRRuntimeRefKind = "aws_ecs_task"
	// ECRRuntimeRefLambda identifies an active AWS Lambda function reference.
	ECRRuntimeRefLambda ECRRuntimeRefKind = "aws_lambda_function"
	// ECRRuntimeRefKubernetes identifies an active Kubernetes WorkloadInstance reference.
	ECRRuntimeRefKubernetes ECRRuntimeRefKind = "WorkloadInstance"
)

// ECRRuntimeReference captures one candidate runtime workload reference to an
// ECR container image digest.
type ECRRuntimeReference struct {
	Kind              ECRRuntimeRefKind
	WorkloadUID       string
	ImageDigest       string
	ImageRef          string
	Active            bool
	Retracted         bool
	ExposureTier      ExposureTier
	OpenInternetPorts []int
}

// ECRImageExposureInput holds an ECR image digest and all observed runtime
// workload references for exposure inheritance.
type ECRImageExposureInput struct {
	ImageUID    string
	ImageDigest string
	References  []ECRRuntimeReference
}

// NormalizeSHA256Digest validates and canonicalizes a sha256:<hex> digest.
// Tag-only references or non-hex values return ("", false).
func NormalizeSHA256Digest(raw string) (string, bool) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if !strings.HasPrefix(trimmed, "sha256:") {
		return "", false
	}
	hexPart := trimmed[len("sha256:"):]
	if len(hexPart) == 0 {
		return "", false
	}
	for i := 0; i < len(hexPart); i++ {
		c := hexPart[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')
		if !isHex {
			return "", false
		}
	}
	return trimmed, true
}

// DeriveECRImageExposure derives an ECR image's standardized ExposureTier and
// open internet ports from active runtime references across ECS tasks, Lambda
// functions, and Kubernetes workloads.
//
// Zero matching active runtime references classify strictly as
// UNUSED_IN_RUNTIME with empty open_internet_ports. Tag-only, empty-digest,
// inactive, or retracted references never confer exposure.
func DeriveECRImageExposure(input ECRImageExposureInput) ExposureAssessment {
	targetDigest, ok := NormalizeSHA256Digest(input.ImageDigest)
	if !ok {
		return ExposureAssessment{
			Tier:              "",
			OpenInternetPorts: []int{},
			Reason:            "missing_or_invalid_image_digest",
			Ambiguous:         true,
		}
	}

	var matchedActive int
	var bestTier ExposureTier
	var ports []int

	for _, ref := range input.References {
		if !ref.Active || ref.Retracted {
			continue
		}
		refDigest, valid := NormalizeSHA256Digest(ref.ImageDigest)
		if !valid || refDigest != targetDigest {
			continue
		}
		matchedActive++
		bestTier = HigherExposureTier(bestTier, ref.ExposureTier)
		if isExposedTier(ref.ExposureTier) {
			ports = append(ports, ref.OpenInternetPorts...)
		}
	}

	if matchedActive == 0 {
		return ExposureAssessment{
			Tier:              ExposureTierUnusedInRuntime,
			OpenInternetPorts: []int{},
			Reason:            "zero_active_runtime_references",
		}
	}
	if bestTier == "" {
		return ExposureAssessment{
			Tier:              "",
			OpenInternetPorts: []int{},
			Reason:            "runtime_reference_exposure_unknown",
			Ambiguous:         true,
		}
	}
	return ExposureAssessment{
		Tier:              bestTier,
		OpenInternetPorts: NormalizeOpenInternetPorts(ports),
		Reason:            "inherited_from_active_runtime",
	}
}

func extractDigestFromImageRef(ref string) string {
	idx := strings.Index(strings.ToLower(ref), "@sha256:")
	if idx < 0 {
		return ""
	}
	candidate := ref[idx+1:]
	if digest, ok := NormalizeSHA256Digest(candidate); ok {
		return digest
	}
	return ""
}

func extractResourceImageDigests(rec indirectResource) []string {
	var rawDigests []string
	for _, key := range []string{"image_digest", "running_image_digest"} {
		if d, ok := NormalizeSHA256Digest(payloadcore.PayloadString(rec.attrs, key)); ok {
			rawDigests = append(rawDigests, d)
		}
	}
	if d := extractDigestFromImageRef(payloadcore.PayloadString(rec.attrs, "image_uri")); d != "" {
		rawDigests = append(rawDigests, d)
	}
	if d := extractDigestFromImageRef(payloadcore.PayloadString(rec.attrs, "image")); d != "" {
		rawDigests = append(rawDigests, d)
	}
	for _, container := range payloadcore.MapSlice(rec.attrs["containers"]) {
		if d, ok := NormalizeSHA256Digest(payloadcore.PayloadString(container, "image_digest")); ok {
			rawDigests = append(rawDigests, d)
		}
	}
	return payloadcore.UniqueSortedStrings(rawDigests)
}

func isWorkloadActive(rec indirectResource) bool {
	status := strings.ToUpper(strings.TrimSpace(payloadcore.PayloadString(rec.attrs, "last_status")))
	if status == "" {
		status = strings.ToUpper(strings.TrimSpace(payloadcore.PayloadString(rec.attrs, "status")))
	}
	switch status {
	case "STOPPED", "DEACTIVATING", "INACTIVE", "DELETED", "TERMINATED":
		return false
	}
	if activeVal, ok := rec.attrs["active"]; ok {
		if activeBool, isBool := activeVal.(bool); isBool {
			return activeBool
		}
	}
	return true
}

func (t *indirectTopology) collectECRRuntimeReferences(workloadAssessments map[string]ExposureAssessment) []ECRRuntimeReference {
	var refs []ECRRuntimeReference
	uids := sortedStringKeys(t.resourcesByUID)
	for _, uid := range uids {
		rec := t.resourcesByUID[uid]
		var kind ECRRuntimeRefKind
		switch rec.resourceType {
		case "aws_ecs_task":
			kind = ECRRuntimeRefECSTask
		case awsv1.ResourceTypeLambdaFunction:
			kind = ECRRuntimeRefLambda
		case "WorkloadInstance", "k8s_workload", "k8s_pod", "k8s_deployment":
			kind = ECRRuntimeRefKubernetes
		default:
			continue
		}
		active := isWorkloadActive(rec)
		assessment, hasAssessment := workloadAssessments[uid]
		if !hasAssessment {
			if rawTier := ExposureTier(strings.TrimSpace(payloadcore.PayloadString(rec.attrs, "exposure_tier"))); ExposureTierRank(rawTier) > 0 {
				assessment = ExposureAssessment{
					Tier:              rawTier,
					OpenInternetPorts: extractIntSliceAttr(rec.attrs, "open_internet_ports"),
				}
			} else if active {
				assessment = ExposureAssessment{Tier: ExposureTierPrivate, OpenInternetPorts: []int{}}
			}
		}
		for _, digest := range extractResourceImageDigests(rec) {
			refs = append(refs, ECRRuntimeReference{
				Kind:              kind,
				WorkloadUID:       uid,
				ImageDigest:       digest,
				Active:            active,
				ExposureTier:      assessment.Tier,
				OpenInternetPorts: assessment.OpenInternetPorts,
			})
		}
	}
	return refs
}

func extractIntSliceAttr(attrs map[string]any, key string) []int {
	switch typed := attrs[key].(type) {
	case []int:
		return NormalizeOpenInternetPorts(typed)
	case []any:
		var out []int
		for _, item := range typed {
			switch n := item.(type) {
			case int:
				out = append(out, n)
			case int64:
				out = append(out, int(n))
			case float64:
				out = append(out, int(n))
			}
		}
		return NormalizeOpenInternetPorts(out)
	default:
		return []int{}
	}
}

func (t *indirectTopology) buildECRImageExposureRows(workloadAssessments map[string]ExposureAssessment) []map[string]any {
	var imageUIDs []string
	for uid, rec := range t.resourcesByUID {
		if rec.resourceType == "aws_ecr_image" && t.isLocalResource(uid) {
			imageUIDs = append(imageUIDs, uid)
		}
	}
	if len(imageUIDs) == 0 {
		return nil
	}
	sort.Strings(imageUIDs)
	refs := t.collectECRRuntimeReferences(workloadAssessments)

	rows := make([]map[string]any, 0, len(imageUIDs))
	for _, uid := range imageUIDs {
		rec := t.resourcesByUID[uid]
		digest := strings.TrimSpace(payloadcore.PayloadString(rec.attrs, "image_digest"))
		if digest == "" {
			digest = strings.TrimSpace(rec.resourceID)
		}
		assessment := DeriveECRImageExposure(ECRImageExposureInput{
			ImageUID:    uid,
			ImageDigest: digest,
			References:  refs,
		})
		state := IndirectExposureStateNotExposed
		indirectlyExposed := false
		if isExposedTier(assessment.Tier) {
			state = IndirectExposureStateExposed
			indirectlyExposed = true
		} else if assessment.Ambiguous {
			state = IndirectExposureStateUnknown
		}
		rows = append(rows, map[string]any{
			"uid":                 uid,
			"indirectly_exposed":  indirectlyExposed,
			"state":               state,
			"reason":              assessment.Reason,
			"entry_point_uid":     "",
			"hop_count":           0,
			"via_uids":            []string{},
			"waf_posture":         WAFPostureUnknown,
			"origin_bypass_risk":  false,
			"exposure_tier":       string(assessment.Tier),
			"open_internet_ports": assessment.OpenInternetPorts,
			"source_fact_id":      rec.factID,
		})
	}
	return rows
}

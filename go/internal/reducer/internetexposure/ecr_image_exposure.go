// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package internetexposure

import (
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

const sha256HexLength = 64

type ecrImageCandidate struct {
	uid    string
	digest string
	factID string
}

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

// NormalizeSHA256Digest validates and canonicalizes a sha256:<64-hex> digest.
// Tag-only references, wrong-length hex strings, or non-hex values return ("", false).
func NormalizeSHA256Digest(raw string) (string, bool) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if !strings.HasPrefix(trimmed, "sha256:") {
		return "", false
	}
	hexPart := trimmed[len("sha256:"):]
	if len(hexPart) != sha256HexLength {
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

// DeriveECRImageExposures derives standardized ExposureAssessments for a batch
// of ECR/container image inputs keyed by ImageUID (or normalized ImageDigest if
// ImageUID is blank). Safe for cross-scope callers over :ContainerImage,
// aws_ecs_task, aws_lambda_function, and Kubernetes WorkloadInstance data.
func DeriveECRImageExposures(inputs []ECRImageExposureInput) map[string]ExposureAssessment {
	if len(inputs) == 0 {
		return nil
	}
	out := make(map[string]ExposureAssessment, len(inputs))
	for _, in := range inputs {
		key := strings.TrimSpace(in.ImageUID)
		if key == "" {
			key = strings.TrimSpace(in.ImageDigest)
		}
		out[key] = DeriveECRImageExposure(in)
	}
	return out
}

// DeriveECRImageExposure derives an ECR image's standardized ExposureTier and
// open internet ports from active runtime references across ECS tasks, Lambda
// functions, and Kubernetes workloads.
//
// Zero matching active runtime references classify strictly as
// UNUSED_IN_RUNTIME with empty open_internet_ports. Tag-only, empty-digest,
// inactive, or retracted references never confer exposure. Any active matching
// reference with unknown exposure fails closed unless another active reference
// already proves the maximum tier (PUBLIC-DIRECT+REACHABLE).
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
	var hasUnknownActiveRef bool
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
		if ExposureTierRank(ref.ExposureTier) == 0 {
			hasUnknownActiveRef = true
			continue
		}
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
	if bestTier == "" || (hasUnknownActiveRef && bestTier != ExposureTierPublicDirectReachable) {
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
	for _, key := range []string{"resolved_image_uri", "image_uri", "image"} {
		if d := extractDigestFromImageRef(payloadcore.PayloadString(rec.attrs, key)); d != "" {
			rawDigests = append(rawDigests, d)
		}
	}
	for _, container := range payloadcore.MapSlice(rec.attrs["containers"]) {
		if d, ok := NormalizeSHA256Digest(payloadcore.PayloadString(container, "image_digest")); ok {
			rawDigests = append(rawDigests, d)
		}
		for _, key := range []string{"image", "image_uri"} {
			if d := extractDigestFromImageRef(payloadcore.PayloadString(container, key)); d != "" {
				rawDigests = append(rawDigests, d)
			}
		}
	}
	return payloadcore.UniqueSortedStrings(rawDigests)
}

func isInactiveWorkloadStatus(raw string) bool {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "STOPPED", "DEACTIVATING", "DEPROVISIONING", "STOPPING", "TERMINATED", "DELETED", "INACTIVE":
		return true
	default:
		return false
	}
}

func isWorkloadActive(rec indirectResource) bool {
	if isInactiveWorkloadStatus(payloadcore.DerefString(rec.raw.State)) {
		return false
	}
	if isInactiveWorkloadStatus(payloadcore.PayloadString(rec.attrs, "last_status")) {
		return false
	}
	if isInactiveWorkloadStatus(payloadcore.PayloadString(rec.attrs, "status")) {
		return false
	}
	if activeVal, ok := rec.attrs["active"]; ok {
		if activeBool, isBool := activeVal.(bool); isBool {
			return activeBool
		}
	}
	return true
}

func (t *indirectTopology) addAWSImageReferenceEnvelope(env facts.Envelope) {
	ref, err := schemadecode.DecodeAWSImageReference(env)
	if err != nil {
		return
	}
	if t.scopeID != "" && env.ScopeID != "" && env.ScopeID != t.scopeID {
		return
	}
	rawDigest := strings.TrimSpace(ref.ImageDigest)
	if rawDigest == "" {
		rawDigest = strings.TrimSpace(ref.ManifestDigest)
	}
	resourceID := rawDigest
	if normalized, ok := NormalizeSHA256Digest(rawDigest); ok {
		rawDigest = normalized
		resourceID = normalized
	} else if resourceID == "" {
		resourceID = strings.TrimSpace(ref.RepositoryName)
	}
	if resourceID == "" {
		return
	}
	uid := cloudjoin.CloudResourceUID(ref.AccountID, ref.Region, "aws_ecr_image", resourceID)
	t.ecrImageCandidates[uid] = ecrImageCandidate{
		uid:    uid,
		digest: rawDigest,
		factID: env.FactID,
	}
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
	candidates := make(map[string]ecrImageCandidate, len(t.ecrImageCandidates))
	for uid, cand := range t.ecrImageCandidates {
		candidates[uid] = cand
	}
	for uid, rec := range t.resourcesByUID {
		if rec.resourceType == "aws_ecr_image" && t.isLocalResource(uid) {
			digest := strings.TrimSpace(payloadcore.PayloadString(rec.attrs, "image_digest"))
			if digest == "" {
				digest = strings.TrimSpace(rec.resourceID)
			}
			candidates[uid] = ecrImageCandidate{
				uid:    uid,
				digest: digest,
				factID: rec.factID,
			}
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	imageUIDs := sortedStringKeys(candidates)
	refs := t.collectECRRuntimeReferences(workloadAssessments)

	inputs := make([]ECRImageExposureInput, 0, len(imageUIDs))
	for _, uid := range imageUIDs {
		inputs = append(inputs, ECRImageExposureInput{
			ImageUID:    uid,
			ImageDigest: candidates[uid].digest,
			References:  refs,
		})
	}
	assessments := DeriveECRImageExposures(inputs)

	rows := make([]map[string]any, 0, len(imageUIDs))
	for _, uid := range imageUIDs {
		cand := candidates[uid]
		assessment := assessments[uid]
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
			"exposure_tier":       exposureTierValue(assessment.Tier),
			"open_internet_ports": assessment.OpenInternetPorts,
			"source_fact_id":      cand.factID,
		})
	}
	return rows
}

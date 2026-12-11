// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package exposure

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/internetexposure"
)

const sha256HexLength = 64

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
	ExposureTier      internetexposure.ExposureTier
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
func DeriveECRImageExposures(inputs []ECRImageExposureInput) map[string]internetexposure.ExposureAssessment {
	if len(inputs) == 0 {
		return nil
	}
	out := make(map[string]internetexposure.ExposureAssessment, len(inputs))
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
func DeriveECRImageExposure(input ECRImageExposureInput) internetexposure.ExposureAssessment {
	targetDigest, ok := NormalizeSHA256Digest(input.ImageDigest)
	if !ok {
		return internetexposure.ExposureAssessment{
			Tier:              "",
			OpenInternetPorts: []int{},
			Reason:            "missing_or_invalid_image_digest",
			Ambiguous:         true,
		}
	}

	var matchedActive int
	var bestTier internetexposure.ExposureTier
	var hasUnknownActiveRef bool
	var ports []int
	exposedRankFloor := internetexposure.ExposureTierRank(internetexposure.ExposureTierPublicViaLB)

	for _, ref := range input.References {
		if !ref.Active || ref.Retracted {
			continue
		}
		refDigest, valid := NormalizeSHA256Digest(ref.ImageDigest)
		if !valid || refDigest != targetDigest {
			continue
		}
		matchedActive++
		refRank := internetexposure.ExposureTierRank(ref.ExposureTier)
		if refRank == 0 {
			hasUnknownActiveRef = true
			continue
		}
		bestTier = internetexposure.HigherExposureTier(bestTier, ref.ExposureTier)
		if refRank >= exposedRankFloor {
			ports = append(ports, ref.OpenInternetPorts...)
		}
	}

	if matchedActive == 0 {
		return internetexposure.ExposureAssessment{
			Tier:              internetexposure.ExposureTierUnusedInRuntime,
			OpenInternetPorts: []int{},
			Reason:            "zero_active_runtime_references",
		}
	}
	if bestTier == "" || (hasUnknownActiveRef && bestTier != internetexposure.ExposureTierPublicDirectReachable) {
		return internetexposure.ExposureAssessment{
			Tier:              "",
			OpenInternetPorts: []int{},
			Reason:            "runtime_reference_exposure_unknown",
			Ambiguous:         true,
		}
	}
	return internetexposure.ExposureAssessment{
		Tier:              bestTier,
		OpenInternetPorts: internetexposure.NormalizeOpenInternetPorts(ports),
		Reason:            "inherited_from_active_runtime",
	}
}

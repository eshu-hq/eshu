// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package exposure

import (
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/internetexposure"
)

func TestNormalizeSHA256DigestBoundaries(t *testing.T) {
	t.Parallel()

	validCases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "lowercase digits and a-f boundaries",
			raw:  "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			want: "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		},
		{
			name: "uppercase trimmed",
			raw:  "  SHA256:09AF" + strings.Repeat("0", 60) + "  ",
			want: "sha256:09af" + strings.Repeat("0", 60),
		},
	}
	for _, tc := range validCases {
		got, ok := NormalizeSHA256Digest(tc.raw)
		if !ok || got != tc.want {
			t.Fatalf("%s: NormalizeSHA256Digest(%q) = (%q, %v), want (%q, true)", tc.name, tc.raw, got, ok, tc.want)
		}
	}

	invalidCases := []string{
		"",
		"latest",
		"md5:" + strings.Repeat("a", 64),
		"sha256:" + strings.Repeat("a", 63),
		"sha256:" + strings.Repeat("a", 65),
		"sha256:" + "/" + strings.Repeat("0", 63),
		"sha256:" + ":" + strings.Repeat("0", 63),
		"sha256:" + "`" + strings.Repeat("0", 63),
		"sha256:" + "g" + strings.Repeat("0", 63),
	}
	for _, raw := range invalidCases {
		if got, ok := NormalizeSHA256Digest(raw); ok || got != "" {
			t.Fatalf("NormalizeSHA256Digest(%q) = (%q, %v), want (\"\", false)", raw, got, ok)
		}
	}
}

func TestDeriveECRImageExposureInheritanceUnusedGuardsAndFailClosed(t *testing.T) {
	t.Parallel()

	const digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	const otherDigest = "sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	const imgUID = "oci-descriptor://" + digest

	tests := []struct {
		name       string
		input      ECRImageExposureInput
		wantTier   internetexposure.ExposureTier
		wantPorts  []int
		wantAmbig  bool
		wantReason string
	}{
		{
			name: "zero active runtime references classified strictly as UNUSED_IN_RUNTIME",
			input: ECRImageExposureInput{
				ImageUID:    imgUID,
				ImageDigest: digest,
			},
			wantTier:   internetexposure.ExposureTierUnusedInRuntime,
			wantPorts:  []int{},
			wantReason: "zero_active_runtime_references",
		},
		{
			name: "inherits highest exposure tier and merges ports across ECS, Lambda, and K8s while ignoring PRIVATE ports",
			input: ECRImageExposureInput{
				ImageUID:    imgUID,
				ImageDigest: digest,
				References: []ECRRuntimeReference{
					{
						Kind:              ECRRuntimeRefECSTask,
						WorkloadUID:       "aws:123456789012:us-east-1:aws_ecs_task:task-1",
						ImageDigest:       digest,
						Active:            true,
						ExposureTier:      internetexposure.ExposureTierPrivate,
						OpenInternetPorts: []int{9999},
					},
					{
						Kind:              ECRRuntimeRefLambda,
						WorkloadUID:       "aws:123456789012:us-east-1:aws_lambda_function:fn-1",
						ImageDigest:       digest,
						Active:            true,
						ExposureTier:      internetexposure.ExposureTierPublicViaLBReachable,
						OpenInternetPorts: []int{443},
					},
					{
						Kind:              ECRRuntimeRefKubernetes,
						WorkloadUID:       "k8s:prod:default:WorkloadInstance:api",
						ImageDigest:       digest,
						Active:            true,
						ExposureTier:      internetexposure.ExposureTierPublicDirectReachable,
						OpenInternetPorts: []int{8443, 80},
					},
				},
			},
			wantTier:   internetexposure.ExposureTierPublicDirectReachable,
			wantPorts:  []int{80, 443, 8443},
			wantReason: "inherited_from_active_runtime",
		},
		{
			name: "inherits PUBLIC-VIA-LB tier and its open ports at exact exposed rank floor",
			input: ECRImageExposureInput{
				ImageUID:    imgUID,
				ImageDigest: digest,
				References: []ECRRuntimeReference{
					{
						Kind:              ECRRuntimeRefECSTask,
						WorkloadUID:       "task-via-lb",
						ImageDigest:       digest,
						Active:            true,
						ExposureTier:      internetexposure.ExposureTierPublicViaLB,
						OpenInternetPorts: []int{443},
					},
					{
						Kind:              ECRRuntimeRefKubernetes,
						WorkloadUID:       "k8s-pub-ip-not-open",
						ImageDigest:       digest,
						Active:            true,
						ExposureTier:      internetexposure.ExposureTierPublicIPNotOpen,
						OpenInternetPorts: []int{22},
					},
				},
			},
			wantTier:   internetexposure.ExposureTierPublicViaLB,
			wantPorts:  []int{443},
			wantReason: "inherited_from_active_runtime",
		},
		{
			name: "guards: tag-only, empty digest, inactive, retracted, and mismatched digest refs MUST NOT confer exposure",
			input: ECRImageExposureInput{
				ImageUID:    imgUID,
				ImageDigest: digest,
				References: []ECRRuntimeReference{
					{
						Kind:              ECRRuntimeRefECSTask,
						WorkloadUID:       "task-tag-only",
						ImageRef:          "123456789012.dkr.ecr.us-east-1.amazonaws.com/app:latest",
						Active:            true,
						ExposureTier:      internetexposure.ExposureTierPublicDirectReachable,
						OpenInternetPorts: []int{443},
					},
					{
						Kind:              ECRRuntimeRefKubernetes,
						WorkloadUID:       "k8s-empty-digest",
						ImageDigest:       "",
						Active:            true,
						ExposureTier:      internetexposure.ExposureTierPublicDirectReachable,
						OpenInternetPorts: []int{80},
					},
					{
						Kind:              ECRRuntimeRefECSTask,
						WorkloadUID:       "task-stopped",
						ImageDigest:       digest,
						Active:            false,
						ExposureTier:      internetexposure.ExposureTierPublicDirectReachable,
						OpenInternetPorts: []int{443},
					},
					{
						Kind:              ECRRuntimeRefLambda,
						WorkloadUID:       "fn-retracted",
						ImageDigest:       digest,
						Active:            true,
						Retracted:         true,
						ExposureTier:      internetexposure.ExposureTierPublicViaLBReachable,
						OpenInternetPorts: []int{443},
					},
					{
						Kind:              ECRRuntimeRefKubernetes,
						WorkloadUID:       "k8s-other-digest",
						ImageDigest:       otherDigest,
						Active:            true,
						ExposureTier:      internetexposure.ExposureTierPublicDirectReachable,
						OpenInternetPorts: []int{8080},
					},
				},
			},
			wantTier:   internetexposure.ExposureTierUnusedInRuntime,
			wantPorts:  []int{},
			wantReason: "zero_active_runtime_references",
		},
		{
			name: "ambiguous: ECR image with missing digest fails closed",
			input: ECRImageExposureInput{
				ImageUID:    "oci-descriptor://missing",
				ImageDigest: "",
			},
			wantTier:   "",
			wantPorts:  []int{},
			wantAmbig:  true,
			wantReason: "missing_or_invalid_image_digest",
		},
		{
			name: "ambiguous: single active matching reference with unknown tier fails closed",
			input: ECRImageExposureInput{
				ImageUID:    imgUID,
				ImageDigest: digest,
				References: []ECRRuntimeReference{
					{
						Kind:        ECRRuntimeRefECSTask,
						WorkloadUID: "task-unknown-tier",
						ImageDigest: digest,
						Active:      true,
					},
				},
			},
			wantTier:   "",
			wantPorts:  []int{},
			wantAmbig:  true,
			wantReason: "runtime_reference_exposure_unknown",
		},
		{
			name: "ambiguous: unknown active reference alongside non-max PUBLIC-VIA-LB+REACHABLE fails closed",
			input: ECRImageExposureInput{
				ImageUID:    imgUID,
				ImageDigest: digest,
				References: []ECRRuntimeReference{
					{
						Kind:              ECRRuntimeRefLambda,
						WorkloadUID:       "fn-1",
						ImageDigest:       digest,
						Active:            true,
						ExposureTier:      internetexposure.ExposureTierPublicViaLBReachable,
						OpenInternetPorts: []int{443},
					},
					{
						Kind:        ECRRuntimeRefECSTask,
						WorkloadUID: "task-unk",
						ImageDigest: digest,
						Active:      true,
					},
				},
			},
			wantTier:   "",
			wantPorts:  []int{},
			wantAmbig:  true,
			wantReason: "runtime_reference_exposure_unknown",
		},
		{
			name: "max-tier-wins: unknown active reference alongside PUBLIC-DIRECT+REACHABLE cannot be outranked",
			input: ECRImageExposureInput{
				ImageUID:    imgUID,
				ImageDigest: digest,
				References: []ECRRuntimeReference{
					{
						Kind:              ECRRuntimeRefKubernetes,
						WorkloadUID:       "k8s-pub",
						ImageDigest:       digest,
						Active:            true,
						ExposureTier:      internetexposure.ExposureTierPublicDirectReachable,
						OpenInternetPorts: []int{80},
					},
					{
						Kind:        ECRRuntimeRefECSTask,
						WorkloadUID: "task-unk",
						ImageDigest: digest,
						Active:      true,
					},
				},
			},
			wantTier:   internetexposure.ExposureTierPublicDirectReachable,
			wantPorts:  []int{80},
			wantReason: "inherited_from_active_runtime",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := DeriveECRImageExposure(tc.input)
			if got.Tier != tc.wantTier {
				t.Fatalf("Tier = %q, want %q (reason=%q)", got.Tier, tc.wantTier, got.Reason)
			}
			if !reflect.DeepEqual(got.OpenInternetPorts, tc.wantPorts) {
				t.Fatalf("OpenInternetPorts = %v, want %v", got.OpenInternetPorts, tc.wantPorts)
			}
			if got.Ambiguous != tc.wantAmbig {
				t.Fatalf("Ambiguous = %v, want %v", got.Ambiguous, tc.wantAmbig)
			}
			if got.Reason != tc.wantReason {
				t.Fatalf("Reason = %q, want %q", got.Reason, tc.wantReason)
			}
		})
	}
}

func TestDeriveECRImageExposuresBatchAndKeyFallback(t *testing.T) {
	t.Parallel()

	if got := DeriveECRImageExposures(nil); got != nil {
		t.Fatalf("DeriveECRImageExposures(nil) = %#v, want nil", got)
	}

	const d1 = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const d2 = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	got := DeriveECRImageExposures([]ECRImageExposureInput{
		{
			ImageUID:    "oci-descriptor://" + d1,
			ImageDigest: d1,
			References: []ECRRuntimeReference{
				{
					Kind:              ECRRuntimeRefLambda,
					WorkloadUID:       "fn-1",
					ImageDigest:       d1,
					Active:            true,
					ExposureTier:      internetexposure.ExposureTierPublicViaLBReachable,
					OpenInternetPorts: []int{443},
				},
			},
		},
		{
			ImageUID:    "   ",
			ImageDigest: " " + d2 + " ",
		},
	})
	if len(got) != 2 {
		t.Fatalf("len(DeriveECRImageExposures) = %d, want 2", len(got))
	}
	if got["oci-descriptor://"+d1].Tier != internetexposure.ExposureTierPublicViaLBReachable {
		t.Fatalf("d1 assessment = %+v, want PUBLIC-VIA-LB+REACHABLE", got["oci-descriptor://"+d1])
	}
	if got[d2].Tier != internetexposure.ExposureTierUnusedInRuntime {
		t.Fatalf("d2 fallback-key assessment = %+v, want UNUSED_IN_RUNTIME", got[d2])
	}
}

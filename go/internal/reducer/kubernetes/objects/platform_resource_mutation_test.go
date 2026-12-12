// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package objects

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func TestDecodePlatformResourceErrorWrappingAndEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("nil payload returns required string error", func(t *testing.T) {
		t.Parallel()
		env := platformEnvelope(t, "f-nil-payload", nil)
		env.Payload = nil
		_, err := decodePlatformResource(env)
		if !errors.Is(err, errPlatformResourceRequiredString) {
			t.Fatalf("err = %v, want errors.Is(errPlatformResourceRequiredString)", err)
		}
	})

	t.Run("present nil required field wraps errPlatformResourceRequiredString", func(t *testing.T) {
		t.Parallel()
		payload := objectPayload("pr-nil", map[string]any{
			"family":                 "karpenter",
			"group_version_resource": "karpenter.sh/v1/nodepools",
			"kind":                   "NodePool",
		})
		payload["object_id"] = nil
		_, err := decodePlatformResource(platformEnvelope(t, "f-nil-val", payload))
		if !errors.Is(err, errPlatformResourceRequiredString) {
			t.Fatalf("err = %v, want errors.Is(errPlatformResourceRequiredString)", err)
		}
	})

	t.Run("non-string required field wraps errPlatformResourceRequiredString", func(t *testing.T) {
		t.Parallel()
		payload := objectPayload("pr-int", map[string]any{
			"family":                 "karpenter",
			"group_version_resource": "karpenter.sh/v1/nodepools",
			"kind":                   42,
		})
		_, err := decodePlatformResource(platformEnvelope(t, "f-int-val", payload))
		if !errors.Is(err, errPlatformResourceRequiredString) {
			t.Fatalf("err = %v, want errors.Is(errPlatformResourceRequiredString)", err)
		}
	})

	t.Run("unmarshalable payload wraps json UnsupportedTypeError", func(t *testing.T) {
		t.Parallel()
		payload := objectPayload("pr-chan", map[string]any{
			"family":                 "karpenter",
			"group_version_resource": "karpenter.sh/v1/nodepools",
			"kind":                   "NodePool",
			"unmarshalable":          make(chan int),
		})
		_, err := decodePlatformResource(platformEnvelope(t, "f-chan", payload))
		var unsupported *json.UnsupportedTypeError
		if !errors.As(err, &unsupported) {
			t.Fatalf("err = %v, want errors.As(*json.UnsupportedTypeError)", err)
		}
	})

	t.Run("wrong nested type wraps json UnmarshalTypeError and surfaces field", func(t *testing.T) {
		t.Parallel()
		payload := objectPayload("pr-bad-cond", map[string]any{
			"family":                 "karpenter",
			"group_version_resource": "karpenter.sh/v1/nodepools",
			"kind":                   "NodePool",
			"conditions":             "not-a-slice",
		})
		_, err := decodePlatformResource(platformEnvelope(t, "f-bad-cond", payload))
		var typeErr *json.UnmarshalTypeError
		if !errors.As(err, &typeErr) {
			t.Fatalf("err = %v, want errors.As(*json.UnmarshalTypeError)", err)
		}
		var factErr *factschema.DecodeError
		if !errors.As(err, &factErr) || factErr.Field != "conditions" {
			t.Fatalf("FactError = %+v, want Field=conditions", factErr)
		}
	})

	t.Run("unknown family wraps errPlatformResourceUnknownFamily", func(t *testing.T) {
		t.Parallel()
		payload := objectPayload("pr-flux", map[string]any{
			"family":                 "flux",
			"group_version_resource": "karpenter.sh/v1/nodepools",
			"kind":                   "NodePool",
		})
		_, err := decodePlatformResource(platformEnvelope(t, "f-flux", payload))
		if !errors.Is(err, errPlatformResourceUnknownFamily) {
			t.Fatalf("err = %v, want errors.Is(errPlatformResourceUnknownFamily)", err)
		}
	})
}

func TestParsePlatformGVRAndKindAndGroupBoundaries(t *testing.T) {
	t.Parallel()

	invalidGVRs := []string{
		"",
		" argoproj.io/v1alpha1/appprojects",
		"argoproj.io/v1alpha1/appprojects ",
		"argoproj.io/v1alpha1",
		"a/b/c/d",
		"/v1/appprojects",
		"argoproj.io//appprojects",
		"argoproj.io/v1/",
		"argoproj.io/ v1 /appprojects",
		"argoproj.io/v1/ appprojects",
		" argoproj.io/v1/appprojects",
	}
	for _, gvr := range invalidGVRs {
		if g, v, r, ok := parsePlatformGVR(gvr); ok {
			t.Errorf("parsePlatformGVR(%q) = (%q,%q,%q,true), want ok=false", gvr, g, v, r)
		}
	}
	g, v, r, ok := parsePlatformGVR("argoproj.io/v1alpha1/appprojects")
	if !ok || g != "argoproj.io" || v != "v1alpha1" || r != "appprojects" {
		t.Fatalf("parsePlatformGVR valid = (%q,%q,%q,%v)", g, v, r, ok)
	}

	validKinds := []string{"A", "Z09azAZ", "XRole9", "XRole0", strings.Repeat("A", maxKubernetesKindLength)}
	for _, k := range validKinds {
		if !isValidKubernetesKind(k) {
			t.Errorf("isValidKubernetesKind(%q) = false, want true", k)
		}
	}
	invalidKinds := []string{"", "aRole", "9Role", "Role:", "Role/", "Role@", strings.Repeat("A", maxKubernetesKindLength+1)}
	for _, k := range invalidKinds {
		if isValidKubernetesKind(k) {
			t.Errorf("isValidKubernetesKind(%q) = true, want false", k)
		}
	}

	if !isDeniedDynamicPlatformGroup("batch") || !isDeniedDynamicPlatformGroup("core") {
		t.Error("single-label built-in groups must be denied for dynamic crossplane resources")
	}
	if isDeniedDynamicPlatformGroup("platform.example.org") {
		t.Error("custom DNS group platform.example.org must be allowed")
	}

	// Prove batch/v1/widgets (dotless group, non-reserved resource) quarantines via isDeniedDynamicPlatformGroup.
	env := platformEnvelope(t, "f-batch-widget", objectPayload("obj-batch-widget", map[string]any{
		"family":                 "crossplane",
		"group_version_resource": "batch/v1/widgets",
		"kind":                   "Widget9",
	}))
	res, _ := project(t, Request{ClusterID: "c1", Envelopes: []facts.Envelope{env}})
	if len(res.Quarantined) != 1 || res.Quarantined[0].Field != "group_version_resource" {
		t.Fatalf("batch/v1/widgets quarantined = %+v, want 1 group_version_resource quarantine", res.Quarantined)
	}
	_ = cloud.KubernetesPlatformResourceFactKind
}

func TestResolvePlatformResourceKindErrorWrapping(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		family  string
		gvr     string
		kind    string
		wantErr error
	}{
		{"invalid GVR", "argocd", "bad-gvr", "AppProject", errPlatformResourceInvalidGVR},
		{"family mismatch", "grafana", "argoproj.io/v1alpha1/appprojects", "AppProject", errPlatformResourceFamilyMismatch},
		{"unauthoritative static group", "argocd", "evil.example.io/v1/appprojects", "AppProject", errPlatformResourceUnmappedGVR},
		{"unmapped non-crossplane GVR", "argocd", "argoproj.io/v1alpha1/widgets", "Widget", errPlatformResourceUnmappedGVR},
		{"denied dynamic group", "crossplane", "batch/v1/widgets", "Widget", errPlatformResourceUnmappedGVR},
		{"reserved non-platform resource", "crossplane", "platform.example.org/v1/deployments", "Deployment", errPlatformResourceUnmappedGVR},
		{"denied core resource", "crossplane", "platform.example.org/v1/secrets", "Secret", errPlatformResourceUnmappedGVR},
		{"invalid dynamic kind", "crossplane", "platform.example.org/v1/xroles", "bad-kind", errPlatformResourceInvalidKind},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := resolvePlatformResourceKind(tc.family, tc.gvr, tc.kind)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("resolvePlatformResourceKind(%q,%q,%q) err = %v, want errors.Is(%v)", tc.family, tc.gvr, tc.kind, err, tc.wantErr)
			}
		})
	}
}

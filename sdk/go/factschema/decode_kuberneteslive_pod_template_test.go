// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"reflect"
	"testing"

	kuberneteslivev1 "github.com/eshu-hq/eshu/sdk/go/factschema/kuberneteslive/v1"
)

func klStr(v string) *string { return &v }
func klBool(v bool) *bool    { return &v }
func klI32(v int32) *int32   { return &v }
func klI64(v int64) *int64   { return &v }

// fullKubernetesLivePodTemplate populates every PodTemplate and
// PodTemplateContainer field, including the eshu-sdk#108 additive fields, so a
// round trip proves none of them is dropped by the hand-written encoder.
func fullKubernetesLivePodTemplate() kuberneteslivev1.PodTemplate {
	return kuberneteslivev1.PodTemplate{
		ObjectID:             "kube-obj:demo-cluster:core-v1-pods:payments:checkout-7d9:1a2b3c4d",
		ClusterID:            klStr("demo-cluster"),
		Namespace:            klStr("payments"),
		Name:                 klStr("checkout-7d9"),
		WorkloadUID:          klStr("11111111-2222-3333-4444-555555555555"),
		GroupVersionResource: klStr("core/v1/pods"),
		ServiceAccount:       klStr("checkout-sa"),
		Containers: []kuberneteslivev1.PodTemplateContainer{{
			Name:                klStr("checkout"),
			Image:               klStr("registry.example.com/checkout:1.2.3"),
			Init:                klBool(false),
			Ports:               []int32{8080},
			EnvKeys:             []string{"PORT"},
			EnvFromSecret:       klBool(true),
			ResolvedImageDigest: klStr("registry.example.com/checkout@sha256:01"),
			CPURequest:          klStr("250m"),
			CPULimit:            klStr("1"),
			MemoryRequest:       klStr("256Mi"),
			MemoryLimit:         klStr("512Mi"),
			SecurityContext: &kuberneteslivev1.ContainerSecurityContextSummary{
				Privileged:               klBool(false),
				AllowPrivilegeEscalation: klBool(false),
				ReadOnlyRootFilesystem:   klBool(true),
				RunAsNonRoot:             klBool(true),
				RunAsUser:                klI64(10001),
				DroppedCapabilities:      []string{"ALL"},
				AddedCapabilities:        []string{"NET_BIND_SERVICE"},
			},
			RestartCount: klI32(3),
		}},
		ImageRefs:          []string{"registry.example.com/checkout:1.2.3"},
		Selector:           map[string]string{"app": "checkout"},
		Labels:             map[string]string{"app": "checkout"},
		Annotations:        map[string]string{"argocd.argoproj.io/tracking-id": "checkout:/Pod:payments/checkout"},
		CorrelationAnchors: []string{"kube-obj:demo-cluster:core-v1-pods:payments:checkout-7d9:1a2b3c4d"},
		DesiredReplicas:    klI32(2),
		ReadyReplicas:      klI32(2),
		AvailableReplicas:  klI32(2),
		PodPhase:           klStr("Running"),
		NodeName:           klStr("node-worker-01.example.invalid"),
		SecretRefs:         []string{"checkout-db"},
		ConfigMapRefs:      []string{"checkout-config"},
		PVCRefs:            []string{"checkout-cache"},
		SecurityContext: &kuberneteslivev1.PodSecurityContextSummary{
			RunAsNonRoot: klBool(true),
			RunAsUser:    klI64(10001),
			FSGroup:      klI64(2000),
			HostNetwork:  klBool(false),
			HostPID:      klBool(false),
			HostIPC:      klBool(false),
		},
		RestartCount: klI32(3),
		Conditions: []kuberneteslivev1.ObjectConditionSummary{
			{Type: klStr("Ready"), Status: klStr("True")},
			{Type: klStr("PodScheduled"), Status: klStr("True"), Reason: klStr("Scheduled")},
		},
	}
}

// TestDecodeKubernetesLivePodTemplate_AdditiveFieldsRoundTrip proves every
// eshu-sdk#108 additive PodTemplate and PodTemplateContainer field survives
// Encode -> Decode both in memory and after a JSON (JSONB-shaped) round trip,
// including the pointer-to-struct security_context nested inside a container
// slice element.
func TestDecodeKubernetesLivePodTemplate_AdditiveFieldsRoundTrip(t *testing.T) {
	t.Parallel()

	assertCloudflareRoundTrip(t, FactKindKubernetesLivePodTemplate, fullKubernetesLivePodTemplate(),
		EncodeKubernetesLivePodTemplate, DecodeKubernetesLivePodTemplate)
}

// TestEncodeKubernetesLivePodTemplate_AdditiveFieldsOnWire pins the wire key
// names the encoder writes for the additive fields, so a renamed json tag or a
// key dropped from the hand-written encoder fails here and not only as an
// opaque struct mismatch.
func TestEncodeKubernetesLivePodTemplate_AdditiveFieldsOnWire(t *testing.T) {
	t.Parallel()

	payload, err := EncodeKubernetesLivePodTemplate(fullKubernetesLivePodTemplate())
	if err != nil {
		t.Fatalf("EncodeKubernetesLivePodTemplate() error = %v, want nil", err)
	}
	for _, key := range []string{"node_name", "secret_refs", "configmap_refs", "pvc_refs", "security_context", "restart_count", "conditions"} {
		if _, ok := payload[key]; !ok {
			t.Errorf("payload missing top-level key %q", key)
		}
	}
	containers, ok := payload["containers"].([]map[string]any)
	if !ok || len(containers) != 1 {
		t.Fatalf("payload containers = %#v, want one encoded container", payload["containers"])
	}
	for _, key := range []string{"cpu_request", "cpu_limit", "memory_request", "memory_limit", "security_context", "restart_count"} {
		if _, ok := containers[0][key]; !ok {
			t.Errorf("payload container missing key %q", key)
		}
	}
}

// TestDecodeKubernetesLivePodTemplate_LegacyPayloadKeepsAdditiveFieldsNil is
// the backward-compatibility proof: a payload emitted before eshu-sdk#108 (no
// additive keys, JSONB-shaped values) still decodes, and every additive field
// stays nil rather than defaulting to a zero value.
func TestDecodeKubernetesLivePodTemplate_LegacyPayloadKeepsAdditiveFieldsNil(t *testing.T) {
	t.Parallel()

	legacy := map[string]any{
		"object_id":  "kube-obj:demo-cluster:apps-v1-deployments:payments:checkout:1a2b3c4d",
		"cluster_id": "demo-cluster",
		"containers": []any{map[string]any{
			"name":  "checkout",
			"image": "registry.example.com/checkout:1.2.3",
			"ports": []any{float64(8080)},
		}},
		"desired_replicas": float64(2),
	}
	got, err := DecodeKubernetesLivePodTemplate(testEnvelope(legacy))
	if err != nil {
		t.Fatalf("DecodeKubernetesLivePodTemplate(legacy) error = %v, want nil", err)
	}
	want := kuberneteslivev1.PodTemplate{
		ObjectID:  "kube-obj:demo-cluster:apps-v1-deployments:payments:checkout:1a2b3c4d",
		ClusterID: klStr("demo-cluster"),
		Containers: []kuberneteslivev1.PodTemplateContainer{{
			Name:  klStr("checkout"),
			Image: klStr("registry.example.com/checkout:1.2.3"),
			Ports: []int32{8080},
		}},
		DesiredReplicas: klI32(2),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DecodeKubernetesLivePodTemplate(legacy) = %+v, want %+v", got, want)
	}
}

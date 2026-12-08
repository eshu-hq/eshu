// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"testing"

	kuberneteslivev1 "github.com/eshu-hq/eshu/sdk/go/factschema/kuberneteslive/v1"
)

// TestDecodeKubernetesLiveResources_AllFieldsRoundTrip proves every field of
// the eshu-sdk#108 network, node, storage, and metadata-only kinds survives
// Encode -> Decode in memory and after a JSON (JSONB-shaped) round trip.
func TestDecodeKubernetesLiveResources_AllFieldsRoundTrip(t *testing.T) {
	t.Parallel()

	t.Run(FactKindKubernetesLiveService, func(t *testing.T) {
		t.Parallel()
		assertCloudflareRoundTrip(t, FactKindKubernetesLiveService, kuberneteslivev1.Service{
			ObjectID:             "kube-obj:demo-cluster:core-v1-services:payments:checkout:aa01",
			ClusterID:            klStr("demo-cluster"),
			Namespace:            klStr("payments"),
			Name:                 klStr("checkout"),
			UID:                  klStr("svc-uid-1"),
			GroupVersionResource: klStr("core/v1/services"),
			Type:                 klStr("LoadBalancer"),
			ClusterIP:            klStr("10.100.0.10"),
			ExternalName:         klStr("checkout.example.com"),
			Ports: []kuberneteslivev1.ServicePort{{
				Name: klStr("http"), Protocol: klStr("TCP"), Port: klI32(80), TargetPort: klStr("8080"), NodePort: klI32(30080),
			}},
			Selector:              map[string]string{"app": "checkout"},
			LoadBalancerIngresses: []string{"abc.elb.amazonaws.com"},
			Labels:                map[string]string{"app": "checkout"},
			Annotations:           map[string]string{"argocd.argoproj.io/tracking-id": "checkout:/Service:payments/checkout"},
			CorrelationAnchors:    []string{"kube-obj:demo-cluster:core-v1-services:payments:checkout:aa01"},
		}, EncodeKubernetesLiveService, DecodeKubernetesLiveService)
	})

	t.Run(FactKindKubernetesLiveIngress, func(t *testing.T) {
		t.Parallel()
		assertCloudflareRoundTrip(t, FactKindKubernetesLiveIngress, kuberneteslivev1.Ingress{
			ObjectID:             "kube-obj:demo-cluster:networking-v1-ingresses:payments:checkout:aa02",
			ClusterID:            klStr("demo-cluster"),
			Namespace:            klStr("payments"),
			Name:                 klStr("checkout"),
			UID:                  klStr("ing-uid-1"),
			GroupVersionResource: klStr("networking.k8s.io/v1/ingresses"),
			IngressClass:         klStr("alb"),
			Hostnames:            []string{"checkout.example.com"},
			Paths: []kuberneteslivev1.IngressPath{{
				Host: klStr("checkout.example.com"), Path: klStr("/"), PathType: klStr("Prefix"),
				BackendService: klStr("checkout"), BackendPort: klStr("http"),
			}},
			LoadBalancerIngresses: []string{"abc.elb.amazonaws.com"},
			TLSSecretNames:        []string{"checkout-tls"},
			Labels:                map[string]string{"app": "checkout"},
			Annotations:           map[string]string{"alb.ingress.kubernetes.io/scheme": "internet-facing"},
			CorrelationAnchors:    []string{"checkout.example.com"},
		}, EncodeKubernetesLiveIngress, DecodeKubernetesLiveIngress)
	})

	t.Run(FactKindKubernetesLiveNode, func(t *testing.T) {
		t.Parallel()
		assertCloudflareRoundTrip(t, FactKindKubernetesLiveNode, kuberneteslivev1.Node{
			ObjectID:             "kube-obj:demo-cluster:core-v1-nodes::ip-10-0-1-23:aa03",
			ClusterID:            klStr("demo-cluster"),
			Name:                 klStr("node-worker-01.example.invalid"),
			UID:                  klStr("node-uid-1"),
			GroupVersionResource: klStr("core/v1/nodes"),
			ProviderID:           klStr("aws:///us-east-1a/i-0123456789abcdef0"),
			InstanceType:         klStr("m6i.large"),
			Zone:                 klStr("us-east-1a"),
			Region:               klStr("us-east-1"),
			Nodegroup:            klStr("general"),
			KubeletVersion:       klStr("v1.31.2-eks-1234567"),
			Ready:                klBool(true),
			Unschedulable:        klBool(false),
			Conditions: []kuberneteslivev1.ObjectConditionSummary{
				{Type: klStr("Ready"), Status: klStr("True"), Reason: klStr("KubeletReady")},
			},
			Labels:             map[string]string{"topology.kubernetes.io/zone": "us-east-1a"},
			CorrelationAnchors: []string{"i-0123456789abcdef0"},
		}, EncodeKubernetesLiveNode, DecodeKubernetesLiveNode)
	})

	t.Run(FactKindKubernetesLivePersistentVolumeClaim, func(t *testing.T) {
		t.Parallel()
		assertCloudflareRoundTrip(t, FactKindKubernetesLivePersistentVolumeClaim, kuberneteslivev1.PersistentVolumeClaim{
			ObjectID:             "kube-obj:demo-cluster:core-v1-persistentvolumeclaims:payments:cache:aa04",
			ClusterID:            klStr("demo-cluster"),
			Namespace:            klStr("payments"),
			Name:                 klStr("checkout-cache"),
			UID:                  klStr("pvc-uid-1"),
			GroupVersionResource: klStr("core/v1/persistentvolumeclaims"),
			StorageClass:         klStr("gp3"),
			VolumeName:           klStr("pvc-0a1b2c"),
			Phase:                klStr("Bound"),
			AccessModes:          []string{"ReadWriteOnce"},
			RequestedStorage:     klStr("10Gi"),
			CapacityStorage:      klStr("10Gi"),
			Labels:               map[string]string{"app": "checkout"},
			CorrelationAnchors:   []string{"pvc-0a1b2c"},
		}, EncodeKubernetesLivePersistentVolumeClaim, DecodeKubernetesLivePersistentVolumeClaim)
	})

	t.Run(FactKindKubernetesLivePersistentVolume, func(t *testing.T) {
		t.Parallel()
		assertCloudflareRoundTrip(t, FactKindKubernetesLivePersistentVolume, kuberneteslivev1.PersistentVolume{
			ObjectID:             "kube-obj:demo-cluster:core-v1-persistentvolumes::pvc-0a1b2c:aa05",
			ClusterID:            klStr("demo-cluster"),
			Name:                 klStr("pvc-0a1b2c"),
			UID:                  klStr("pv-uid-1"),
			GroupVersionResource: klStr("core/v1/persistentvolumes"),
			StorageClass:         klStr("gp3"),
			Phase:                klStr("Bound"),
			ReclaimPolicy:        klStr("Delete"),
			CapacityStorage:      klStr("10Gi"),
			AccessModes:          []string{"ReadWriteOnce"},
			ClaimNamespace:       klStr("payments"),
			ClaimName:            klStr("checkout-cache"),
			CSIDriver:            klStr("ebs.csi.aws.com"),
			CSIVolumeHandle:      klStr("vol-0123456789abcdef0"),
			Labels:               map[string]string{"topology.kubernetes.io/zone": "us-east-1a"},
			CorrelationAnchors:   []string{"vol-0123456789abcdef0"},
		}, EncodeKubernetesLivePersistentVolume, DecodeKubernetesLivePersistentVolume)
	})

	t.Run(FactKindKubernetesLiveConfigMapMetadata, func(t *testing.T) {
		t.Parallel()
		assertCloudflareRoundTrip(t, FactKindKubernetesLiveConfigMapMetadata, kuberneteslivev1.ConfigMapMetadata{
			ObjectID:             "kube-obj:demo-cluster:core-v1-configmaps:payments:checkout-config:aa06",
			ClusterID:            klStr("demo-cluster"),
			Namespace:            klStr("payments"),
			Name:                 klStr("checkout-config"),
			UID:                  klStr("cm-uid-1"),
			GroupVersionResource: klStr("core/v1/configmaps"),
			DataKeys:             []string{"LOG_LEVEL", "FEATURE_FLAGS"},
			BinaryDataKeys:       []string{"ca.der"},
			Immutable:            klBool(true),
			Labels:               map[string]string{"app": "checkout"},
			CorrelationAnchors:   []string{"kube-obj:demo-cluster:core-v1-configmaps:payments:checkout-config:aa06"},
		}, EncodeKubernetesLiveConfigMapMetadata, DecodeKubernetesLiveConfigMapMetadata)
	})

	t.Run(FactKindKubernetesLiveSecretMetadata, func(t *testing.T) {
		t.Parallel()
		assertCloudflareRoundTrip(t, FactKindKubernetesLiveSecretMetadata, kuberneteslivev1.SecretMetadata{
			ObjectID:              "kube-obj:demo-cluster:core-v1-secrets:payments:checkout-db:aa07",
			ClusterID:             klStr("demo-cluster"),
			Namespace:             klStr("payments"),
			Name:                  klStr("checkout-db"),
			UID:                   klStr("secret-uid-1"),
			GroupVersionResource:  klStr("core/v1/secrets"),
			ObservationSource:     kuberneteslivev1.SecretObservationSourceLiveMetadata,
			SecretType:            klStr("Opaque"),
			DataKeys:              []string{"username", "password"},
			ReferencedByObjectIDs: []string{"kube-obj:demo-cluster:core-v1-pods:payments:checkout-7d9:1a2b3c4d"},
			Immutable:             klBool(false),
			Labels:                map[string]string{"app": "checkout"},
			CorrelationAnchors:    []string{"kube-obj:demo-cluster:core-v1-secrets:payments:checkout-db:aa07"},
		}, EncodeKubernetesLiveSecretMetadata, DecodeKubernetesLiveSecretMetadata)
	})

	t.Run(FactKindKubernetesLiveSecretMetadata+"/inferred_ref", func(t *testing.T) {
		t.Parallel()
		assertCloudflareRoundTrip(t, FactKindKubernetesLiveSecretMetadata, kuberneteslivev1.SecretMetadata{
			ObjectID:              "kube-obj:demo-cluster:core-v1-secrets:payments:checkout-db:aa07",
			ObservationSource:     kuberneteslivev1.SecretObservationSourceInferredRef,
			ReferencedByObjectIDs: []string{"kube-obj:demo-cluster:core-v1-pods:payments:checkout-7d9:1a2b3c4d"},
		}, EncodeKubernetesLiveSecretMetadata, DecodeKubernetesLiveSecretMetadata)
	})
}

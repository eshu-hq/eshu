// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"testing"

	kuberneteslivev1 "github.com/eshu-hq/eshu/sdk/go/factschema/kuberneteslive/v1"
)

// TestDecodeKubernetesLiveControllers_AllFieldsRoundTrip proves every field of
// the eshu-sdk#108 policy, autoscaling, disruption, external-secret, Gateway
// API route, and GitOps application kinds survives Encode -> Decode in memory
// and after a JSON (JSONB-shaped) round trip.
func TestDecodeKubernetesLiveControllers_AllFieldsRoundTrip(t *testing.T) {
	t.Parallel()

	t.Run(FactKindKubernetesLiveNetworkPolicy, func(t *testing.T) {
		t.Parallel()
		assertCloudflareRoundTrip(t, FactKindKubernetesLiveNetworkPolicy, kuberneteslivev1.NetworkPolicy{
			ObjectID:             "kube-obj:demo-cluster:networking-v1-networkpolicies:payments:deny-all:bb01",
			ClusterID:            klStr("demo-cluster"),
			Namespace:            klStr("payments"),
			Name:                 klStr("deny-all"),
			UID:                  klStr("np-uid-1"),
			GroupVersionResource: klStr("networking.k8s.io/v1/networkpolicies"),
			PodSelector:          map[string]string{"app": "checkout"},
			PolicyTypes:          []string{"Ingress", "Egress"},
			IngressRuleCount:     klI32(2),
			EgressRuleCount:      klI32(0),
			Labels:               map[string]string{"team": "payments"},
			CorrelationAnchors:   []string{"kube-obj:demo-cluster:networking-v1-networkpolicies:payments:deny-all:bb01"},
		}, EncodeKubernetesLiveNetworkPolicy, DecodeKubernetesLiveNetworkPolicy)
	})

	t.Run(FactKindKubernetesLiveHPA, func(t *testing.T) {
		t.Parallel()
		assertCloudflareRoundTrip(t, FactKindKubernetesLiveHPA, kuberneteslivev1.HPA{
			ObjectID:              "kube-obj:demo-cluster:autoscaling-v2-horizontalpodautoscalers:payments:checkout:bb02",
			ClusterID:             klStr("demo-cluster"),
			Namespace:             klStr("payments"),
			Name:                  klStr("checkout"),
			UID:                   klStr("hpa-uid-1"),
			GroupVersionResource:  klStr("autoscaling/v2/horizontalpodautoscalers"),
			ScaleTargetKind:       klStr("Deployment"),
			ScaleTargetName:       klStr("checkout"),
			ScaleTargetAPIVersion: klStr("apps/v1"),
			MinReplicas:           klI32(2),
			MaxReplicas:           klI32(10),
			CurrentReplicas:       klI32(3),
			DesiredReplicas:       klI32(4),
			Labels:                map[string]string{"app": "checkout"},
			CorrelationAnchors:    []string{"kube-obj:demo-cluster:autoscaling-v2-horizontalpodautoscalers:payments:checkout:bb02"},
		}, EncodeKubernetesLiveHPA, DecodeKubernetesLiveHPA)
	})

	t.Run(FactKindKubernetesLivePDB, func(t *testing.T) {
		t.Parallel()
		assertCloudflareRoundTrip(t, FactKindKubernetesLivePDB, kuberneteslivev1.PDB{
			ObjectID:             "kube-obj:demo-cluster:policy-v1-poddisruptionbudgets:payments:checkout:bb03",
			ClusterID:            klStr("demo-cluster"),
			Namespace:            klStr("payments"),
			Name:                 klStr("checkout"),
			UID:                  klStr("pdb-uid-1"),
			GroupVersionResource: klStr("policy/v1/poddisruptionbudgets"),
			Selector:             map[string]string{"app": "checkout"},
			MinAvailable:         klStr("50%"),
			MaxUnavailable:       klStr("1"),
			CurrentHealthy:       klI32(3),
			DesiredHealthy:       klI32(2),
			DisruptionsAllowed:   klI32(1),
			ExpectedPods:         klI32(3),
			Labels:               map[string]string{"app": "checkout"},
			CorrelationAnchors:   []string{"kube-obj:demo-cluster:policy-v1-poddisruptionbudgets:payments:checkout:bb03"},
		}, EncodeKubernetesLivePDB, DecodeKubernetesLivePDB)
	})

	t.Run(FactKindKubernetesLiveExternalSecret, func(t *testing.T) {
		t.Parallel()
		assertCloudflareRoundTrip(t, FactKindKubernetesLiveExternalSecret, kuberneteslivev1.ExternalSecret{
			ObjectID:             "kube-obj:demo-cluster:external-secrets.io-v1beta1-externalsecrets:payments:checkout-db:bb04",
			ClusterID:            klStr("demo-cluster"),
			Namespace:            klStr("payments"),
			Name:                 klStr("checkout-db"),
			UID:                  klStr("es-uid-1"),
			GroupVersionResource: klStr("external-secrets.io/v1beta1/externalsecrets"),
			SourceKind:           klStr(kuberneteslivev1.ExternalSecretSourceKindExternalSecret),
			TargetSecretName:     klStr("checkout-db"),
			StoreName:            klStr("aws-secrets-manager"),
			StoreKind:            klStr("ClusterSecretStore"),
			Provider:             klStr("aws"),
			RemoteRefs: []kuberneteslivev1.ExternalSecretRemoteRef{{
				RemoteKey: klStr("prod/checkout/db"), Property: klStr("username"),
				SecretKey: klStr("username"), Version: klStr("AWSCURRENT"),
			}},
			RefreshInterval:    klStr("1h"),
			SyncStatus:         klStr("SecretSynced"),
			Labels:             map[string]string{"app": "checkout"},
			CorrelationAnchors: []string{"prod/checkout/db"},
		}, EncodeKubernetesLiveExternalSecret, DecodeKubernetesLiveExternalSecret)
	})

	t.Run(FactKindKubernetesLiveGatewayRoute, func(t *testing.T) {
		t.Parallel()
		assertCloudflareRoundTrip(t, FactKindKubernetesLiveGatewayRoute, kuberneteslivev1.GatewayRoute{
			ObjectID:              "kube-obj:demo-cluster:gateway.networking.k8s.io-v1-httproutes:payments:checkout:bb05",
			ClusterID:             klStr("demo-cluster"),
			Namespace:             klStr("payments"),
			Name:                  klStr("checkout"),
			UID:                   klStr("route-uid-1"),
			GroupVersionResource:  klStr("gateway.networking.k8s.io/v1/httproutes"),
			RouteKind:             klStr("HTTPRoute"),
			GatewayClassName:      klStr("amazon-vpc-lattice"),
			Hostnames:             []string{"checkout.example.com"},
			LoadBalancerIngresses: []string{"checkout.lattice.example"},
			ParentRefs: []kuberneteslivev1.GatewayParentRef{{
				Group: klStr("gateway.networking.k8s.io"), Kind: klStr("Gateway"),
				Namespace: klStr("infra"), Name: klStr("public"), SectionName: klStr("https"),
			}},
			BackendRefs: []kuberneteslivev1.GatewayBackendRef{{
				Group: klStr(""), Kind: klStr("Service"), Namespace: klStr("payments"),
				Name: klStr("checkout"), Port: klI32(80), Weight: klI32(100),
			}},
			Paths:              []string{"/checkout"},
			TLSSecretNames:     []string{"public-tls"},
			Labels:             map[string]string{"app": "checkout"},
			CorrelationAnchors: []string{"checkout.example.com"},
		}, EncodeKubernetesLiveGatewayRoute, DecodeKubernetesLiveGatewayRoute)
	})

	t.Run(FactKindKubernetesLiveGitOpsApplication, func(t *testing.T) {
		t.Parallel()
		assertCloudflareRoundTrip(t, FactKindKubernetesLiveGitOpsApplication, kuberneteslivev1.GitOpsApplication{
			ObjectID:             "kube-obj:demo-cluster:argoproj.io-v1alpha1-applications:argocd:checkout:bb06",
			ClusterID:            klStr("demo-cluster"),
			Namespace:            klStr("argocd"),
			Name:                 klStr("checkout"),
			UID:                  klStr("app-uid-1"),
			GroupVersionResource: klStr("argoproj.io/v1alpha1/applications"),
			ControllerKind:       klStr("argocd"),
			RepoURL:              klStr("https://github.com/example/deploy.git"),
			Path:                 klStr("apps/checkout"),
			Chart:                klStr("checkout"),
			TargetRevision:       klStr("main"),
			SyncedRevision:       klStr("0123456789abcdef0123456789abcdef01234567"),
			SyncStatus:           klStr("Synced"),
			HealthStatus:         klStr("Healthy"),
			DestinationServer:    klStr("https://kubernetes.default.svc"),
			DestinationNamespace: klStr("payments"),
			TrackingID:           klStr("checkout:apps/Deployment:payments/checkout"),
			Project:              klStr("default"),
			Labels:               map[string]string{"team": "payments"},
			CorrelationAnchors:   []string{"checkout:apps/Deployment:payments/checkout"},
		}, EncodeKubernetesLiveGitOpsApplication, DecodeKubernetesLiveGitOpsApplication)
	})
}

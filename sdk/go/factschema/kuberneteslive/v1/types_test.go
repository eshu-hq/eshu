// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestKubernetesLiveV1StructsJSONRoundTripAndNoDataValueTags(t *testing.T) {
	t.Parallel()

	strPtr := func(s string) *string { return &s }
	boolPtr := func(b bool) *bool { return &b }
	i32Ptr := func(v int32) *int32 { return &v }
	i64Ptr := func(v int64) *int64 { return &v }

	cases := []struct {
		name string
		val  any
	}{
		{
			name: "PodTemplate",
			val: PodTemplate{
				ObjectID:      "kube-obj:c:apps-v1-deployments:prod:api:1",
				NodeName:      strPtr("node-worker-02.example.invalid"),
				SecretRefs:    []string{"db-creds"},
				ConfigMapRefs: []string{"app-config"},
				PVCRefs:       []string{"data-vol"},
				SecurityContext: &PodSecurityContextSummary{
					RunAsNonRoot: boolPtr(true),
					RunAsUser:    i64Ptr(1000),
				},
				RestartCount: i32Ptr(2),
				Conditions:   []ObjectConditionSummary{{Type: strPtr("Ready"), Status: strPtr("True")}},
			},
		},
		{
			name: "Service",
			val: Service{
				ObjectID:              "kube-obj:c:core-v1-services:prod:api:1",
				Type:                  strPtr("LoadBalancer"),
				LoadBalancerIngresses: []string{"api.elb.us-east-1.amazonaws.com"},
				Ports:                 []ServicePort{{Name: strPtr("http"), Port: i32Ptr(80), TargetPort: strPtr("8080")}},
			},
		},
		{
			name: "Ingress",
			val: Ingress{
				ObjectID:       "kube-obj:c:networking.k8s.io-v1-ingresses:prod:api:1",
				Hostnames:      []string{"api.example.com"},
				TLSSecretNames: []string{"api-tls"},
				Paths:          []IngressPath{{Host: strPtr("api.example.com"), Path: strPtr("/"), BackendService: strPtr("api")}},
			},
		},
		{
			name: "Node",
			val: Node{
				ObjectID:   "kube-obj:c:core-v1-nodes::node-1:1",
				ProviderID: strPtr("aws:///us-east-1a/i-0123456789abcdef0"),
				Ready:      boolPtr(true),
			},
		},
		{
			name: "PersistentVolumeClaim",
			val: PersistentVolumeClaim{
				ObjectID:   "kube-obj:c:core-v1-persistentvolumeclaims:prod:data:1",
				VolumeName: strPtr("pv-1"),
			},
		},
		{
			name: "PersistentVolume",
			val: PersistentVolume{
				ObjectID:        "kube-obj:c:core-v1-persistentvolumes::pv-1:1",
				CSIVolumeHandle: strPtr("vol-0123456789abcdef0"),
			},
		},
		{
			name: "ConfigMapMetadata",
			val: ConfigMapMetadata{
				ObjectID: "kube-obj:c:core-v1-configmaps:prod:cfg:1",
				DataKeys: []string{"APP_ENV"},
			},
		},
		{
			name: "SecretMetadata",
			val: SecretMetadata{
				ObjectID:          "kube-obj:c:core-v1-secrets:prod:db:1",
				ObservationSource: SecretObservationSourceInferredRef,
				SecretType:        strPtr("Opaque"),
			},
		},
		{
			name: "NetworkPolicy",
			val: NetworkPolicy{
				ObjectID:         "kube-obj:c:networking.k8s.io-v1-networkpolicies:prod:deny:1",
				PolicyTypes:      []string{"Ingress"},
				IngressRuleCount: i32Ptr(1),
			},
		},
		{
			name: "HPA",
			val: HPA{
				ObjectID:        "kube-obj:c:autoscaling-v2-horizontalpodautoscalers:prod:api:1",
				ScaleTargetKind: strPtr("Deployment"),
				MaxReplicas:     i32Ptr(10),
			},
		},
		{
			name: "PDB",
			val: PDB{
				ObjectID:     "kube-obj:c:policy-v1-poddisruptionbudgets:prod:api:1",
				MinAvailable: strPtr("50%"),
			},
		},
		{
			name: "ExternalSecret",
			val: ExternalSecret{
				ObjectID:         "kube-obj:c:external-secrets.io-v1-externalsecrets:prod:db:1",
				TargetSecretName: strPtr("db-creds"),
				RemoteRefs:       []ExternalSecretRemoteRef{{RemoteKey: strPtr("prod/db"), SecretKey: strPtr("username")}},
			},
		},
		{
			name: "GatewayRoute",
			val: GatewayRoute{
				ObjectID:  "kube-obj:c:gateway.networking.k8s.io-v1-httproutes:prod:api:1",
				RouteKind: strPtr("HTTPRoute"),
				Hostnames: []string{"api.example.com"},
			},
		},
		{
			name: "GitOpsApplication",
			val: GitOpsApplication{
				ObjectID:       "kube-obj:c:argoproj.io-v1alpha1-applications:argocd:api:1",
				RepoURL:        strPtr("https://github.com/eshu-hq/api"),
				SyncedRevision: strPtr("abc1234"),
			},
		},
		{
			name: "PlatformResource",
			val: PlatformResource{
				ObjectID:             "kube-obj:c:argoproj.io-v1alpha1-appprojects:argocd:payments:1",
				ClusterID:            strPtr("c"),
				GroupVersionResource: "argoproj.io/v1alpha1/appprojects",
				Family:               PlatformResourceFamilyArgoCD,
				Kind:                 "AppProject",
				Name:                 strPtr("payments"),
				Namespace:            strPtr("argocd"),
				Conditions:           []ObjectConditionSummary{{Type: strPtr("Ready"), Status: strPtr("True"), Reason: strPtr("Synced")}},
				ArgoCD: &PlatformResourceArgoCDSummary{
					Description:                   strPtr("Payments project"),
					SourceRepos:                   []string{"https://github.com/eshu-hq/deploy.git"},
					DestinationCount:              i32Ptr(2),
					RoleCount:                     i32Ptr(1),
					ClusterResourceWhitelistCount: i32Ptr(0),
				},
			},
		},
	}

	forbiddenExact := map[string]struct{}{
		"data":        {},
		"binary_data": {},
		"string_data": {},
		"secret_data": {},
		"value":       {},
		"values":      {},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			raw, err := json.Marshal(tc.val)
			if err != nil {
				t.Fatalf("json.Marshal(%s) error = %v", tc.name, err)
			}
			ptr := reflect.New(reflect.TypeOf(tc.val))
			if err := json.Unmarshal(raw, ptr.Interface()); err != nil {
				t.Fatalf("json.Unmarshal(%s) error = %v", tc.name, err)
			}
			if !reflect.DeepEqual(ptr.Elem().Interface(), tc.val) {
				t.Fatalf("round-trip mismatch:\ngot:  %#v\nwant: %#v", ptr.Elem().Interface(), tc.val)
			}

			typ := reflect.TypeOf(tc.val)
			for i := 0; i < typ.NumField(); i++ {
				tagName := strings.ToLower(strings.Split(typ.Field(i).Tag.Get("json"), ",")[0])
				if _, bad := forbiddenExact[tagName]; bad {
					t.Fatalf("struct %s field %s has forbidden data-value json tag %q", tc.name, typ.Field(i).Name, tagName)
				}
			}
		})
	}
}

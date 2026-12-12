// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schemagen

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestKubernetesLiveSchemaGeneratorsProduceValidOpenSchemas(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		wantID   string
		generate func() ([]byte, error)
	}{
		{"kubernetes_live.pod_template", KubernetesLivePodTemplateSchemaID, KubernetesLivePodTemplateSchema},
		{"kubernetes_live.service", KubernetesLiveServiceSchemaID, KubernetesLiveServiceSchema},
		{"kubernetes_live.ingress", KubernetesLiveIngressSchemaID, KubernetesLiveIngressSchema},
		{"kubernetes_live.node", KubernetesLiveNodeSchemaID, KubernetesLiveNodeSchema},
		{"kubernetes_live.persistent_volume_claim", KubernetesLivePersistentVolumeClaimSchemaID, KubernetesLivePersistentVolumeClaimSchema},
		{"kubernetes_live.persistent_volume", KubernetesLivePersistentVolumeSchemaID, KubernetesLivePersistentVolumeSchema},
		{"kubernetes_live.config_map_metadata", KubernetesLiveConfigMapMetadataSchemaID, KubernetesLiveConfigMapMetadataSchema},
		{"kubernetes_live.secret_metadata", KubernetesLiveSecretMetadataSchemaID, KubernetesLiveSecretMetadataSchema},
		{"kubernetes_live.network_policy", KubernetesLiveNetworkPolicySchemaID, KubernetesLiveNetworkPolicySchema},
		{"kubernetes_live.hpa", KubernetesLiveHPASchemaID, KubernetesLiveHPASchema},
		{"kubernetes_live.pdb", KubernetesLivePDBSchemaID, KubernetesLivePDBSchema},
		{"kubernetes_live.external_secret", KubernetesLiveExternalSecretSchemaID, KubernetesLiveExternalSecretSchema},
		{"kubernetes_live.gateway_route", KubernetesLiveGatewayRouteSchemaID, KubernetesLiveGatewayRouteSchema},
		{"kubernetes_live.gitops_application", KubernetesLiveGitOpsApplicationSchemaID, KubernetesLiveGitOpsApplicationSchema},
		{"kubernetes_live.platform_resource", KubernetesLivePlatformResourceSchemaID, KubernetesLivePlatformResourceSchema},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			data, err := tc.generate()
			if err != nil {
				t.Fatalf("%s schema generate error = %v", tc.name, err)
			}
			var doc map[string]any
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatalf("%s invalid JSON: %v", tc.name, err)
			}
			if gotID, _ := doc["$id"].(string); gotID != tc.wantID {
				t.Fatalf("$id = %q, want %q", gotID, tc.wantID)
			}
			if addProps, ok := doc["additionalProperties"].(bool); !ok || !addProps {
				t.Fatalf("additionalProperties = %v, want true", doc["additionalProperties"])
			}
			if !strings.Contains(string(data), `"object_id"`) {
				t.Fatalf("%s schema missing object_id property", tc.name)
			}
		})
	}
}

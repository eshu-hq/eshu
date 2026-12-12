// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schemagen

import (
	kuberneteslivev1 "github.com/eshu-hq/eshu/sdk/go/factschema/kuberneteslive/v1"
)

// KubernetesLivePodTemplateSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "kubernetes_live.pod_template" payload.
const KubernetesLivePodTemplateSchemaID = schemaBaseID + "kuberneteslive/v1/pod_template.schema.json"

// KubernetesLivePodTemplateSchema returns the JSON Schema bytes for
// kuberneteslivev1.PodTemplate.
func KubernetesLivePodTemplateSchema() ([]byte, error) {
	return reflectSchema(KubernetesLivePodTemplateSchemaID, "Eshu kubernetes_live.pod_template Payload (schema version 1)", &kuberneteslivev1.PodTemplate{})
}

// KubernetesLiveRelationshipSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "kubernetes_live.relationship" payload.
const KubernetesLiveRelationshipSchemaID = schemaBaseID + "kuberneteslive/v1/relationship.schema.json"

// KubernetesLiveRelationshipSchema returns the JSON Schema bytes for
// kuberneteslivev1.Relationship.
func KubernetesLiveRelationshipSchema() ([]byte, error) {
	return reflectSchema(KubernetesLiveRelationshipSchemaID, "Eshu kubernetes_live.relationship Payload (schema version 1)", &kuberneteslivev1.Relationship{})
}

// KubernetesLiveWarningSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "kubernetes_live.warning" payload.
const KubernetesLiveWarningSchemaID = schemaBaseID + "kuberneteslive/v1/warning.schema.json"

// KubernetesLiveWarningSchema returns the JSON Schema bytes for
// kuberneteslivev1.Warning.
func KubernetesLiveWarningSchema() ([]byte, error) {
	return reflectSchema(KubernetesLiveWarningSchemaID, "Eshu kubernetes_live.warning Payload (schema version 1)", &kuberneteslivev1.Warning{})
}

// KubernetesLiveNamespaceSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "kubernetes_live.namespace" payload.
const KubernetesLiveNamespaceSchemaID = schemaBaseID + "kuberneteslive/v1/namespace.schema.json"

// KubernetesLiveNamespaceSchema returns the JSON Schema bytes for
// kuberneteslivev1.Namespace.
func KubernetesLiveNamespaceSchema() ([]byte, error) {
	return reflectSchema(KubernetesLiveNamespaceSchemaID, "Eshu kubernetes_live.namespace Payload (schema version 1)", &kuberneteslivev1.Namespace{})
}

// KubernetesLiveServiceSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "kubernetes_live.service" payload.
const KubernetesLiveServiceSchemaID = schemaBaseID + "kuberneteslive/v1/service.schema.json"

// KubernetesLiveServiceSchema returns the JSON Schema bytes for
// kuberneteslivev1.Service.
func KubernetesLiveServiceSchema() ([]byte, error) {
	return reflectSchema(KubernetesLiveServiceSchemaID, "Eshu kubernetes_live.service Payload (schema version 1)", &kuberneteslivev1.Service{})
}

// KubernetesLiveIngressSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "kubernetes_live.ingress" payload.
const KubernetesLiveIngressSchemaID = schemaBaseID + "kuberneteslive/v1/ingress.schema.json"

// KubernetesLiveIngressSchema returns the JSON Schema bytes for
// kuberneteslivev1.Ingress.
func KubernetesLiveIngressSchema() ([]byte, error) {
	return reflectSchema(KubernetesLiveIngressSchemaID, "Eshu kubernetes_live.ingress Payload (schema version 1)", &kuberneteslivev1.Ingress{})
}

// KubernetesLiveNodeSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "kubernetes_live.node" payload.
const KubernetesLiveNodeSchemaID = schemaBaseID + "kuberneteslive/v1/node.schema.json"

// KubernetesLiveNodeSchema returns the JSON Schema bytes for
// kuberneteslivev1.Node.
func KubernetesLiveNodeSchema() ([]byte, error) {
	return reflectSchema(KubernetesLiveNodeSchemaID, "Eshu kubernetes_live.node Payload (schema version 1)", &kuberneteslivev1.Node{})
}

// KubernetesLivePersistentVolumeClaimSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "kubernetes_live.persistent_volume_claim" payload.
const KubernetesLivePersistentVolumeClaimSchemaID = schemaBaseID + "kuberneteslive/v1/persistent_volume_claim.schema.json"

// KubernetesLivePersistentVolumeClaimSchema returns the JSON Schema bytes for
// kuberneteslivev1.PersistentVolumeClaim.
func KubernetesLivePersistentVolumeClaimSchema() ([]byte, error) {
	return reflectSchema(KubernetesLivePersistentVolumeClaimSchemaID, "Eshu kubernetes_live.persistent_volume_claim Payload (schema version 1)", &kuberneteslivev1.PersistentVolumeClaim{})
}

// KubernetesLivePersistentVolumeSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "kubernetes_live.persistent_volume" payload.
const KubernetesLivePersistentVolumeSchemaID = schemaBaseID + "kuberneteslive/v1/persistent_volume.schema.json"

// KubernetesLivePersistentVolumeSchema returns the JSON Schema bytes for
// kuberneteslivev1.PersistentVolume.
func KubernetesLivePersistentVolumeSchema() ([]byte, error) {
	return reflectSchema(KubernetesLivePersistentVolumeSchemaID, "Eshu kubernetes_live.persistent_volume Payload (schema version 1)", &kuberneteslivev1.PersistentVolume{})
}

// KubernetesLiveConfigMapMetadataSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "kubernetes_live.config_map_metadata" payload.
const KubernetesLiveConfigMapMetadataSchemaID = schemaBaseID + "kuberneteslive/v1/config_map_metadata.schema.json"

// KubernetesLiveConfigMapMetadataSchema returns the JSON Schema bytes for
// kuberneteslivev1.ConfigMapMetadata.
func KubernetesLiveConfigMapMetadataSchema() ([]byte, error) {
	return reflectSchema(KubernetesLiveConfigMapMetadataSchemaID, "Eshu kubernetes_live.config_map_metadata Payload (schema version 1)", &kuberneteslivev1.ConfigMapMetadata{})
}

// KubernetesLiveSecretMetadataSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "kubernetes_live.secret_metadata" payload.
const KubernetesLiveSecretMetadataSchemaID = schemaBaseID + "kuberneteslive/v1/secret_metadata.schema.json"

// KubernetesLiveSecretMetadataSchema returns the JSON Schema bytes for
// kuberneteslivev1.SecretMetadata.
// The schema constrains observation_source with a closed JSON Schema enum
// (inferred_ref, live_metadata): the field tells a reader whether the
// metadata fields were observed at all, so an unknown value is a producer
// bug, not a forward-compatible extension.
func KubernetesLiveSecretMetadataSchema() ([]byte, error) {
	return reflectSchema(KubernetesLiveSecretMetadataSchemaID, "Eshu kubernetes_live.secret_metadata Payload (schema version 1)", &kuberneteslivev1.SecretMetadata{})
}

// KubernetesLiveNetworkPolicySchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "kubernetes_live.network_policy" payload.
const KubernetesLiveNetworkPolicySchemaID = schemaBaseID + "kuberneteslive/v1/network_policy.schema.json"

// KubernetesLiveNetworkPolicySchema returns the JSON Schema bytes for
// kuberneteslivev1.NetworkPolicy.
func KubernetesLiveNetworkPolicySchema() ([]byte, error) {
	return reflectSchema(KubernetesLiveNetworkPolicySchemaID, "Eshu kubernetes_live.network_policy Payload (schema version 1)", &kuberneteslivev1.NetworkPolicy{})
}

// KubernetesLiveHPASchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "kubernetes_live.hpa" payload.
const KubernetesLiveHPASchemaID = schemaBaseID + "kuberneteslive/v1/hpa.schema.json"

// KubernetesLiveHPASchema returns the JSON Schema bytes for
// kuberneteslivev1.HPA.
func KubernetesLiveHPASchema() ([]byte, error) {
	return reflectSchema(KubernetesLiveHPASchemaID, "Eshu kubernetes_live.hpa Payload (schema version 1)", &kuberneteslivev1.HPA{})
}

// KubernetesLivePDBSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "kubernetes_live.pdb" payload.
const KubernetesLivePDBSchemaID = schemaBaseID + "kuberneteslive/v1/pdb.schema.json"

// KubernetesLivePDBSchema returns the JSON Schema bytes for
// kuberneteslivev1.PDB.
func KubernetesLivePDBSchema() ([]byte, error) {
	return reflectSchema(KubernetesLivePDBSchemaID, "Eshu kubernetes_live.pdb Payload (schema version 1)", &kuberneteslivev1.PDB{})
}

// KubernetesLiveExternalSecretSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "kubernetes_live.external_secret" payload.
const KubernetesLiveExternalSecretSchemaID = schemaBaseID + "kuberneteslive/v1/external_secret.schema.json"

// KubernetesLiveExternalSecretSchema returns the JSON Schema bytes for
// kuberneteslivev1.ExternalSecret.
func KubernetesLiveExternalSecretSchema() ([]byte, error) {
	return reflectSchema(KubernetesLiveExternalSecretSchemaID, "Eshu kubernetes_live.external_secret Payload (schema version 1)", &kuberneteslivev1.ExternalSecret{})
}

// KubernetesLiveGatewayRouteSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "kubernetes_live.gateway_route" payload.
const KubernetesLiveGatewayRouteSchemaID = schemaBaseID + "kuberneteslive/v1/gateway_route.schema.json"

// KubernetesLiveGatewayRouteSchema returns the JSON Schema bytes for
// kuberneteslivev1.GatewayRoute.
func KubernetesLiveGatewayRouteSchema() ([]byte, error) {
	return reflectSchema(KubernetesLiveGatewayRouteSchemaID, "Eshu kubernetes_live.gateway_route Payload (schema version 1)", &kuberneteslivev1.GatewayRoute{})
}

// KubernetesLiveGitOpsApplicationSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "kubernetes_live.gitops_application" payload.
const KubernetesLiveGitOpsApplicationSchemaID = schemaBaseID + "kuberneteslive/v1/gitops_application.schema.json"

// KubernetesLiveGitOpsApplicationSchema returns the JSON Schema bytes for
// kuberneteslivev1.GitOpsApplication.
func KubernetesLiveGitOpsApplicationSchema() ([]byte, error) {
	return reflectSchema(KubernetesLiveGitOpsApplicationSchemaID, "Eshu kubernetes_live.gitops_application Payload (schema version 1)", &kuberneteslivev1.GitOpsApplication{})
}

// KubernetesLivePlatformResourceSchemaID is the checked-in JSON Schema $id for
// the schema-version-1 "kubernetes_live.platform_resource" payload.
const KubernetesLivePlatformResourceSchemaID = schemaBaseID + "kuberneteslive/v1/platform_resource.schema.json"

// KubernetesLivePlatformResourceSchema returns the JSON Schema bytes for
// kuberneteslivev1.PlatformResource.
func KubernetesLivePlatformResourceSchema() ([]byte, error) {
	return reflectSchema(KubernetesLivePlatformResourceSchemaID, "Eshu kubernetes_live.platform_resource Payload (schema version 1)", &kuberneteslivev1.PlatformResource{})
}

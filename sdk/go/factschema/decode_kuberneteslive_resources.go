// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	kuberneteslivev1 "github.com/eshu-hq/eshu/sdk/go/factschema/kuberneteslive/v1"
)

// DecodeKubernetesLiveService decodes env.Payload into the latest
// kuberneteslivev1.Service struct for the "kubernetes_live.service" fact kind,
// dispatching on env.SchemaVersion major per Contract System v1 §3.2. Callers
// receive either the decoded struct or a classified *DecodeError; they must
// never substitute a zero-value struct on error.
func DecodeKubernetesLiveService(env Envelope) (kuberneteslivev1.Service, error) {
	return decodeLatestMajor[kuberneteslivev1.Service](FactKindKubernetesLiveService, env)
}

// EncodeKubernetesLiveService marshals a kuberneteslivev1.Service into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeKubernetesLiveService for schema-version-1 payloads.
func EncodeKubernetesLiveService(service kuberneteslivev1.Service) (map[string]any, error) {
	return encodeDirectPayload(service)
}

// DecodeKubernetesLiveIngress decodes env.Payload into the latest
// kuberneteslivev1.Ingress struct for the "kubernetes_live.ingress" fact kind,
// dispatching on env.SchemaVersion major per Contract System v1 §3.2. Callers
// receive either the decoded struct or a classified *DecodeError; they must
// never substitute a zero-value struct on error.
func DecodeKubernetesLiveIngress(env Envelope) (kuberneteslivev1.Ingress, error) {
	return decodeLatestMajor[kuberneteslivev1.Ingress](FactKindKubernetesLiveIngress, env)
}

// EncodeKubernetesLiveIngress marshals a kuberneteslivev1.Ingress into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeKubernetesLiveIngress for schema-version-1 payloads.
func EncodeKubernetesLiveIngress(ingress kuberneteslivev1.Ingress) (map[string]any, error) {
	return encodeDirectPayload(ingress)
}

// DecodeKubernetesLiveNode decodes env.Payload into the latest
// kuberneteslivev1.Node struct for the "kubernetes_live.node" fact kind,
// dispatching on env.SchemaVersion major per Contract System v1 §3.2. Callers
// receive either the decoded struct or a classified *DecodeError; they must
// never substitute a zero-value struct on error.
func DecodeKubernetesLiveNode(env Envelope) (kuberneteslivev1.Node, error) {
	return decodeLatestMajor[kuberneteslivev1.Node](FactKindKubernetesLiveNode, env)
}

// EncodeKubernetesLiveNode marshals a kuberneteslivev1.Node into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeKubernetesLiveNode for schema-version-1 payloads.
func EncodeKubernetesLiveNode(node kuberneteslivev1.Node) (map[string]any, error) {
	return encodeDirectPayload(node)
}

// DecodeKubernetesLivePersistentVolumeClaim decodes env.Payload into the latest
// kuberneteslivev1.PersistentVolumeClaim struct for the "kubernetes_live.persistent_volume_claim" fact kind,
// dispatching on env.SchemaVersion major per Contract System v1 §3.2. Callers
// receive either the decoded struct or a classified *DecodeError; they must
// never substitute a zero-value struct on error.
func DecodeKubernetesLivePersistentVolumeClaim(env Envelope) (kuberneteslivev1.PersistentVolumeClaim, error) {
	return decodeLatestMajor[kuberneteslivev1.PersistentVolumeClaim](FactKindKubernetesLivePersistentVolumeClaim, env)
}

// EncodeKubernetesLivePersistentVolumeClaim marshals a kuberneteslivev1.PersistentVolumeClaim into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeKubernetesLivePersistentVolumeClaim for schema-version-1 payloads.
func EncodeKubernetesLivePersistentVolumeClaim(claim kuberneteslivev1.PersistentVolumeClaim) (map[string]any, error) {
	return encodeDirectPayload(claim)
}

// DecodeKubernetesLivePersistentVolume decodes env.Payload into the latest
// kuberneteslivev1.PersistentVolume struct for the "kubernetes_live.persistent_volume" fact kind,
// dispatching on env.SchemaVersion major per Contract System v1 §3.2. Callers
// receive either the decoded struct or a classified *DecodeError; they must
// never substitute a zero-value struct on error.
func DecodeKubernetesLivePersistentVolume(env Envelope) (kuberneteslivev1.PersistentVolume, error) {
	return decodeLatestMajor[kuberneteslivev1.PersistentVolume](FactKindKubernetesLivePersistentVolume, env)
}

// EncodeKubernetesLivePersistentVolume marshals a kuberneteslivev1.PersistentVolume into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeKubernetesLivePersistentVolume for schema-version-1 payloads.
func EncodeKubernetesLivePersistentVolume(volume kuberneteslivev1.PersistentVolume) (map[string]any, error) {
	return encodeDirectPayload(volume)
}

// DecodeKubernetesLiveConfigMapMetadata decodes env.Payload into the latest
// kuberneteslivev1.ConfigMapMetadata struct for the "kubernetes_live.config_map_metadata" fact kind,
// dispatching on env.SchemaVersion major per Contract System v1 §3.2. Callers
// receive either the decoded struct or a classified *DecodeError; they must
// never substitute a zero-value struct on error.
func DecodeKubernetesLiveConfigMapMetadata(env Envelope) (kuberneteslivev1.ConfigMapMetadata, error) {
	return decodeLatestMajor[kuberneteslivev1.ConfigMapMetadata](FactKindKubernetesLiveConfigMapMetadata, env)
}

// EncodeKubernetesLiveConfigMapMetadata marshals a kuberneteslivev1.ConfigMapMetadata into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeKubernetesLiveConfigMapMetadata for schema-version-1 payloads.
func EncodeKubernetesLiveConfigMapMetadata(configMap kuberneteslivev1.ConfigMapMetadata) (map[string]any, error) {
	return encodeDirectPayload(configMap)
}

// DecodeKubernetesLiveSecretMetadata decodes env.Payload into the latest
// kuberneteslivev1.SecretMetadata struct for the "kubernetes_live.secret_metadata" fact kind,
// dispatching on env.SchemaVersion major per Contract System v1 §3.2. Callers
// receive either the decoded struct or a classified *DecodeError; they must
// never substitute a zero-value struct on error.
func DecodeKubernetesLiveSecretMetadata(env Envelope) (kuberneteslivev1.SecretMetadata, error) {
	return decodeLatestMajor[kuberneteslivev1.SecretMetadata](FactKindKubernetesLiveSecretMetadata, env)
}

// EncodeKubernetesLiveSecretMetadata marshals a kuberneteslivev1.SecretMetadata into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeKubernetesLiveSecretMetadata for schema-version-1 payloads.
func EncodeKubernetesLiveSecretMetadata(secret kuberneteslivev1.SecretMetadata) (map[string]any, error) {
	return encodeDirectPayload(secret)
}

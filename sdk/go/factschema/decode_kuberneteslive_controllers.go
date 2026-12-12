// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	kuberneteslivev1 "github.com/eshu-hq/eshu/sdk/go/factschema/kuberneteslive/v1"
)

// DecodeKubernetesLiveNetworkPolicy decodes env.Payload into the latest
// kuberneteslivev1.NetworkPolicy struct for the "kubernetes_live.network_policy" fact kind,
// dispatching on env.SchemaVersion major per Contract System v1 §3.2. Callers
// receive either the decoded struct or a classified *DecodeError; they must
// never substitute a zero-value struct on error.
func DecodeKubernetesLiveNetworkPolicy(env Envelope) (kuberneteslivev1.NetworkPolicy, error) {
	return decodeLatestMajor[kuberneteslivev1.NetworkPolicy](FactKindKubernetesLiveNetworkPolicy, env)
}

// EncodeKubernetesLiveNetworkPolicy marshals a kuberneteslivev1.NetworkPolicy into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeKubernetesLiveNetworkPolicy for schema-version-1 payloads.
func EncodeKubernetesLiveNetworkPolicy(policy kuberneteslivev1.NetworkPolicy) (map[string]any, error) {
	return encodeDirectPayload(policy)
}

// DecodeKubernetesLiveHPA decodes env.Payload into the latest
// kuberneteslivev1.HPA struct for the "kubernetes_live.hpa" fact kind,
// dispatching on env.SchemaVersion major per Contract System v1 §3.2. Callers
// receive either the decoded struct or a classified *DecodeError; they must
// never substitute a zero-value struct on error.
func DecodeKubernetesLiveHPA(env Envelope) (kuberneteslivev1.HPA, error) {
	return decodeLatestMajor[kuberneteslivev1.HPA](FactKindKubernetesLiveHPA, env)
}

// EncodeKubernetesLiveHPA marshals a kuberneteslivev1.HPA into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeKubernetesLiveHPA for schema-version-1 payloads.
func EncodeKubernetesLiveHPA(hpa kuberneteslivev1.HPA) (map[string]any, error) {
	return encodeDirectPayload(hpa)
}

// DecodeKubernetesLivePDB decodes env.Payload into the latest
// kuberneteslivev1.PDB struct for the "kubernetes_live.pdb" fact kind,
// dispatching on env.SchemaVersion major per Contract System v1 §3.2. Callers
// receive either the decoded struct or a classified *DecodeError; they must
// never substitute a zero-value struct on error.
func DecodeKubernetesLivePDB(env Envelope) (kuberneteslivev1.PDB, error) {
	return decodeLatestMajor[kuberneteslivev1.PDB](FactKindKubernetesLivePDB, env)
}

// EncodeKubernetesLivePDB marshals a kuberneteslivev1.PDB into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeKubernetesLivePDB for schema-version-1 payloads.
func EncodeKubernetesLivePDB(pdb kuberneteslivev1.PDB) (map[string]any, error) {
	return encodeDirectPayload(pdb)
}

// DecodeKubernetesLiveExternalSecret decodes env.Payload into the latest
// kuberneteslivev1.ExternalSecret struct for the "kubernetes_live.external_secret" fact kind,
// dispatching on env.SchemaVersion major per Contract System v1 §3.2. Callers
// receive either the decoded struct or a classified *DecodeError; they must
// never substitute a zero-value struct on error.
func DecodeKubernetesLiveExternalSecret(env Envelope) (kuberneteslivev1.ExternalSecret, error) {
	return decodeLatestMajor[kuberneteslivev1.ExternalSecret](FactKindKubernetesLiveExternalSecret, env)
}

// EncodeKubernetesLiveExternalSecret marshals a kuberneteslivev1.ExternalSecret into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeKubernetesLiveExternalSecret for schema-version-1 payloads.
func EncodeKubernetesLiveExternalSecret(externalSecret kuberneteslivev1.ExternalSecret) (map[string]any, error) {
	return encodeDirectPayload(externalSecret)
}

// DecodeKubernetesLiveGatewayRoute decodes env.Payload into the latest
// kuberneteslivev1.GatewayRoute struct for the "kubernetes_live.gateway_route" fact kind,
// dispatching on env.SchemaVersion major per Contract System v1 §3.2. Callers
// receive either the decoded struct or a classified *DecodeError; they must
// never substitute a zero-value struct on error.
func DecodeKubernetesLiveGatewayRoute(env Envelope) (kuberneteslivev1.GatewayRoute, error) {
	return decodeLatestMajor[kuberneteslivev1.GatewayRoute](FactKindKubernetesLiveGatewayRoute, env)
}

// EncodeKubernetesLiveGatewayRoute marshals a kuberneteslivev1.GatewayRoute into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeKubernetesLiveGatewayRoute for schema-version-1 payloads.
func EncodeKubernetesLiveGatewayRoute(route kuberneteslivev1.GatewayRoute) (map[string]any, error) {
	return encodeDirectPayload(route)
}

// DecodeKubernetesLiveGitOpsApplication decodes env.Payload into the latest
// kuberneteslivev1.GitOpsApplication struct for the "kubernetes_live.gitops_application" fact kind,
// dispatching on env.SchemaVersion major per Contract System v1 §3.2. Callers
// receive either the decoded struct or a classified *DecodeError; they must
// never substitute a zero-value struct on error.
func DecodeKubernetesLiveGitOpsApplication(env Envelope) (kuberneteslivev1.GitOpsApplication, error) {
	return decodeLatestMajor[kuberneteslivev1.GitOpsApplication](FactKindKubernetesLiveGitOpsApplication, env)
}

// EncodeKubernetesLiveGitOpsApplication marshals a kuberneteslivev1.GitOpsApplication into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeKubernetesLiveGitOpsApplication for schema-version-1 payloads.
func EncodeKubernetesLiveGitOpsApplication(application kuberneteslivev1.GitOpsApplication) (map[string]any, error) {
	return encodeDirectPayload(application)
}

// DecodeKubernetesLivePlatformResource decodes env.Payload into the latest
// kuberneteslivev1.PlatformResource struct for the "kubernetes_live.platform_resource"
// fact kind, dispatching on env.SchemaVersion major per Contract System v1 §3.2.
// Callers receive either the decoded struct or a classified *DecodeError; they
// must never substitute a zero-value struct on error.
func DecodeKubernetesLivePlatformResource(env Envelope) (kuberneteslivev1.PlatformResource, error) {
	return decodeLatestMajor[kuberneteslivev1.PlatformResource](FactKindKubernetesLivePlatformResource, env)
}

// EncodeKubernetesLivePlatformResource marshals a kuberneteslivev1.PlatformResource into
// the map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeKubernetesLivePlatformResource for schema-version-1 payloads.
func EncodeKubernetesLivePlatformResource(resource kuberneteslivev1.PlatformResource) (map[string]any, error) {
	return encodeDirectPayload(resource)
}

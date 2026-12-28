// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package objects

import (
	"net/url"
	"strings"

	kuberneteslivev1 "github.com/eshu-hq/eshu-sdk/factschema/kuberneteslive/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

// buildConfigMap keeps data key names only; the collector never emits
// values and none would be read here.
func buildConfigMap(env facts.Envelope) (built, error) {
	cm, err := schemadecode.DecodeKubernetesLiveConfigMapMetadata(env)
	if err != nil {
		return built{}, err
	}
	b := base(env, "ConfigMap", header{
		objectID: cm.ObjectID, cluster: cm.ClusterID, namespace: cm.Namespace, name: cm.Name,
		uid: cm.UID, gvr: cm.GroupVersionResource, labels: cm.Labels,
	})
	s := summary{}
	s.strs("data_keys", cm.DataKeys)
	s.strs("binary_data_keys", cm.BinaryDataKeys)
	s.boolean("immutable", cm.Immutable)
	b.object.MetadataSummary = s.value()
	return b, nil
}

// buildSecret keeps Secret metadata only. The decode seam already
// quarantined any observation_source outside {inferred_ref, live_metadata}.
func buildSecret(env facts.Envelope) (built, error) {
	sec, err := schemadecode.DecodeKubernetesLiveSecretMetadata(env)
	if err != nil {
		return built{}, err
	}
	b := base(env, "Secret", header{
		objectID: sec.ObjectID, cluster: sec.ClusterID, namespace: sec.Namespace, name: sec.Name,
		uid: sec.UID, gvr: sec.GroupVersionResource, labels: sec.Labels,
	})
	b.object.ObservationSource = sec.ObservationSource
	s := summary{}
	s.str("secret_type", sec.SecretType)
	s.strs("data_keys", sec.DataKeys)
	s.strs("referenced_by_object_ids", sec.ReferencedByObjectIDs)
	s.boolean("immutable", sec.Immutable)
	b.object.MetadataSummary = s.value()
	return b, nil
}

func buildExternalSecret(env facts.Envelope) (built, error) {
	es, err := schemadecode.DecodeKubernetesLiveExternalSecret(env)
	if err != nil {
		return built{}, err
	}
	kind := deref(es.SourceKind)
	if kind != kuberneteslivev1.ExternalSecretSourceKindExternalSecret &&
		kind != kuberneteslivev1.ExternalSecretSourceKindSecretProviderClass {
		kind = kindFromGVR(deref(es.GroupVersionResource), "ExternalSecret")
	}
	b := base(env, kind, header{
		objectID: es.ObjectID, cluster: es.ClusterID, namespace: es.Namespace, name: es.Name,
		uid: es.UID, gvr: es.GroupVersionResource, labels: es.Labels,
	})
	s := summary{}
	s.str("source_kind", es.SourceKind)
	s.str("target_secret_name", es.TargetSecretName)
	s.str("store_name", es.StoreName)
	s.str("store_kind", es.StoreKind)
	s.str("provider", es.Provider)
	s.str("refresh_interval", es.RefreshInterval)
	s.str("sync_status", es.SyncStatus)
	refs := make([]map[string]any, 0, len(es.RemoteRefs))
	for _, r := range es.RemoteRefs {
		rs := summary{}
		rs.str("remote_key", r.RemoteKey)
		rs.str("property", r.Property)
		rs.str("secret_key", r.SecretKey)
		rs.str("version", r.Version)
		if len(rs) > 0 {
			refs = append(refs, rs)
		}
	}
	s.list("remote_refs", refs)
	b.object.MetadataSummary = s.value()
	return b, nil
}

func buildPVC(env facts.Envelope) (built, error) {
	pvc, err := schemadecode.DecodeKubernetesLivePersistentVolumeClaim(env)
	if err != nil {
		return built{}, err
	}
	b := base(env, "PersistentVolumeClaim", header{
		objectID: pvc.ObjectID, cluster: pvc.ClusterID, namespace: pvc.Namespace, name: pvc.Name,
		uid: pvc.UID, gvr: pvc.GroupVersionResource, labels: pvc.Labels,
	})
	s := summary{}
	s.str("storage_class", pvc.StorageClass)
	s.str("volume_name", pvc.VolumeName)
	s.str("phase", pvc.Phase)
	s.strs("access_modes", pvc.AccessModes)
	s.str("requested_storage", pvc.RequestedStorage)
	s.str("capacity_storage", pvc.CapacityStorage)
	b.object.MetadataSummary = s.value()
	return b, nil
}

func buildPV(env facts.Envelope) (built, error) {
	pv, err := schemadecode.DecodeKubernetesLivePersistentVolume(env)
	if err != nil {
		return built{}, err
	}
	b := base(env, "PersistentVolume", header{
		objectID: pv.ObjectID, cluster: pv.ClusterID, name: pv.Name,
		uid: pv.UID, gvr: pv.GroupVersionResource, labels: pv.Labels,
	})
	s := summary{}
	s.str("storage_class", pv.StorageClass)
	s.str("phase", pv.Phase)
	s.str("reclaim_policy", pv.ReclaimPolicy)
	s.str("capacity_storage", pv.CapacityStorage)
	s.strs("access_modes", pv.AccessModes)
	s.str("claim_namespace", pv.ClaimNamespace)
	s.str("claim_name", pv.ClaimName)
	s.str("csi_driver", pv.CSIDriver)
	s.str("csi_volume_handle", pv.CSIVolumeHandle)
	b.object.MetadataSummary = s.value()
	return b, nil
}

// GitOpsExtras holds the credential-stripped, allowlisted transitional
// multi-source and destination fields extracted from a decoded
// kubernetes_live.gitops_application fact.
type GitOpsExtras struct {
	DestinationServer    string
	DestinationName      string
	DestinationClusterID string
	SourceRepoURLs       []string
	Sources              []map[string]any
}

// IsInClusterDestinationServer reports whether raw (after credential
// stripping) is the canonical Kubernetes in-cluster API server URL: https with
// host kubernetes.default.svc or kubernetes.default.svc.cluster.local,
// optional port 443, and an empty or "/" path.
func IsInClusterDestinationServer(raw string) bool {
	stripped := StripURLCredentials(raw)
	if stripped == "" {
		return false
	}
	parsed, err := url.Parse(stripped)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Opaque != "" {
		return false
	}
	// StripURLCredentials already cleared userinfo, query, and fragment
	// (and dropped any URL where "@", "?", "#", or ";" survives), so no
	// second check for them is reachable here.
	if strings.HasSuffix(parsed.Host, ":") {
		return false
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "kubernetes.default.svc", "kubernetes.default.svc.cluster.local":
	default:
		return false
	}
	switch parsed.Port() {
	case "", "443":
	default:
		return false
	}
	switch parsed.Path {
	case "", "/":
		return true
	default:
		return false
	}
}

// ExtractGitOpsExtras extracts credential-stripped multi-source repository
// URLs, sanitized allowlisted source metadata, and destination cluster
// identity from env after schemadecode.DecodeKubernetesLiveGitOpsApplication
// has validated the fact envelope.
func ExtractGitOpsExtras(env facts.Envelope, app kuberneteslivev1.GitOpsApplication) GitOpsExtras {
	destServer := StripURLCredentials(deref(app.DestinationServer))
	destName := payloadTrimmedString(env.Payload, "destination_name")
	destClusterID := payloadTrimmedString(env.Payload, "destination_cluster_id")
	if destClusterID == "" && (IsInClusterDestinationServer(destServer) || strings.EqualFold(destName, "in-cluster")) {
		destClusterID = deref(app.ClusterID)
	}

	var repoURLs []string
	if repo := StripURLCredentials(deref(app.RepoURL)); repo != "" {
		repoURLs = append(repoURLs, repo)
	}

	var sources []map[string]any
	for _, rawSource := range payloadObjectSlice(env.Payload, "sources") {
		clean := map[string]any{}
		if repo := StripURLCredentials(payloadTrimmedString(rawSource, "repo_url")); repo != "" {
			clean["repo_url"] = repo
			repoURLs = append(repoURLs, repo)
		}
		for _, key := range []string{"path", "chart", "target_revision", "ref"} {
			if value := payloadTrimmedString(rawSource, key); value != "" {
				clean[key] = value
			}
		}
		if len(clean) > 0 {
			sources = append(sources, clean)
		}
	}

	for _, rawURL := range payloadStringSlice(env.Payload, "source_repo_urls") {
		if repo := StripURLCredentials(rawURL); repo != "" {
			repoURLs = append(repoURLs, repo)
		}
	}

	return GitOpsExtras{
		DestinationServer:    destServer,
		DestinationName:      destName,
		DestinationClusterID: destClusterID,
		SourceRepoURLs:       sortedStrings(repoURLs),
		Sources:              sources,
	}
}

func payloadTrimmedString(payload map[string]any, key string) string {
	if len(payload) == 0 {
		return ""
	}
	value, ok := payload[key].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(value)
}

func payloadStringSlice(payload map[string]any, key string) []string {
	if len(payload) == 0 {
		return nil
	}
	switch values := payload[key].(type) {
	case []string:
		return values
	case []any:
		out := make([]string, 0, len(values))
		for _, item := range values {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

func payloadObjectSlice(payload map[string]any, key string) []map[string]any {
	if len(payload) == 0 {
		return nil
	}
	switch values := payload[key].(type) {
	case []map[string]any:
		return values
	case []any:
		out := make([]map[string]any, 0, len(values))
		for _, item := range values {
			if obj, ok := item.(map[string]any); ok {
				out = append(out, obj)
			}
		}
		return out
	default:
		return nil
	}
}

func buildGitOpsApplication(env facts.Envelope) (built, error) {
	app, err := schemadecode.DecodeKubernetesLiveGitOpsApplication(env)
	if err != nil {
		return built{}, err
	}
	extras := ExtractGitOpsExtras(env, app)
	b := base(env, kindFromGVR(deref(app.GroupVersionResource), "GitOpsApplication"), header{
		objectID: app.ObjectID, cluster: app.ClusterID, namespace: app.Namespace, name: app.Name,
		uid: app.UID, gvr: app.GroupVersionResource, labels: app.Labels,
	})
	if strings.EqualFold(deref(app.ControllerKind), "argocd") {
		b.object.ArgoCDApp = b.object.Name
	}
	s := summary{}
	s.str("controller_kind", app.ControllerKind)
	if repo := StripURLCredentials(deref(app.RepoURL)); repo != "" {
		s["repo_url"] = repo
	}
	s.strs("source_repo_urls", extras.SourceRepoURLs)
	s.list("sources", extras.Sources)
	s.str("path", app.Path)
	s.str("chart", app.Chart)
	s.str("target_revision", app.TargetRevision)
	s.str("synced_revision", app.SyncedRevision)
	s.str("sync_status", app.SyncStatus)
	s.str("health_status", app.HealthStatus)
	if extras.DestinationServer != "" {
		s["destination_server"] = extras.DestinationServer
	}
	if extras.DestinationClusterID != "" {
		s["destination_cluster_id"] = extras.DestinationClusterID
	}
	s.str("destination_namespace", app.DestinationNamespace)
	s.str("tracking_id", app.TrackingID)
	s.str("project", app.Project)
	b.object.MetadataSummary = s.value()
	return b, nil
}

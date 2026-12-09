// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package objects

import (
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

func buildGitOpsApplication(env facts.Envelope) (built, error) {
	app, err := schemadecode.DecodeKubernetesLiveGitOpsApplication(env)
	if err != nil {
		return built{}, err
	}
	b := base(env, kindFromGVR(deref(app.GroupVersionResource), "GitOpsApplication"), header{
		objectID: app.ObjectID, cluster: app.ClusterID, namespace: app.Namespace, name: app.Name,
		uid: app.UID, gvr: app.GroupVersionResource, labels: app.Labels,
	})
	if strings.EqualFold(deref(app.ControllerKind), "argocd") {
		b.object.ArgoCDApp = b.object.Name
	}
	s := summary{}
	s.str("controller_kind", app.ControllerKind)
	if repo := stripURLCredentials(deref(app.RepoURL)); repo != "" {
		s["repo_url"] = repo
	}
	s.str("path", app.Path)
	s.str("chart", app.Chart)
	s.str("target_revision", app.TargetRevision)
	s.str("synced_revision", app.SyncedRevision)
	s.str("sync_status", app.SyncStatus)
	s.str("health_status", app.HealthStatus)
	if server := stripURLCredentials(deref(app.DestinationServer)); server != "" {
		s["destination_server"] = server
	}
	s.str("destination_namespace", app.DestinationNamespace)
	s.str("tracking_id", app.TrackingID)
	s.str("project", app.Project)
	b.object.MetadataSummary = s.value()
	return b, nil
}

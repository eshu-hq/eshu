// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package objects

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	kuberneteslivev1 "github.com/eshu-hq/eshu-sdk/factschema/kuberneteslive/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

// storableFields is the closed set of decoded field names whose values may
// reach a kubernetes_live_objects_current column or metadata_summary. A new
// stored field must be added here deliberately; Annotations, container env
// key names, and warning messages must never appear.
var storableFields = map[string]bool{
	"AMISelectorAlias": true, "AccessModes": true, "BackendPort": true, "BackendService": true, "BinaryDataKeys": true,
	"CSIDriver": true, "CSIVolumeHandle": true, "CapacityStorage": true, "Chart": true,
	"ClaimName": true, "ClaimNamespace": true, "ClaimRefName": true, "ClusterID": true, "ClusterIP": true,
	"CompositeRefName": true, "ConfigMapRefs": true, "ControllerKind": true, "CredentialSecretName": true,
	"DashboardUID": true, "DataKeys": true, "DependsOnRefs": true, "Description": true, "DestinationClusterID": true, "DestinationNamespace": true,
	"DestinationServer": true, "DisruptionPolicy": true, "ExternalName": true, "Family": true, "FolderRef": true,
	"GatewayClassName": true, "Group": true, "GroupVersionResource": true, "HealthStatus": true, "Host": true,
	"Hostnames": true, "Image": true, "ImageRefs": true, "IngressClass": true, "InstanceSelectorLabels": true,
	"InstanceType": true, "Kind": true, "KubeletVersion": true, "Labels": true, "LimitKeys": true,
	"LoadBalancerIngresses": true, "MaxUnavailable": true, "MinAvailable": true, "Name": true, "Namespace": true,
	"NodeClassRef": true, "NodeName": true, "Nodegroup": true, "ObjectID": true, "PVCRefs": true,
	"PackageRef": true, "Path": true, "PathType": true, "Paths": true, "Phase": true,
	"PodPhase": true, "PodSelector": true, "PolicyTypes": true, "Project": true, "Property": true,
	"Protocol": true, "Provider": true, "ProviderID": true, "ProviderRefName": true, "Reason": true,
	"ReclaimPolicy": true, "ReferencedByObjectIDs": true, "RefreshInterval": true, "Region": true, "RemoteKey": true,
	"Ref": true, "RepoURL": true, "RequestedStorage": true, "RequirementKeys": true, "RoleName": true, "RouteKind": true,
	"ScaleTargetAPIVersion": true, "ScaleTargetKind": true, "ScaleTargetName": true, "SecretKey": true,
	"SecretRefs": true, "SecretType": true, "SectionName": true, "Selector": true, "ServiceAccount": true,
	"SourceKind": true, "SourceRepoURLs": true, "SourceRepos": true, "Status": true, "StorageClass": true, "StoreKind": true,
	"StoreName": true, "SyncStatus": true, "SyncedRevision": true, "TLSSecretNames": true, "TargetPort": true,
	"TargetRevision": true, "TargetSecretName": true, "TrackingID": true, "Type": true,
	"UID": true, "Version": true, "VolumeName": true, "WorkloadUID": true, "Zone": true,
}

// canaryFiller fills every string, map entry, and slice element of a decoded
// payload struct with a unique canary and remembers each canary's field path.
type canaryFiller struct {
	n     int
	paths map[string]string // canary -> dotted field path
}

func (c *canaryFiller) next(path string) string {
	c.n++
	v := fmt.Sprintf("CANARY%05dX", c.n)
	c.paths[v] = path
	return v
}

func (c *canaryFiller) fill(v reflect.Value, path string) {
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		c.fill(v.Elem(), path)
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			c.fill(v.Field(i), path+"."+v.Type().Field(i).Name)
		}
	case reflect.String:
		v.SetString(c.next(path))
	case reflect.Slice:
		s := reflect.MakeSlice(v.Type(), 2, 2)
		for i := 0; i < 2; i++ {
			c.fill(s.Index(i), path)
		}
		v.Set(s)
	case reflect.Map:
		m := reflect.MakeMap(v.Type())
		for i := 0; i < 2; i++ {
			key := reflect.ValueOf(c.next(path))
			val := reflect.New(v.Type().Elem()).Elem()
			c.fill(val, path)
			m.SetMapIndex(key, val)
		}
		v.Set(m)
	case reflect.Int32, reflect.Int64:
		v.SetInt(7)
	case reflect.Bool:
		v.SetBool(true)
	}
}

func TestRedactionCanaryNoUnlistedFieldIsStored(t *testing.T) {
	payloads := map[string]any{
		cloud.KubernetesPodTemplateFactKind:           &kuberneteslivev1.PodTemplate{},
		cloud.KubernetesNamespaceFactKind:             &kuberneteslivev1.Namespace{},
		cloud.KubernetesServiceFactKind:               &kuberneteslivev1.Service{},
		cloud.KubernetesIngressFactKind:               &kuberneteslivev1.Ingress{},
		cloud.KubernetesNodeFactKind:                  &kuberneteslivev1.Node{},
		cloud.KubernetesPersistentVolumeClaimFactKind: &kuberneteslivev1.PersistentVolumeClaim{},
		cloud.KubernetesPersistentVolumeFactKind:      &kuberneteslivev1.PersistentVolume{},
		cloud.KubernetesConfigMapMetadataFactKind:     &kuberneteslivev1.ConfigMapMetadata{},
		cloud.KubernetesSecretMetadataFactKind:        &kuberneteslivev1.SecretMetadata{},
		cloud.KubernetesNetworkPolicyFactKind:         &kuberneteslivev1.NetworkPolicy{},
		cloud.KubernetesHPAFactKind:                   &kuberneteslivev1.HPA{},
		cloud.KubernetesPDBFactKind:                   &kuberneteslivev1.PDB{},
		cloud.KubernetesExternalSecretFactKind:        &kuberneteslivev1.ExternalSecret{},
		cloud.KubernetesGatewayRouteFactKind:          &kuberneteslivev1.GatewayRoute{},
		cloud.KubernetesGitOpsApplicationFactKind:     &kuberneteslivev1.GitOpsApplication{},
		cloud.KubernetesPlatformResourceFactKind:      &PlatformResource{},
	}
	if len(payloads) != len(objectFactKinds) {
		t.Fatalf("canary covers %d kinds, projector handles %d", len(payloads), len(objectFactKinds))
	}
	for kind, typed := range payloads {
		t.Run(kind, func(t *testing.T) {
			filler := &canaryFiller{paths: map[string]string{}}
			filler.fill(reflect.ValueOf(typed).Elem(), "")
			if secret, ok := typed.(*kuberneteslivev1.SecretMetadata); ok {
				secret.ObservationSource = kuberneteslivev1.SecretObservationSourceLiveMetadata
			}
			if pr, ok := typed.(*PlatformResource); ok {
				pr.Family = platformFamilyArgoCD
				pr.GroupVersionResource = "argoproj.io/v1alpha1/appprojects"
				pr.Kind = "AppProject"
			}
			raw, err := json.Marshal(typed)
			if err != nil {
				t.Fatal(err)
			}
			var payload map[string]any
			if err := json.Unmarshal(raw, &payload); err != nil {
				t.Fatal(err)
			}
			result, w := project(t, Request{Envelopes: []facts.Envelope{envelope(t, kind, "f", payload)}})
			if len(result.Quarantined) != 0 || len(w.writes) != 1 || len(w.writes[0].Objects) != 1 {
				t.Fatalf("canary payload did not project one row: %+v", result)
			}
			stored, err := json.Marshal(w.writes[0].Objects[0])
			if err != nil {
				t.Fatal(err)
			}
			var leaked []string
			storedAny := false
			for canary, path := range filler.paths {
				if !strings.Contains(string(stored), canary) {
					continue
				}
				storedAny = true
				leaf := path[strings.LastIndex(path, ".")+1:]
				if !storableFields[leaf] || strings.Contains(path, "Annotations") {
					leaked = append(leaked, path)
				}
			}
			sort.Strings(leaked)
			if len(leaked) > 0 {
				t.Fatalf("unlisted fields reached storage: %v", leaked)
			}
			if !storedAny {
				t.Fatal("positive control: no canary reached storage at all")
			}
		})
	}
}

func TestRedactionCanaryGitOpsMultiSourceDropsUnlistedKeysAndCredentials(t *testing.T) {
	t.Parallel()
	payload := map[string]any{
		"object_id":              "app-multi",
		"cluster_id":             "hub",
		"namespace":              "argocd",
		"name":                   "payments",
		"group_version_resource": "argoproj.io/v1alpha1/applications",
		"controller_kind":        "argocd",
		"repo_url":               "https://user:SECRET_MAIN_PASS@github.com/acme/main.git?token=SECRET_MAIN_QUERY#SECRET_MAIN_FRAG",
		"destination_server":     "https://user:SECRET_DEST_PASS@eks.spoke.example.com?token=SECRET_DEST_QUERY",
		"destination_cluster_id": "spoke-1",
		"source_repo_urls": []any{
			"https://user:SECRET_LIST_PASS@github.com/acme/extra.git?token=SECRET_LIST_QUERY",
			"github.com/acme/opaque?token=SECRET_OPAQUE_LIST",
		},
		"sources": []any{
			map[string]any{
				"repo_url":        "https://user:SECRET_SRC_PASS@github.com/acme/charts.git?token=SECRET_SRC_QUERY",
				"path":            "charts/payments",
				"chart":           "payments",
				"target_revision": "2.0.0",
				"ref":             "values",
				"helm":            map[string]any{"values": "SECRET_HELM_VALUES"},
				"plugin":          "SECRET_PLUGIN_ENV",
				"credentials":     "SECRET_UNLISTED_CRED",
			},
			map[string]any{
				"repo_url": "github.com/acme/bad-src?token=SECRET_BAD_SRC",
				"extra":    "SECRET_EXTRA_KEY",
			},
		},
	}
	result, w := project(t, Request{ClusterID: "hub", Envelopes: []facts.Envelope{
		envelope(t, cloud.KubernetesGitOpsApplicationFactKind, "f-app-multi", payload),
	}})
	if len(result.Quarantined) != 0 || len(w.writes) != 1 || len(w.writes[0].Objects) != 1 {
		t.Fatalf("multi-source GitOps payload did not project one row: %+v", result)
	}
	stored, err := json.Marshal(w.writes[0].Objects[0])
	if err != nil {
		t.Fatal(err)
	}
	text := string(stored)
	for _, forbidden := range []string{
		"SECRET_MAIN_PASS", "SECRET_MAIN_QUERY", "SECRET_MAIN_FRAG",
		"SECRET_DEST_PASS", "SECRET_DEST_QUERY",
		"SECRET_LIST_PASS", "SECRET_LIST_QUERY", "SECRET_OPAQUE_LIST",
		"SECRET_SRC_PASS", "SECRET_SRC_QUERY", "SECRET_BAD_SRC",
		"SECRET_HELM_VALUES", "SECRET_PLUGIN_ENV", "SECRET_UNLISTED_CRED", "SECRET_EXTRA_KEY",
		`"helm"`, `"plugin"`, `"credentials"`, `"extra"`,
	} {
		if strings.Contains(text, forbidden) {
			t.Errorf("forbidden canary %q leaked into stored GitOps row: %s", forbidden, text)
		}
	}
	// Positive control: allowlisted multi-source & destination fields are stored.
	summary := w.writes[0].Objects[0].MetadataSummary
	if summary["destination_cluster_id"] != "spoke-1" {
		t.Fatalf("destination_cluster_id = %v, want spoke-1", summary["destination_cluster_id"])
	}
	if summary["destination_server"] != "https://eks.spoke.example.com" {
		t.Fatalf("destination_server = %v, want credential-stripped URL", summary["destination_server"])
	}
	for _, want := range []string{
		"https://github.com/acme/charts.git",
		"https://github.com/acme/extra.git",
		"https://github.com/acme/main.git",
		"charts/payments",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("positive control: expected %q in stored MetadataSummary: %s", want, text)
		}
	}
}

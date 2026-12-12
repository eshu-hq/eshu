// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package objects

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func platformEnvelope(t *testing.T, factID string, payload map[string]any) facts.Envelope {
	t.Helper()
	return envelope(t, cloud.KubernetesPlatformResourceFactKind, factID, payload)
}

func TestProjectApplicationSetMapsToApplicationSetKind(t *testing.T) {
	t.Parallel()

	env := envelope(t, cloud.KubernetesGitOpsApplicationFactKind, "f-appset", objectPayload("appset-1", map[string]any{
		"group_version_resource": "argoproj.io/v1alpha1/applicationsets",
		"controller_kind":        "argocd",
	}))
	result, w := project(t, Request{ClusterID: "c1", Envelopes: []facts.Envelope{env}})
	if len(result.Quarantined) != 0 {
		t.Fatalf("quarantined = %+v, want none", result.Quarantined)
	}
	row, ok := rowsByID(w)["appset-1"]
	if !ok {
		t.Fatal("ApplicationSet projected no row")
	}
	if row.Kind != "ApplicationSet" {
		t.Fatalf("row.Kind = %q, want %q", row.Kind, "ApplicationSet")
	}
	if row.APIVersion != "argoproj.io/v1alpha1" {
		t.Fatalf("row.APIVersion = %q, want %q", row.APIVersion, "argoproj.io/v1alpha1")
	}
}

func TestProjectPlatformResourceStaticKindsAndDynamicCrossplane(t *testing.T) {
	t.Parallel()

	cases := []struct {
		id       string
		family   string
		gvr      string
		inKind   string
		wantKind string
		wantAPI  string
		extra    map[string]any
	}{
		{
			id: "argocd-appproject", family: "argocd",
			gvr: "argoproj.io/v1alpha1/appprojects", inKind: "SpoofedIgnoredForStatic",
			wantKind: "AppProject", wantAPI: "argoproj.io/v1alpha1",
			extra: map[string]any{
				"argocd": map[string]any{
					"description":                      "payments apps",
					"source_repos":                     []string{"https://user:pass@github.com/eshu-hq/deploy.git", "*"},
					"destination_count":                3,
					"role_count":                       2,
					"cluster_resource_whitelist_count": 1,
				},
				"conditions": []map[string]any{
					{"type": "Ready", "status": "True", "reason": "Synced", "message": "secret-leak-must-be-dropped"},
				},
			},
		},
		{
			id: "crossplane-configuration", family: "crossplane",
			gvr: "pkg.crossplane.io/v1/configurations", inKind: "Configuration",
			wantKind: "Configuration", wantAPI: "pkg.crossplane.io/v1",
			extra: map[string]any{
				"crossplane": map[string]any{
					"package_ref":     "xpkg.upbound.io/org/platform:v1.0.0",
					"depends_on_refs": []string{"xpkg.upbound.io/upbound/provider-aws-s3:v1"},
				},
			},
		},
		{
			id: "crossplane-providerconfig", family: "crossplane",
			gvr: "aws.upbound.io/v1beta1/providerconfigs", inKind: "ProviderConfig",
			wantKind: "ProviderConfig", wantAPI: "aws.upbound.io/v1beta1",
			extra: map[string]any{
				"crossplane": map[string]any{
					"provider_ref_name":      "default",
					"credential_secret_name": "aws-creds-ref",
				},
			},
		},
		{
			id: "crossplane-dynamic-xr", family: "crossplane",
			gvr: "platform.example.org/v1alpha1/xirsaroles", inKind: "XIRSARole",
			wantKind: "XIRSARole", wantAPI: "platform.example.org/v1alpha1",
			extra: map[string]any{
				"crossplane": map[string]any{
					"claim_ref_name":     "payments-irsa",
					"composite_ref_name": "payments-irsa-abc12",
				},
			},
		},
		{
			id: "karpenter-nodepool", family: "karpenter",
			gvr: "karpenter.sh/v1/nodepools", inKind: "NodePool",
			wantKind: "NodePool", wantAPI: "karpenter.sh/v1",
			extra: map[string]any{
				"karpenter": map[string]any{
					"node_class_ref":    "default-ec2",
					"requirement_keys":  []string{"kubernetes.io/arch", "karpenter.sh/capacity-type"},
					"limit_keys":        []string{"cpu", "memory"},
					"disruption_policy": "WhenEmptyOrUnderutilized",
				},
			},
		},
		{
			id: "karpenter-ec2nodeclass", family: "karpenter",
			gvr: "karpenter.k8s.aws/v1/ec2nodeclasses", inKind: "EC2NodeClass",
			wantKind: "EC2NodeClass", wantAPI: "karpenter.k8s.aws/v1",
			extra: map[string]any{
				"karpenter": map[string]any{
					"ami_selector_alias": "al2023@latest",
					"role_name":          "KarpenterNodeRole-prod",
				},
			},
		},
		{
			id: "grafana-dashboard", family: "grafana",
			gvr: "grafana.integreatly.org/v1beta1/grafanadashboards", inKind: "GrafanaDashboard",
			wantKind: "GrafanaDashboard", wantAPI: "grafana.integreatly.org/v1beta1",
			extra: map[string]any{
				"grafana": map[string]any{
					"dashboard_uid":            "payments-slo",
					"folder_ref":               "payments-folder",
					"instance_selector_labels": map[string]string{"dashboards": "grafana"},
				},
			},
		},
		{
			id: "grafana-folder", family: "grafana",
			gvr: "grafana.integreatly.org/v1beta1/grafanafolders", inKind: "GrafanaFolder",
			wantKind: "GrafanaFolder", wantAPI: "grafana.integreatly.org/v1beta1",
			extra: map[string]any{
				"grafana": map[string]any{
					"folder_ref":               "platform-root",
					"instance_selector_labels": map[string]string{"folders": "grafana"},
				},
			},
		},
	}

	envs := make([]facts.Envelope, 0, len(cases)+1)
	envs = append(envs, envelope(t, cloud.KubernetesGitOpsApplicationFactKind, "f-appset", objectPayload("argocd-appset", map[string]any{
		"group_version_resource": "argoproj.io/v1alpha1/applicationsets",
		"controller_kind":        "argocd",
	})))
	for _, tc := range cases {
		payload := objectPayload(tc.id, map[string]any{
			"family":                 tc.family,
			"group_version_resource": tc.gvr,
			"kind":                   tc.inKind,
		})
		for k, v := range tc.extra {
			payload[k] = v
		}
		envs = append(envs, platformEnvelope(t, "f-"+tc.id, payload))
	}

	result, w := project(t, Request{ClusterID: "c1", Envelopes: envs})
	if len(result.Quarantined) != 0 {
		t.Fatalf("quarantined = %+v, want none", result.Quarantined)
	}
	rows := rowsByID(w)
	if len(rows) != 9 {
		t.Fatalf("projected %d rows, want 9", len(rows))
	}
	if got := rows["argocd-appset"].Kind; got != "ApplicationSet" {
		t.Errorf("argocd-appset Kind = %q, want ApplicationSet", got)
	}
	for _, tc := range cases {
		row, ok := rows[tc.id]
		if !ok {
			t.Errorf("%s projected no row", tc.id)
			continue
		}
		if row.Kind != tc.wantKind {
			t.Errorf("%s Kind = %q, want %q", tc.id, row.Kind, tc.wantKind)
		}
		if row.APIVersion != tc.wantAPI {
			t.Errorf("%s APIVersion = %q, want %q", tc.id, row.APIVersion, tc.wantAPI)
		}
		if row.MetadataSummary["family"] != tc.family {
			t.Errorf("%s MetadataSummary[family] = %v, want %q", tc.id, row.MetadataSummary["family"], tc.family)
		}
	}

	// Verify URL credentials were stripped in AppProject source_repos and condition message was never stored.
	apRow := rows["argocd-appproject"]
	argoSummary, _ := apRow.MetadataSummary["argocd"].(map[string]any)
	repos, _ := argoSummary["source_repos"].([]string)
	if !slices.Equal(repos, []string{"*", "https://github.com/eshu-hq/deploy.git"}) {
		t.Fatalf("argocd source_repos = %#v, want redacted sorted repos", repos)
	}
	conds, _ := apRow.MetadataSummary["conditions"].([]map[string]any)
	if len(conds) != 1 || conds[0]["type"] != "Ready" || conds[0]["status"] != "True" || conds[0]["reason"] != "Synced" {
		t.Fatalf("conditions = %#v, want type/status/reason only", conds)
	}
	if _, hasMsg := conds[0]["message"]; hasMsg {
		t.Fatalf("condition message leaked into metadata_summary: %#v", conds[0])
	}
}

func TestProjectPlatformResourceRejectsInvalidFamilyGVRAndKind(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		payload   map[string]any
		wantField string
	}{
		{
			name: "unmapped GVR for argocd family",
			payload: objectPayload("bad-argocd-gvr", map[string]any{
				"family":                 "argocd",
				"group_version_resource": "argoproj.io/v1alpha1/unknownthings",
				"kind":                   "UnknownThing",
			}),
			wantField: "group_version_resource",
		},
		{
			name: "unmapped GVR for karpenter family",
			payload: objectPayload("bad-karpenter-gvr", map[string]any{
				"family":                 "karpenter",
				"group_version_resource": "karpenter.sh/v1/nodeclaims",
				"kind":                   "NodeClaim",
			}),
			wantField: "group_version_resource",
		},
		{
			name: "unmapped GVR for grafana family",
			payload: objectPayload("bad-grafana-gvr", map[string]any{
				"family":                 "grafana",
				"group_version_resource": "grafana.integreatly.org/v1beta1/grafanas",
				"kind":                   "Grafana",
			}),
			wantField: "group_version_resource",
		},
		{
			name: "family mismatch argocd vs nodepools",
			payload: objectPayload("mismatch-1", map[string]any{
				"family":                 "argocd",
				"group_version_resource": "karpenter.sh/v1/nodepools",
				"kind":                   "NodePool",
			}),
			wantField: "family",
		},
		{
			name: "family mismatch crossplane vs appprojects",
			payload: objectPayload("mismatch-2", map[string]any{
				"family":                 "crossplane",
				"group_version_resource": "argoproj.io/v1alpha1/appprojects",
				"kind":                   "AppProject",
			}),
			wantField: "family",
		},
		{
			name: "family mismatch grafana vs configurations",
			payload: objectPayload("mismatch-3", map[string]any{
				"family":                 "grafana",
				"group_version_resource": "pkg.crossplane.io/v1/configurations",
				"kind":                   "Configuration",
			}),
			wantField: "family",
		},
		{
			name: "unknown family enum value",
			payload: objectPayload("bad-family", map[string]any{
				"family":                 "flux",
				"group_version_resource": "karpenter.sh/v1/nodepools",
				"kind":                   "NodePool",
			}),
			wantField: "family",
		},
		{
			name: "malformed GVR missing group segment",
			payload: objectPayload("bad-gvr-format", map[string]any{
				"family":                 "crossplane",
				"group_version_resource": "v1/xirsaroles",
				"kind":                   "XIRSARole",
			}),
			wantField: "group_version_resource",
		},
		{
			name: "dynamic crossplane invalid non-PascalCase kind",
			payload: objectPayload("bad-xp-kind-lower", map[string]any{
				"family":                 "crossplane",
				"group_version_resource": "platform.example.org/v1alpha1/xirsaroles",
				"kind":                   "xirsarole",
			}),
			wantField: "kind",
		},
		{
			name: "dynamic crossplane invalid punctuation kind",
			payload: objectPayload("bad-xp-kind-dash", map[string]any{
				"family":                 "crossplane",
				"group_version_resource": "platform.example.org/v1alpha1/xirsaroles",
				"kind":                   "XIRSA-Role",
			}),
			wantField: "kind",
		},
		{
			name: "dynamic crossplane empty kind",
			payload: objectPayload("bad-xp-kind-empty", map[string]any{
				"family":                 "crossplane",
				"group_version_resource": "platform.example.org/v1alpha1/xirsaroles",
				"kind":                   "",
			}),
			wantField: "kind",
		},
		{
			name: "crossplane cannot hijack built-in static non-platform GVR",
			payload: objectPayload("bad-xp-builtin-gvr", map[string]any{
				"family":                 "crossplane",
				"group_version_resource": "apps/v1/deployments",
				"kind":                   "Deployment",
			}),
			wantField: "group_version_resource",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := platformEnvelope(t, "f-"+tc.name, tc.payload)
			result, w := project(t, Request{ClusterID: "c1", ReconcileComplete: true, Envelopes: []facts.Envelope{env}})
			if len(result.Quarantined) != 1 {
				t.Fatalf("quarantined = %+v, want 1 input_invalid quarantine", result.Quarantined)
			}
			q := result.Quarantined[0]
			if q.Classification != factschema.ClassificationInputInvalid {
				t.Errorf("classification = %q, want %q", q.Classification, factschema.ClassificationInputInvalid)
			}
			if q.Field != tc.wantField {
				t.Errorf("field = %q, want %q", q.Field, tc.wantField)
			}
			if len(rowsByID(w)) != 0 {
				t.Errorf("invalid platform resource stored a row: %+v", rowsByID(w))
			}
			if result.Complete {
				t.Error("generation with quarantined platform_resource must not be complete")
			}
		})
	}
}

func TestProjectPlatformResourceMissingRequiredAndVersionSkew(t *testing.T) {
	t.Parallel()

	for _, missing := range []string{"object_id", "group_version_resource", "family", "kind"} {
		t.Run("missing_"+missing, func(t *testing.T) {
			t.Parallel()
			payload := objectPayload("pr-1", map[string]any{
				"family":                 "karpenter",
				"group_version_resource": "karpenter.sh/v1/nodepools",
				"kind":                   "NodePool",
			})
			delete(payload, missing)
			result, _ := project(t, Request{ClusterID: "c1", Envelopes: []facts.Envelope{platformEnvelope(t, "f-"+missing, payload)}})
			if len(result.Quarantined) != 1 || result.Quarantined[0].Field != missing {
				t.Fatalf("missing %q quarantined = %+v, want field %q", missing, result.Quarantined, missing)
			}
		})
	}

	skew := platformEnvelope(t, "f-skew", objectPayload("pr-skew", map[string]any{
		"family":                 "karpenter",
		"group_version_resource": "karpenter.sh/v1/nodepools",
		"kind":                   "NodePool",
	}))
	skew.SchemaVersion = "2.0.0"
	_, err := NewProjector(&fakeWriter{}, nil).Project(context.Background(), Request{
		ScopeID: "s", GenerationID: "g", ClusterID: "c1", Envelopes: []facts.Envelope{skew},
	})
	if !errors.Is(err, factschema.ErrUnsupportedSchemaMajor) {
		t.Fatalf("schema skew err = %v, want ErrUnsupportedSchemaMajor", err)
	}
}

func TestProjectPlatformResourceRejectsSpoofedGroupsAndCoreResources(t *testing.T) {
	t.Parallel()

	t.Run("valid controls reach resolver and project", func(t *testing.T) {
		t.Parallel()
		digestRef := "ghcr.io/example/crossplane-xrd-irsa-role@sha256:0123456789abcdef"
		envs := []facts.Envelope{
			platformEnvelope(t, "f-ctrl-appproject", objectPayload("ctrl-appproject", map[string]any{
				"family":                 "argocd",
				"group_version_resource": "argoproj.io/v1alpha1/appprojects",
				"kind":                   "AppProject",
			})),
			platformEnvelope(t, "f-ctrl-xr", objectPayload("ctrl-xr", map[string]any{
				"family":                 "crossplane",
				"group_version_resource": "platform.example.org/v1alpha1/xirsaroles",
				"kind":                   "XIRSARole",
				"crossplane": map[string]any{
					"package_ref": digestRef,
				},
			})),
		}
		res, w := project(t, Request{ClusterID: "c1", ReconcileComplete: true, Envelopes: envs})
		if len(res.Quarantined) != 0 {
			t.Fatalf("valid controls quarantined: %+v", res.Quarantined)
		}
		rows := rowsByID(w)
		if len(rows) != 2 || rows["ctrl-appproject"].Kind != "AppProject" || rows["ctrl-xr"].Kind != "XIRSARole" {
			t.Fatalf("unexpected control rows: %+v", rows)
		}
		if got := rows["ctrl-xr"].MetadataSummary["crossplane"].(map[string]any)["package_ref"]; got != digestRef {
			t.Fatalf("package_ref = %v, want %q", got, digestRef)
		}
	})

	cases := []struct {
		name   string
		family string
		gvr    string
		kind   string
	}{
		{"core secrets as crossplane", "crossplane", "core/v1/secrets", "Secret"},
		{"core services as crossplane", "crossplane", "core/v1/services", "Service"},
		{"core configmaps as crossplane", "crossplane", "core/v1/configmaps", "ConfigMap"},
		{"apps deployments as crossplane", "crossplane", "apps/v1/deployments", "Deployment"},
		{"rbac k8s.io group as crossplane", "crossplane", "rbac.authorization.k8s.io/v1/clusterroles", "ClusterRole"},
		{"custom group secrets as crossplane", "crossplane", "platform.example.com/v1/secrets", "Secret"},
		{"custom group clusterroles as crossplane", "crossplane", "platform.example.com/v1/clusterroles", "ClusterRole"},
		{"subdomain of argoproj as crossplane", "crossplane", "foo.argoproj.io/v1/widgets", "Widget"},
		{"spoofed argocd appprojects group", "argocd", "evil.example.io/v9/appprojects", "AppProject"},
		{"spoofed karpenter nodepools group", "karpenter", "evil.example.io/v1/nodepools", "NodePool"},
		{"spoofed crossplane providerconfigs group", "crossplane", "evil.example.io/v1/providerconfigs", "ProviderConfig"},
		{"spoofed grafana dashboards group", "grafana", "evil.example.io/v1beta1/grafanadashboards", "GrafanaDashboard"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := platformEnvelope(t, "f-"+tc.name, objectPayload("obj-"+tc.name, map[string]any{
				"family":                 tc.family,
				"group_version_resource": tc.gvr,
				"kind":                   tc.kind,
			}))
			res, w := project(t, Request{ClusterID: "c1", ReconcileComplete: true, Envelopes: []facts.Envelope{env}})
			if len(res.Quarantined) != 1 {
				t.Fatalf("quarantined = %+v, want 1 input_invalid quarantine for %s", res.Quarantined, tc.gvr)
			}
			q := res.Quarantined[0]
			if q.Classification != factschema.ClassificationInputInvalid || q.Field != "group_version_resource" {
				t.Fatalf("quarantine = %+v, want input_invalid on group_version_resource", q)
			}
			if len(rowsByID(w)) != 0 {
				t.Fatalf("denied GVR %s projected row: %+v", tc.gvr, rowsByID(w))
			}
		})
	}
}

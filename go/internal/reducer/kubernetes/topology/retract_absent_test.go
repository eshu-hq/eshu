// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	k8sstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

func warningFact(t *testing.T, id, clusterID, reason, resourceScope string) facts.Envelope {
	t.Helper()
	payload := map[string]any{
		"cluster_id": clusterID,
		"reason":     reason,
	}
	if resourceScope != "" {
		payload["resource_scope"] = resourceScope
	}
	return envelope(t, cloud.KubernetesWarningFactKind, id, payload)
}

type absentAndBridgeWriter struct {
	absentRetractingWriter
	clusterBridgeRetracts int
}

func (w *absentAndBridgeWriter) WriteKubernetesTopologyBridges(context.Context, []map[string]any, string, string, string) error {
	w.calls = append(w.calls, "write-bridges")
	return nil
}

func (w *absentAndBridgeWriter) RetractStaleKubernetesTopologyBridges(context.Context, []map[string]any, map[string][]string, string, string) error {
	w.calls = append(w.calls, "retract-bridges-by-source")
	return nil
}

func (w *absentAndBridgeWriter) RetractStaleKubernetesTopologyBridgesInCluster(context.Context, string, string, string, string) error {
	w.calls = append(w.calls, "retract-bridges-in-cluster")
	w.clusterBridgeRetracts++
	return nil
}

func TestBuildParsesWarningsDeterministicallyAndQuarantinesMalformed(t *testing.T) {
	t.Parallel()

	if !slices.Contains(FactKinds(), cloud.KubernetesWarningFactKind) {
		t.Fatalf("FactKinds() = %v, want %s included", FactKinds(), cloud.KubernetesWarningFactKind)
	}

	w1 := warningFact(t, "w-1", "hub-qa", "forbidden_resource", "crossplane_composites")
	w2 := warningFact(t, "w-2", "hub-qa", "partial_list", "crossplane_managed_resources")
	w3 := warningFact(t, "w-3", "hub-qa", "invalid_owner_reference", "apps/v1/deployments")
	tombstone := warningFact(t, "w-gone", "hub-qa", "forbidden_resource", "gitops_applications")
	tombstone.IsTombstone = true
	malformed := envelope(t, cloud.KubernetesWarningFactKind, "w-bad", map[string]any{"cluster_id": "hub-qa"})

	snapA := build(t, w2, w1, w3, tombstone, malformed, w1)
	snapB := build(t, malformed, w3, w1, w2, tombstone)

	wantWarnings := []CollectionWarning{
		{Reason: "forbidden_resource", ResourceScope: "crossplane_composites"},
		{Reason: "invalid_owner_reference", ResourceScope: "apps/v1/deployments"},
		{Reason: "partial_list", ResourceScope: "crossplane_managed_resources"},
	}
	if !slices.Equal(snapA.Warnings, wantWarnings) {
		t.Fatalf("snapA.Warnings = %+v, want %+v", snapA.Warnings, wantWarnings)
	}
	if !slices.Equal(snapB.Warnings, wantWarnings) {
		t.Fatalf("snapB.Warnings = %+v, want %+v", snapB.Warnings, wantWarnings)
	}
	if len(snapA.Quarantined) != 1 || snapA.Quarantined[0].FactKind != cloud.KubernetesWarningFactKind || snapA.Quarantined[0].FactID != "w-bad" {
		t.Fatalf("snapA.Quarantined = %+v, want w-bad warning quarantine", snapA.Quarantined)
	}
}

func TestHandlerPartialSnapshotRetractsAbsentGitOpsAppsWhenWarningsAreSafe(t *testing.T) {
	t.Parallel()

	concrete := argoAppInCluster(t, "hub-qa", "app-alpha", "argocd", "app-alpha",
		argoApplicationsGVR, "https://github.com/acme/gitops-config.git", nil)
	appset := argoAppInCluster(t, "hub-qa", "appset-template", "argocd", "{{.addon}}-{{.env}}",
		"argoproj.io/v1alpha1/applicationsets", "{{.repoURL}}", nil)
	svc := envelope(t, cloud.KubernetesServiceFactKind, "f-svc", map[string]any{
		"object_id": "svc-1", "cluster_id": "hub-qa", "namespace": "argocd", "name": "argocd-server",
	})
	warnings := []facts.Envelope{
		warningFact(t, "w-1", "hub-qa", "forbidden_resource", "crossplane_composites"),
		warningFact(t, "w-2", "hub-qa", "partial_list", "crossplane_managed_resources"),
		warningFact(t, "w-3", "hub-qa", "invalid_owner_reference", "apps/v1/deployments"),
	}

	t.Run("safe non-GitOps warnings sweep KubernetesGitOpsApplication only and keep edges/ownership partial", func(t *testing.T) {
		t.Parallel()
		w := &absentAndBridgeWriter{}
		ow := &ownershipRecorder{w: &w.recordingWriter, result: k8sstore.OwnershipWriteResult{Written: 1}}
		h := Handler{
			FactLoader: fakeLoader{append([]facts.Envelope{concrete, appset, svc}, warnings...)},
			Writer:     w,
			BridgeDependencies: BridgeDependencies{
				CrossScope:      &fakeLookup{repos: []facts.Envelope{repoFact("repo-gitops", "https://github.com/acme/gitops-config")}},
				BridgeWriter:    w,
				OwnershipWriter: ow,
			},
		}

		res, err := h.Handle(t.Context(), topologyIntent(map[string]any{"cluster_id": "hub-qa"}))
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(w.absentKeep) != 1 {
			t.Fatalf("absentKeep = %v, want only %s swept", w.absentKeep, gitOpsApplicationLabel)
		}
		if gotKeep := w.absentKeep[gitOpsApplicationLabel]; !slices.Equal(gotKeep, []string{"app-alpha"}) {
			t.Fatalf("absentKeep[%s] = %v, want [app-alpha]", gitOpsApplicationLabel, gotKeep)
		}
		if !strings.Contains(res.EvidenceSummary, "reconciliation=per_label") ||
			!strings.Contains(res.EvidenceSummary, "absent_retract_labels=[KubernetesGitOpsApplication]") ||
			!strings.Contains(res.EvidenceSummary, "absent_retract_blocked_labels=[]") {
			t.Fatalf("EvidenceSummary = %q, want per_label and only KubernetesGitOpsApplication swept", res.EvidenceSummary)
		}
		if slices.Contains(w.calls, "retract-edges:hub-qa") || slices.Contains(w.calls, "retract-nodes:hub-qa") || w.clusterBridgeRetracts != 0 {
			t.Fatalf("partial snapshot must never run cluster-wide edge/node/bridge retract; calls=%v", w.calls)
		}
		if !slices.Contains(w.calls, "retract-edges-by-source") {
			t.Fatalf("partial snapshot must still run by-source edge retract; calls=%v", w.calls)
		}
		if len(ow.writes) != 1 || ow.writes[0].Complete || ow.writes[0].ClusterID != "hub-qa" {
			t.Fatalf("ownership writes = %+v, want 1 non-complete write for hub-qa", ow.writes)
		}
	})

	t.Run("safe warnings plus unrelated quarantined platform_resource still sweep GitOps apps", func(t *testing.T) {
		t.Parallel()
		badPlatform := envelope(t, cloud.KubernetesPlatformResourceFactKind, "f-bad-pr", map[string]any{
			"object_id": "bad-pr", "cluster_id": "hub-qa", "family": "crossplane",
			"group_version_resource": "invalid-gvr", "kind": "Bad",
		})
		w := &absentRetractingWriter{}
		h := Handler{
			FactLoader: fakeLoader{append([]facts.Envelope{concrete, badPlatform}, warnings...)},
			Writer:     w,
		}
		res, err := h.Handle(t.Context(), topologyIntent(map[string]any{"cluster_id": "hub-qa"}))
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(w.absentKeep) != 1 || !slices.Equal(w.absentKeep[gitOpsApplicationLabel], []string{"app-alpha"}) {
			t.Fatalf("absentKeep = %v, want only %s=[app-alpha]", w.absentKeep, gitOpsApplicationLabel)
		}
		if !strings.Contains(res.EvidenceSummary, "reconciliation=per_label") {
			t.Fatalf("EvidenceSummary = %q, want reconciliation=per_label", res.EvidenceSummary)
		}
	})
}

func TestHandlerPartialSnapshotFailsClosedOnUnsafeWarnings(t *testing.T) {
	t.Parallel()

	concrete := argoAppInCluster(t, "hub-qa", "app-alpha", "argocd", "app-alpha",
		argoApplicationsGVR, "https://github.com/acme/gitops-config.git", nil)

	unsafeCases := []struct {
		name     string
		warnings []facts.Envelope
	}{
		{
			name:     "forbidden_resource on gitops_applications",
			warnings: []facts.Envelope{warningFact(t, "w-1", "hub-qa", "forbidden_resource", "gitops_applications")},
		},
		{
			name:     "forbidden_resource on applications",
			warnings: []facts.Envelope{warningFact(t, "w-1", "hub-qa", "forbidden_resource", "applications")},
		},
		{
			name:     "forbidden_resource on blank resource_scope",
			warnings: []facts.Envelope{warningFact(t, "w-1", "hub-qa", "forbidden_resource", "")},
		},
		{
			name:     "forbidden_resource on unknown resource_scope",
			warnings: []facts.Envelope{warningFact(t, "w-1", "hub-qa", "forbidden_resource", "unknown_resource_scope")},
		},
		{
			name:     "partial_list on argocd applications GVR",
			warnings: []facts.Envelope{warningFact(t, "w-1", "hub-qa", "partial_list", "argoproj.io/v1alpha1/applications")},
		},
		{
			name: "mix of safe crossplane warning and unsafe warning",
			warnings: []facts.Envelope{
				warningFact(t, "w-safe", "hub-qa", "forbidden_resource", "crossplane_composites"),
				warningFact(t, "w-unsafe", "hub-qa", "partial_list", "gitops_applications"),
			},
		},
	}

	for _, tc := range unsafeCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := &absentRetractingWriter{}
			h := Handler{
				FactLoader: fakeLoader{append([]facts.Envelope{concrete}, tc.warnings...)},
				Writer:     w,
			}
			res, err := h.Handle(t.Context(), topologyIntent(map[string]any{"cluster_id": "hub-qa"}))
			if err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			if len(w.absentKeep) != 0 {
				t.Fatalf("unsafe warning must block absent retract; got %v", w.absentKeep)
			}
			if !strings.Contains(res.EvidenceSummary, "reconciliation=by_source") ||
				!strings.Contains(res.EvidenceSummary, "absent_retract_blocked_labels=[KubernetesGitOpsApplication]") {
				t.Fatalf("EvidenceSummary = %q, want reconciliation=by_source and blocked KubernetesGitOpsApplication", res.EvidenceSummary)
			}
		})
	}
}

func TestHandlerPartialSnapshotFailsClosedOnQuarantinesEmptyAppsOrClusterMismatch(t *testing.T) {
	t.Parallel()

	concrete := argoAppInCluster(t, "hub-qa", "app-alpha", "argocd", "app-alpha",
		argoApplicationsGVR, "https://github.com/acme/gitops-config.git", nil)
	appset := argoAppInCluster(t, "hub-qa", "appset-template", "argocd", "{{.addon}}",
		"argoproj.io/v1alpha1/applicationsets", "{{.repoURL}}", nil)

	t.Run("quarantined gitops_application fails closed", func(t *testing.T) {
		t.Parallel()
		badGitOps := envelope(t, cloud.KubernetesGitOpsApplicationFactKind, "f-bad-gitops", map[string]any{
			"cluster_id": "hub-qa", "name": "missing-object-id",
		})
		w := &absentRetractingWriter{}
		h := Handler{FactLoader: fakeLoader{[]facts.Envelope{concrete, badGitOps}}, Writer: w}
		res, err := h.Handle(t.Context(), topologyIntent(map[string]any{"cluster_id": "hub-qa"}))
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(w.absentKeep) != 0 {
			t.Fatalf("quarantined gitops_application must block absent retract; got %v", w.absentKeep)
		}
		if !strings.Contains(res.EvidenceSummary, "reconciliation=by_source") ||
			!strings.Contains(res.EvidenceSummary, "absent_retract_blocked_labels=[KubernetesGitOpsApplication]") {
			t.Fatalf("EvidenceSummary = %q, want reconciliation=by_source and blocked KubernetesGitOpsApplication", res.EvidenceSummary)
		}
	})

	t.Run("quarantined warning fact fails closed", func(t *testing.T) {
		t.Parallel()
		badWarning := envelope(t, cloud.KubernetesWarningFactKind, "f-bad-warn", map[string]any{
			"cluster_id": "hub-qa",
		})
		w := &absentRetractingWriter{}
		h := Handler{FactLoader: fakeLoader{[]facts.Envelope{concrete, badWarning}}, Writer: w}
		res, err := h.Handle(t.Context(), topologyIntent(map[string]any{"cluster_id": "hub-qa"}))
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(w.absentKeep) != 0 {
			t.Fatalf("quarantined warning must block absent retract; got %v", w.absentKeep)
		}
		if !strings.Contains(res.EvidenceSummary, "reconciliation=by_source") ||
			!strings.Contains(res.EvidenceSummary, "absent_retract_blocked_labels=[KubernetesGitOpsApplication]") {
			t.Fatalf("EvidenceSummary = %q, want reconciliation=by_source and blocked KubernetesGitOpsApplication", res.EvidenceSummary)
		}
	})

	t.Run("zero concrete GitOps apps fails closed with zero retract calls", func(t *testing.T) {
		t.Parallel()
		w := &absentRetractingWriter{}
		h := Handler{
			FactLoader: fakeLoader{[]facts.Envelope{
				appset,
				warningFact(t, "w-1", "hub-qa", "forbidden_resource", "crossplane_composites"),
			}},
			Writer: w,
		}
		res, err := h.Handle(t.Context(), topologyIntent(map[string]any{"cluster_id": "hub-qa"}))
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(w.absentKeep) != 0 {
			t.Fatalf("0 concrete GitOps apps must make 0 absent retract calls; got %v", w.absentKeep)
		}
		if !strings.Contains(res.EvidenceSummary, "reconciliation=by_source") {
			t.Fatalf("EvidenceSummary = %q, want reconciliation=by_source", res.EvidenceSummary)
		}
	})

	t.Run("partial snapshot cluster_id mismatch fails before writing", func(t *testing.T) {
		t.Parallel()
		w := &absentRetractingWriter{}
		h := Handler{FactLoader: fakeLoader{[]facts.Envelope{concrete}}, Writer: w}
		_, err := h.Handle(t.Context(), topologyIntent(map[string]any{"cluster_id": "spoke-a"}))
		if err == nil {
			t.Fatal("Handle() error = nil, want cluster_id mismatch error")
		}
		if len(w.calls) != 0 {
			t.Fatalf("calls = %v, want zero writes/retracts on cluster mismatch", w.calls)
		}
	})

	t.Run("complete snapshot with quarantined warning blocks all 9 labels fail-closed", func(t *testing.T) {
		t.Parallel()
		badWarning := envelope(t, cloud.KubernetesWarningFactKind, "f-bad-warn", map[string]any{
			"cluster_id": "hub-qa",
		})
		w := &absentRetractingWriter{}
		h := Handler{FactLoader: fakeLoader{[]facts.Envelope{concrete, badWarning}}, Writer: w}
		res, err := h.Handle(t.Context(), topologyIntent(map[string]any{"reconcile_complete": true, "cluster_id": "hub-qa"}))
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(w.absentKeep) != 0 {
			t.Fatalf("quarantined warning on complete snapshot must block all absent retracts; got %v", w.absentKeep)
		}
		if !strings.Contains(res.EvidenceSummary, "reconciliation=by_source") {
			t.Fatalf("EvidenceSummary = %q, want reconciliation=by_source", res.EvidenceSummary)
		}
	})
}

func TestQuarantinedNodeLabelsMapsEveryFactKind(t *testing.T) {
	t.Parallel()

	cases := []struct {
		factKind  string
		wantLabel string
	}{
		{cloud.KubernetesServiceFactKind, serviceLabel},
		{cloud.KubernetesIngressFactKind, ingressLabel},
		{cloud.KubernetesNodeFactKind, nodeLabel},
		{cloud.KubernetesPersistentVolumeClaimFactKind, pvcLabel},
		{cloud.KubernetesPersistentVolumeFactKind, pvcLabel},
		{cloud.KubernetesSecretMetadataFactKind, secretLabel},
		{cloud.KubernetesExternalSecretFactKind, externalSecretLabel},
		{cloud.KubernetesGatewayRouteFactKind, gatewayRouteLabel},
		{cloud.KubernetesGitOpsApplicationFactKind, gitOpsApplicationLabel},
		{cloud.KubernetesPlatformResourceFactKind, crossplaneResourceLabel},
	}
	for _, tc := range cases {
		blocked, blockAll := quarantinedNodeLabels([]factdecode.QuarantinedFact{{FactKind: tc.factKind}})
		if blockAll || !blocked[tc.wantLabel] || len(blocked) != 1 {
			t.Fatalf("factKind %q: got blocked=%v blockAll=%v, want only %q", tc.factKind, blocked, blockAll, tc.wantLabel)
		}
	}
	if _, blockAll := quarantinedNodeLabels([]factdecode.QuarantinedFact{{FactKind: cloud.KubernetesWarningFactKind}}); !blockAll {
		t.Fatal("warning quarantine must block all labels")
	}
	if _, blockAll := quarantinedNodeLabels([]factdecode.QuarantinedFact{{FactKind: "unknown.kind"}}); !blockAll {
		t.Fatal("unknown quarantine must block all labels")
	}
}

type failingRetractWriter struct {
	retractEdgesErr         error
	retractNodesErr         error
	retractEdgesBySourceErr error
}

func (w *failingRetractWriter) WriteKubernetesTopologyNodes(context.Context, string, []map[string]any, string, string, string) error {
	return nil
}

func (w *failingRetractWriter) WriteKubernetesTopologyEdges(context.Context, []map[string]any, string, string, string) error {
	return nil
}

func (w *failingRetractWriter) RetractStaleKubernetesTopologyEdges(context.Context, string, string, string, string) error {
	return w.retractEdgesErr
}

func (w *failingRetractWriter) RetractStaleKubernetesTopologyEdgesBySources(context.Context, string, map[string][]string, string, string) error {
	return w.retractEdgesBySourceErr
}

func (w *failingRetractWriter) RetractStaleKubernetesTopologyNodes(context.Context, string, string, string) error {
	return w.retractNodesErr
}

type failingPartialAbsentWriter struct {
	failingRetractWriter
	absentErr error
}

func (w *failingPartialAbsentWriter) RetractAbsentKubernetesTopologyNodesInLabel(context.Context, string, string, []string, string) error {
	return w.absentErr
}

func TestReconcileTopologyNodesAndEdgesWrapsErrors(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("boom-retract")
	intent := topologyIntent(map[string]any{"reconcile_complete": true, "cluster_id": "hub-qa"})
	snap := Snapshot{
		Nodes: map[string][]map[string]any{
			gitOpsApplicationLabel: {{"uid": "app-1", "cluster_id": "hub-qa"}},
		},
		Sources: map[string][]string{gitOpsApplicationLabel: {"app-1"}},
	}

	if _, _, err := (Handler{Writer: &failingRetractWriter{retractEdgesErr: sentinel}}).
		reconcileTopologyNodesAndEdges(t.Context(), intent, snap, snapshotScope{clusterID: "hub-qa", reconcileComplete: true, complete: true}); !errors.Is(err, sentinel) {
		t.Fatalf("edges retract err = %v, want wrapped %v", err, sentinel)
	}
	if _, _, err := (Handler{Writer: &failingRetractWriter{retractNodesErr: sentinel}}).
		reconcileTopologyNodesAndEdges(t.Context(), intent, snap, snapshotScope{clusterID: "hub-qa", reconcileComplete: true, complete: true}); !errors.Is(err, sentinel) {
		t.Fatalf("nodes retract err = %v, want wrapped %v", err, sentinel)
	}
	if _, _, err := (Handler{Writer: &failingRetractWriter{retractEdgesBySourceErr: sentinel}}).
		reconcileTopologyNodesAndEdges(t.Context(), intent, snap, snapshotScope{clusterID: "hub-qa"}); !errors.Is(err, sentinel) {
		t.Fatalf("edges-by-source retract err = %v, want wrapped %v", err, sentinel)
	}
	if _, _, err := (Handler{Writer: &failingPartialAbsentWriter{absentErr: sentinel}}).
		reconcileTopologyNodesAndEdges(t.Context(), intent, snap, snapshotScope{clusterID: "hub-qa"}); !errors.Is(err, sentinel) {
		t.Fatalf("partial absent retract err = %v, want wrapped %v", err, sentinel)
	}
}

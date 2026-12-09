// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

const argoApplicationsGVR = "argoproj.io/v1alpha1/applications"

func argoApp(t *testing.T, id, namespace, name, gvr, repoURL string) facts.Envelope {
	t.Helper()
	return envelope(t, cloud.KubernetesGitOpsApplicationFactKind, "f-"+id, map[string]any{
		"object_id": id, "cluster_id": "c1", "namespace": namespace, "name": name,
		"group_version_resource": gvr, "controller_kind": "argocd", "repo_url": repoURL,
	})
}

func trackedPod(t *testing.T, id, name string, annotations, labels map[string]any) facts.Envelope {
	t.Helper()
	extra := map[string]any{}
	if annotations != nil {
		extra["annotations"] = annotations
	}
	if labels != nil {
		extra["labels"] = labels
	}
	return pod(t, id, name, extra)
}

func TestArgoSyncsResolveByTrackingAnnotationThenInstanceLabel(t *testing.T) {
	t.Parallel()
	snapshot := build(t,
		argoApp(t, "app-ns", "argocd", "web", argoApplicationsGVR, ""),
		argoApp(t, "app-team", "team-a", "web", argoApplicationsGVR, ""),
		argoApp(t, "app-api", "argocd", "api", argoApplicationsGVR, ""),
		argoApp(t, "appset-api", "argocd", "worker", "argoproj.io/v1alpha1/applicationsets", ""),
		trackedPod(t, "w-tracked", "api", map[string]any{"argocd.argoproj.io/tracking-id": "api:apps/Deployment:payments/api"}, nil),
		trackedPod(t, "w-any-ns", "web", map[string]any{"argocd.argoproj.io/tracking-id": "team-a_web:apps/Deployment:payments/web"}, nil),
		trackedPod(t, "w-label", "api-2", nil, map[string]any{"app.kubernetes.io/instance": "api"}),
		trackedPod(t, "w-ambiguous", "web-2", nil, map[string]any{"app.kubernetes.io/instance": "web"}),
		trackedPod(t, "w-appset", "worker", nil, map[string]any{"app.kubernetes.io/instance": "worker"}),
		trackedPod(t, "w-untracked", "batch", nil, nil),
	)
	requireEdge(t, snapshot, "SYNCS_RESOURCE app-api->w-tracked", resolutionArgoTracking)
	requireEdge(t, snapshot, "SYNCS_RESOURCE app-team->w-any-ns", resolutionArgoTracking)
	requireEdge(t, snapshot, "SYNCS_RESOURCE app-api->w-label", resolutionArgoInstance)
	requireNoEdge(t, snapshot, "SYNCS_RESOURCE app-ns->w-ambiguous")
	requireNoEdge(t, snapshot, "SYNCS_RESOURCE app-team->w-ambiguous")
	requireNoEdge(t, snapshot, "SYNCS_RESOURCE appset-api->w-appset")
	if snapshot.Skipped[skipAmbiguous] != 1 || snapshot.Skipped[skipUnresolved] != 1 {
		t.Errorf("skipped = %v, want one ambiguous app name and one ApplicationSet-only reference", snapshot.Skipped)
	}
	if got := snapshot.Sources[gitOpsApplicationLabel]; len(got) != 4 {
		t.Errorf("gitops sources = %v, want every application for the by-source retract", got)
	}
}

func repoFact(id, remoteURL string) facts.Envelope {
	return facts.Envelope{FactID: "f-" + id, FactKind: "repository", Payload: map[string]any{"repo_id": id, "remote_url": remoteURL}}
}

func gitopsSnapshot(t *testing.T, envs ...facts.Envelope) Snapshot {
	t.Helper()
	return build(t, envs...)
}

func TestDeploysFromMatchesTheCanonicalRemoteURLExactlyOnce(t *testing.T) {
	t.Parallel()
	snapshot := gitopsSnapshot(t,
		argoApp(t, "app-1", "argocd", "payments", argoApplicationsGVR, "git@github.com:acme/payments.git"),
		argoApp(t, "app-2", "argocd", "dup", argoApplicationsGVR, "https://github.com/acme/forked.git"),
		argoApp(t, "app-3", "argocd", "none", argoApplicationsGVR, "https://github.com/acme/unknown.git"),
		argoApp(t, "app-4", "argocd", "templ", "argoproj.io/v1alpha1/applicationsets", "https://github.com/acme/{{name}}.git"),
	)
	lookup := &fakeLookup{repos: []facts.Envelope{
		repoFact("repo-payments", "https://github.com/acme/payments"),
		repoFact("repo-fork-a", "https://github.com/acme/forked"),
		repoFact("repo-fork-b", "git@github.com:acme/forked.git"),
	}}
	got := resolve(t, lookup, snapshot)
	assertBridges(t, got, wantBridge{relDeploysFrom, "app-1", "repo-payments", resolutionGitOpsRepoURL})
	if got.Skipped[skipAmbiguous] != 1 || got.Skipped[skipUnresolved] != 1 {
		t.Errorf("skipped = %v, want one ambiguous and one unresolved repository", got.Skipped)
	}
}

func namespaceFact(t *testing.T, name string, labels map[string]any) facts.Envelope {
	t.Helper()
	return envelope(t, cloud.KubernetesNamespaceFactKind, "f-ns-"+name, map[string]any{
		"object_id": "ns-" + name, "cluster_id": "c1", "namespace": name, "labels": labels,
	})
}

func bindsFixture(t *testing.T, nsLabels map[string]any) Snapshot {
	t.Helper()
	envs := []facts.Envelope{
		argoApp(t, "app-1", "argocd", "payments", argoApplicationsGVR, "https://github.com/acme/payments.git"),
		trackedPod(t, "w-api", "api", map[string]any{"argocd.argoproj.io/tracking-id": "payments:apps/Deployment:payments/api"}, nil),
	}
	if nsLabels != nil {
		envs = append(envs, namespaceFact(t, "payments", nsLabels))
	}
	return build(t, envs...)
}

func bindsLookup(instances ...WorkloadInstanceCandidate) *fakeLookup {
	return &fakeLookup{
		repos:     []facts.Envelope{repoFact("repo-payments", "https://github.com/acme/payments")},
		instances: instances,
	}
}

func bindRows(got Bridges) []map[string]any {
	var out []map[string]any
	for _, row := range got.Rows {
		if rowString(row, "relationship_type") == relBindsLiveWorkload {
			out = append(out, row)
		}
	}
	return out
}

func TestBindsLiveWorkloadUsesTheBoundNamespaceEnvironment(t *testing.T) {
	t.Parallel()
	snapshot := bindsFixture(t, map[string]any{"environment": "production"})
	got := resolve(t, bindsLookup(
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-prod", Name: "api", Environment: "prod", Via: WorkloadInstanceViaRepoID},
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-stage", Name: "api", Environment: "stage", Via: WorkloadInstanceViaRepoID},
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-case", Name: "API", Environment: "prod", Via: WorkloadInstanceViaRepoID},
	), snapshot)
	binds := bindRows(got)
	if len(binds) != 1 || rowString(binds[0], "target_key") != "wi-prod" || rowString(binds[0], "resolution_method") != resolutionRepoWorkloadName {
		t.Fatalf("binds = %v, want wi-prod via %s", binds, resolutionRepoWorkloadName)
	}
	// A bound environment with no matching instance never falls back to name only.
	got = resolve(t, bindsLookup(
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-stage", Name: "api", Environment: "stage", Via: WorkloadInstanceViaRepoID},
	), snapshot)
	if binds := bindRows(got); len(binds) != 0 {
		t.Fatalf("binds = %v, want none for an env-bound mismatch", binds)
	}
}

func TestBindsLiveWorkloadDedupesWithRepoIDPrecedence(t *testing.T) {
	t.Parallel()
	snapshot := bindsFixture(t, map[string]any{"environment": "prod"})
	got := resolve(t, bindsLookup(
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-1", Name: "api", Environment: "prod", Via: WorkloadInstanceViaDeploymentSource},
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-1", Name: "api", Environment: "prod", Via: WorkloadInstanceViaRepoID},
	), snapshot)
	binds := bindRows(got)
	if len(binds) != 1 || rowString(binds[0], "resolution_method") != resolutionRepoWorkloadName {
		t.Fatalf("binds = %v, want one edge under the repo_id method", binds)
	}
	got = resolve(t, bindsLookup(
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-2", Name: "api", Environment: "prod", Via: WorkloadInstanceViaDeploymentSource},
	), snapshot)
	if binds := bindRows(got); len(binds) != 1 || rowString(binds[0], "resolution_method") != resolutionDeployRepoWorkload {
		t.Fatalf("binds = %v, want the deployment-source method", binds)
	}
}

func TestBindsLiveWorkloadUnboundEnvironmentNeedsAUniqueName(t *testing.T) {
	t.Parallel()
	snapshot := bindsFixture(t, map[string]any{"environment": "platform-team"})
	got := resolve(t, bindsLookup(
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-1", Name: "api", Environment: "prod", Via: WorkloadInstanceViaRepoID},
	), snapshot)
	binds := bindRows(got)
	if len(binds) != 1 || rowString(binds[0], "resolution_method") != resolutionRepoWorkloadName+resolutionEnvUnboundSuffix {
		t.Fatalf("binds = %v, want the _env_unbound method", binds)
	}
	got = resolve(t, bindsLookup(
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-1", Name: "api", Environment: "prod", Via: WorkloadInstanceViaRepoID},
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-2", Name: "api", Environment: "stage", Via: WorkloadInstanceViaRepoID},
	), snapshot)
	if binds := bindRows(got); len(binds) != 0 || got.Skipped[skipAmbiguous] != 1 {
		t.Fatalf("binds = %v skipped = %v, want an ambiguous skip", binds, got.Skipped)
	}
}

func TestBindsLiveWorkloadNeedsTheSyncingApplicationRepository(t *testing.T) {
	t.Parallel()
	snapshot := build(t,
		trackedPod(t, "w-api", "api", nil, nil),
		argoApp(t, "app-1", "argocd", "payments", argoApplicationsGVR, "https://github.com/acme/payments.git"),
	)
	got := resolve(t, bindsLookup(
		WorkloadInstanceCandidate{RepoID: "repo-payments", InstanceID: "wi-1", Name: "api", Via: WorkloadInstanceViaRepoID},
	), snapshot)
	if binds := bindRows(got); len(binds) != 0 {
		t.Fatalf("binds = %v, want none for a workload no application syncs", binds)
	}
}

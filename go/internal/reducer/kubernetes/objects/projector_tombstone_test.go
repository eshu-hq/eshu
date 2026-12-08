// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package objects

import (
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func tombstone(t *testing.T, factID string, payload map[string]any) facts.Envelope {
	t.Helper()
	env := envelope(t, cloud.KubernetesServiceFactKind, factID, payload)
	env.IsTombstone = true
	return env
}

// A partial generation holding only tombstones resolves its cluster from the
// tombstone payload and deletes, instead of quarantining every tombstone on
// cluster_id.
func TestProjectTombstoneOnlyGenerationResolvesClusterFromPayload(t *testing.T) {
	tomb := tombstone(t, "t", map[string]any{"object_id": "gone", "cluster_id": " c1 "})
	tomb.FencingToken = 4
	result, w := project(t, Request{Envelopes: []facts.Envelope{tomb}})
	if result.ClusterID != "c1" || result.PruneStatus == PruneStatusNoCluster {
		t.Fatalf("result = %+v, want cluster c1 resolved from tombstone", result)
	}
	if len(result.Quarantined) != 0 || len(w.writes) != 1 {
		t.Fatalf("quarantined=%+v writes=%d, want 0 quarantined and 1 write", result.Quarantined, len(w.writes))
	}
	if d := w.writes[0].Deletions; len(d) != 1 || d[0].ObjectID != "gone" || d[0].FencingToken != 4 {
		t.Fatalf("deletions = %+v, want gone@4", d)
	}
}

// A tombstone that names another cluster is quarantined, never deleted, and
// blocks the prune the same way a foreign-cluster object does.
func TestProjectForeignClusterTombstoneIsQuarantined(t *testing.T) {
	own := tombstone(t, "own", map[string]any{"object_id": "a", "cluster_id": "c1"})
	foreign := tombstone(t, "foreign", map[string]any{"object_id": "b", "cluster_id": "c2"})
	result, w := project(t, Request{ClusterID: "c1", ReconcileComplete: true, Envelopes: []facts.Envelope{own, foreign}})
	if len(result.Quarantined) != 1 || result.Quarantined[0].FactID != "foreign" || result.Quarantined[0].Field != "cluster_id" {
		t.Fatalf("quarantined = %+v, want foreign on cluster_id", result.Quarantined)
	}
	if d := w.writes[0].Deletions; len(d) != 1 || d[0].ObjectID != "a" {
		t.Fatalf("deletions = %+v, want only a", d)
	}
	if result.Complete || w.writes[0].Complete {
		t.Fatal("generation with a quarantined foreign tombstone was treated as complete")
	}
}

// Tombstones from two clusters with no intent cluster cannot pick one.
func TestProjectConflictingTombstoneClustersFail(t *testing.T) {
	a := tombstone(t, "a", map[string]any{"object_id": "a", "cluster_id": "c1"})
	b := tombstone(t, "b", map[string]any{"object_id": "b", "cluster_id": "c2"})
	w := &fakeWriter{}
	_, err := NewProjector(w, nil).Project(t.Context(), Request{ScopeID: "s", GenerationID: "g", Envelopes: []facts.Envelope{a, b}})
	if !errors.Is(err, ErrConflictingClusters) || len(w.writes) != 0 {
		t.Fatalf("err=%v writes=%d, want ErrConflictingClusters and no write", err, len(w.writes))
	}
}

func TestProjectTombstoneZeroObservedAtQuarantinesObservedAt(t *testing.T) {
	tomb := tombstone(t, "t", map[string]any{"object_id": "gone", "cluster_id": "c1"})
	tomb.ObservedAt = time.Time{}
	result, _ := project(t, Request{ClusterID: "c1", Envelopes: []facts.Envelope{tomb}})
	if len(result.Quarantined) != 1 || result.Quarantined[0].Field != "observed_at" {
		t.Fatalf("quarantined = %+v, want Field observed_at", result.Quarantined)
	}
}

// HasFencingToken is set whenever the generation loaded a fenced fact, even
// one whose token is zero, so the store bounds the prune by that token.
func TestProjectSetsHasFencingToken(t *testing.T) {
	zero := envelope(t, cloud.KubernetesServiceFactKind, "a", objectPayload("a", nil))
	_, w := project(t, Request{ClusterID: "c1", ReconcileComplete: true, Envelopes: []facts.Envelope{zero}})
	if !w.writes[0].HasFencingToken || w.writes[0].FencingToken != 0 {
		t.Fatalf("write = %+v, want HasFencingToken with token 0", w.writes[0])
	}

	_, w = project(t, Request{ClusterID: "c1", ReconcileComplete: true})
	if w.writes[0].HasFencingToken {
		t.Fatal("empty generation claimed a fencing token; the store must resolve it")
	}
}

func TestProjectStripsURLQueryAndFragment(t *testing.T) {
	app := envelope(t, cloud.KubernetesGitOpsApplicationFactKind, "app", objectPayload("app", map[string]any{
		"controller_kind":    "argocd",
		"repo_url":           "https://git.example/org/repo.git?token=CANARYQUERYTOKEN#CANARYFRAG",
		"destination_server": "https://k8s.example:6443?token=CANARYDESTTOKEN#CANARYDESTFRAG",
	}))
	_, w := project(t, Request{ClusterID: "c1", Envelopes: []facts.Envelope{app}})
	summary := rowsByID(w)["app"].MetadataSummary
	if got := summary["repo_url"]; got != "https://git.example/org/repo.git" {
		t.Fatalf("repo_url = %v, want query and fragment stripped", got)
	}
	if got := summary["destination_server"]; got != "https://k8s.example:6443" {
		t.Fatalf("destination_server = %v, want query and fragment stripped", got)
	}
}

func TestStripURLCredentialsCanaries(t *testing.T) {
	cases := map[string]string{
		"https://git.example/org/repo.git?token=CANARYQUERYTOKEN#CANARYFRAG": "https://git.example/org/repo.git",
		"https://u:CANARYPASS@git.example/org/repo.git?x=CANARYQ":            "https://git.example/org/repo.git",
		"https://git.example/org/repo.git?":                                  "https://git.example/org/repo.git",
		"https://git.example/org/repo.git":                                   "https://git.example/org/repo.git",
		"git@github.com:org/repo.git":                                        "git@github.com:org/repo.git",
		// Unparseable (bad escape) URLs carrying a query or credentials are dropped.
		"https://git.example/%zz?token=CANARYBADPARSE": "",
		"https://u:CANARYBAD@git.example/%zz":          "",
		"https://git.example/%zz#CANARYBADFRAG":        "",
		// Credentials outside a parsed hierarchical userinfo fail closed.
		"ghp_CANARY@github.com/org/repo":                    "",
		"https:/user:CANARY@host/repo":                      "",
		"https:/user:CANARY@host/%zz":                       "",
		"https:user:CANARY@host/repo":                       "",
		"CANARY@host/%zz":                                   "",
		"https://github.com/org/repo.git;token=CANARY":      "",
		"https://github.com/org/repo.git;jsessionid=CANARY": "",
		"git@github.com:org/repo.git?token=CANARY":          "",
		"git@github.com:org/repo.git#CANARY":                "",
		"git@github.com:org/repo.git;token=CANARY":          "",
		"git@github.com:org/CANARY@repo.git":                "",
		"git:CANARY@github.com:org/repo.git":                "",
		"git/x@github.com:org/repo.git":                     "",
		"git@CANARY@github.com:org/repo.git":                "",
		"git@github.com#CANARY:org/repo.git":                "",
		"git@github.com?token=CANARY:org/repo.git":          "",
		"git;token=CANARY@github.com:org/repo.git":          "",
		// Valid shapes are preserved with credentials removed.
		"https://github.com/org/repo.git":                     "https://github.com/org/repo.git",
		"https://user:pass@github.com/org/repo.git?token=x#f": "https://github.com/org/repo.git",
		"ssh://user:pass@host:22/org/repo.git":                "ssh://host:22/org/repo.git",
		"https://k8s.example:6443":                            "https://k8s.example:6443",
		"in-cluster":                                          "in-cluster",
	}
	for in, want := range cases {
		if got := stripURLCredentials(in); got != want {
			t.Errorf("stripURLCredentials(%q) = %q, want %q", in, got, want)
		}
	}
}

// A tombstone whose cluster_id is present but not a string cannot be trusted
// as unclaimed: it is quarantined on cluster_id and never deleted.
func TestProjectNonStringTombstoneClusterIsQuarantined(t *testing.T) {
	bad := tombstone(t, "bad", map[string]any{"object_id": "b", "cluster_id": float64(123)})
	own := tombstone(t, "own", map[string]any{"object_id": "a", "cluster_id": "c1"})
	result, w := project(t, Request{ClusterID: "c1", ReconcileComplete: true, Envelopes: []facts.Envelope{own, bad}})
	if len(result.Quarantined) != 1 || result.Quarantined[0].FactID != "bad" || result.Quarantined[0].Field != "cluster_id" {
		t.Fatalf("quarantined = %+v, want bad on cluster_id", result.Quarantined)
	}
	if d := w.writes[0].Deletions; len(d) != 1 || d[0].ObjectID != "a" {
		t.Fatalf("deletions = %+v, want only a", d)
	}
	if result.Complete {
		t.Fatal("generation with a quarantined tombstone was treated as complete")
	}
}

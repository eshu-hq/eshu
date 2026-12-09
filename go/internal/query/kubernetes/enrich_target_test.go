// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
)

var targetAnchorPattern = regexp.MustCompile(`^MATCH \(t:(CloudResource|DNSRecord) \{uid: \$uid\}\)<-\[:[A-Z_]+\]-\(k:Kubernetes[A-Za-z]+\)\n`)

func TestTargetBindingCypherIsUIDAnchoredTypedAndBounded(t *testing.T) {
	t.Parallel()
	for _, label := range []string{"CloudResource", "DNSRecord"} {
		stmts := TargetBindingCypherFor(label)
		if len(stmts) == 0 {
			t.Fatalf("%s has no target binding statements", label)
		}
		for _, stmt := range stmts {
			if !targetAnchorPattern.MatchString(stmt) {
				t.Errorf("%s binding not uid-anchored on one typed reverse hop:\n%s", label, stmt)
			}
			if !strings.HasSuffix(stmt, "LIMIT $limit") || strings.Contains(stmt, "*") || strings.Contains(stmt, "UNION") {
				t.Errorf("%s binding unbounded, variable-length or UNION:\n%s", label, stmt)
			}
		}
	}
	for _, label := range []string{"K8sResource", "TerraformResource", "ArgoCDApplication", ""} {
		if stmts := TargetBindingCypherFor(label); len(stmts) != 0 {
			t.Errorf("%s has no exact live key but got binding statements %v", label, stmts)
		}
	}
}

func TestGraphTargetBindingReturnsSortedDedupedKeys(t *testing.T) {
	t.Parallel()
	g := &fakeGraph{rowsFor: map[string][]map[string]any{
		"BACKED_BY]-(k:KubernetesNode)": {{"cluster_id": "c2", "uid": "node-b"}, {"cluster_id": "c1", "uid": "node-a"}},
		"EXPOSED_VIA]-(k:KubernetesService)": {
			{"cluster_id": "c1", "uid": "node-a"}, {"cluster_id": "", "uid": "dropped"},
		},
	}}
	binding, err := GraphTopologyReader{Graph: g}.BindTargetLiveObjects(context.Background(), "CloudResource", "cr-1", ResourceGrant{AllScopes: true}, 10)
	if err != nil {
		t.Fatalf("BindTargetLiveObjects() error = %v", err)
	}
	want := []ObjectKey{{ClusterID: "c1", ObjectID: "node-a"}, {ClusterID: "c2", ObjectID: "node-b"}}
	if len(binding.Keys) != len(want) || binding.Keys[0] != want[0] || binding.Keys[1] != want[1] || binding.Truncated {
		t.Fatalf("binding = %+v, want %v untruncated", binding, want)
	}
	if len(g.seen) != len(TargetBindingCypherFor("CloudResource")) {
		t.Fatalf("ran %d statements, want one per CloudResource bridge", len(g.seen))
	}

	g.seen = nil
	if binding, err = (GraphTopologyReader{Graph: g}).BindTargetLiveObjects(context.Background(), "K8sResource", "k8s:x", ResourceGrant{AllScopes: true}, 10); err != nil || len(binding.Keys) != 0 || len(g.seen) != 0 {
		t.Fatalf("unkeyed label: binding=%+v err=%v statements=%d, want empty with no read", binding, err, len(g.seen))
	}
}

func TestGraphTargetBindingFlagsTruncation(t *testing.T) {
	t.Parallel()
	g := &fakeGraph{rowsFor: map[string][]map[string]any{
		"EXPOSED_VIA]-(k:KubernetesIngress)": {{"cluster_id": "c1", "uid": "a"}, {"cluster_id": "c1", "uid": "b"}, {"cluster_id": "c1", "uid": "c"}},
	}}
	binding, err := GraphTopologyReader{Graph: g}.BindTargetLiveObjects(context.Background(), "DNSRecord", "dns-1", ResourceGrant{AllScopes: true}, 2)
	if err != nil || len(binding.Keys) != 2 || !binding.Truncated {
		t.Fatalf("binding=%+v err=%v, want 2 keys and truncated", binding, err)
	}
}

type staticTargetBinder struct {
	binding RepoBinding
	err     error
	label   string
	uid     string
}

func (b *staticTargetBinder) BindTargetLiveObjects(_ context.Context, label, uid string, _ ResourceGrant, _ int) (RepoBinding, error) {
	b.label, b.uid = label, uid
	return b.binding, b.err
}

func TestLiveEnricherForGraphTarget(t *testing.T) {
	t.Parallel()
	rows, keys := liveRows(2, "scope-a")
	store := &keyedLiveStore{fakeLiveObjectStore: fakeLiveObjectStore{rows: rows}}
	binder := &staticTargetBinder{binding: RepoBinding{Keys: keys}}
	enricher := LiveEnricher{Store: store, TargetBinder: binder}

	section, err := enricher.ForGraphTarget(context.Background(), []string{"Resource", "CloudResource"}, "cr-1", ResourceGrant{AllScopes: true})
	if err != nil || section.Status != LiveSectionAttached || section.Count != 2 {
		t.Fatalf("section=%+v err=%v, want 2 attached objects", section, err)
	}
	if binder.label != "CloudResource" || binder.uid != "cr-1" {
		t.Fatalf("binder got (%q, %q), want the keyed label and uid", binder.label, binder.uid)
	}

	store.calls, binder.label = 0, ""
	section, err = enricher.ForGraphTarget(context.Background(), []string{"K8sResource"}, "k8s:x", ResourceGrant{AllScopes: true})
	if err != nil || section.Status != LiveSectionNoBinding || binder.label != "" || store.calls != 0 {
		t.Fatalf("unkeyed label: section=%+v err=%v binder=%q calls=%d, want no_binding without reads", section, err, binder.label, store.calls)
	}

	bindErr := errors.New("graph down")
	section, err = LiveEnricher{Store: store, TargetBinder: &staticTargetBinder{err: bindErr}}.
		ForGraphTarget(context.Background(), []string{"DNSRecord"}, "dns-1", ResourceGrant{AllScopes: true})
	if !errors.Is(err, bindErr) || section.Status != LiveSectionReadFailed {
		t.Fatalf("binder failure: section=%+v err=%v, want read_failed wrapping the cause", section, err)
	}

	section, err = LiveEnricher{Store: store}.ForGraphTarget(context.Background(), []string{"CloudResource"}, "cr-1", ResourceGrant{AllScopes: true})
	if err != nil || section.Status != LiveSectionUnavailable {
		t.Fatalf("no target binder: section=%+v err=%v, want unavailable", section, err)
	}
}

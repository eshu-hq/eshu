// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package group

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

const (
	impactDigestA = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	impactDigestB = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

type fakeImpactWriter struct {
	groups []Group
	stats  WriteStats
	err    error
}

func (f *fakeImpactWriter) ReconcileAdvisoryGroupImpactEdges(_ context.Context, group Group) (WriteStats, error) {
	f.groups = append(f.groups, group)
	return f.stats, f.err
}

// TestBuildGroupImpactTargetsArePositiveExact proves the positive case: a
// qualifying winner naming an exact digest and workloads yields one image
// target per distinct digest and one workload target per distinct id.
func TestBuildGroupImpactTargetsArePositiveExact(t *testing.T) {
	t.Parallel()
	group := BuildGroup("CVE-2026-0001", []WinnerRow{
		{RepositoryID: "repository:r_1", PackageID: "pkg:npm/a", CVEID: "CVE-2026-0001", SubjectDigest: impactDigestB, WorkloadIDs: []string{"workload:b", "workload:a"}},
		{RepositoryID: "repository:r_2", PackageID: "pkg:npm/a", CVEID: "CVE-2026-0001", SubjectDigest: impactDigestA, WorkloadIDs: []string{"workload:a"}},
		{RepositoryID: "repository:r_2", PackageID: "pkg:npm/b", CVEID: "CVE-2026-0001", SubjectDigest: impactDigestA},
	})
	if want := []string{impactDigestA, impactDigestB}; !reflect.DeepEqual(group.ImageDigests, want) {
		t.Fatalf("ImageDigests = %v, want %v", group.ImageDigests, want)
	}
	if want := []string{"workload:a", "workload:b"}; !reflect.DeepEqual(group.WorkloadIDs, want) {
		t.Fatalf("WorkloadIDs = %v, want %v", group.WorkloadIDs, want)
	}
}

// TestBuildGroupImpactTargetsFailClosed proves the negative and ambiguous
// cases: a tag-shaped or truncated digest, blank workload ids, and a group
// with no repository membership never yield an impact target.
func TestBuildGroupImpactTargetsFailClosed(t *testing.T) {
	t.Parallel()
	group := BuildGroup("CVE-2026-0002", []WinnerRow{
		{RepositoryID: "repository:r_1", PackageID: "pkg:npm/a", CVEID: "CVE-2026-0002", SubjectDigest: "example/app:latest", WorkloadIDs: []string{" ", ""}},
		{RepositoryID: "repository:r_1", PackageID: "pkg:npm/b", CVEID: "CVE-2026-0002", SubjectDigest: "sha256:abc"},
	})
	if len(group.ImageDigests) != 0 || len(group.WorkloadIDs) != 0 {
		t.Fatalf("non-exact targets leaked: images=%v workloads=%v", group.ImageDigests, group.WorkloadIDs)
	}

	edgeless := BuildGroup("CVE-2026-0003", []WinnerRow{
		{CVEID: "CVE-2026-0003", SubjectDigest: impactDigestA, WorkloadIDs: []string{"workload:a"}},
	})
	if len(edgeless.Edges) != 0 || len(edgeless.ImageDigests) != 0 || len(edgeless.WorkloadIDs) != 0 {
		t.Fatalf("group without repository membership must carry no impact targets: %+v", edgeless)
	}
}

// TestAdvisoryGroupHandlerReconcilesImpactEdgesAfterGroup proves the handler
// calls the impact port after the group reconcile, with the same group, and
// skips it for an edgeless group whose node the group reconcile deleted.
func TestAdvisoryGroupHandlerReconcilesImpactEdgesAfterGroup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	reader := &fakeWinnersReader{watermark: handlerTestEnqueuedAt, rowsByGroup: map[string][]WinnerRow{
		"CVE-2026-0001": {{RepositoryID: "repository:r_1", PackageID: "pkg:npm/a", CVEID: "CVE-2026-0001", SubjectDigest: impactDigestA, WorkloadIDs: []string{"workload:a"}}},
	}}
	writer := &fakeWriter{}
	impact := &fakeImpactWriter{stats: WriteStats{EdgesCreated: 2}}
	result, err := (Handler{Winners: reader, Writer: writer, ImpactWriter: impact}).Handle(ctx,
		advisoryGroupIntent(EntityKey("CVE-2026-0001"), EntityKey("CVE-2026-0404")))
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(writer.groups) != 2 {
		t.Fatalf("group reconciles = %d, want 2", len(writer.groups))
	}
	if len(impact.groups) != 1 || impact.groups[0].ID != "CVE-2026-0001" {
		t.Fatalf("impact reconciles = %+v, want only the group with membership", impact.groups)
	}
	if !reflect.DeepEqual(impact.groups[0].ImageDigests, []string{impactDigestA}) {
		t.Fatalf("impact group digests = %v", impact.groups[0].ImageDigests)
	}
	if result.CanonicalWrites != 2 {
		t.Fatalf("CanonicalWrites = %d, want the impact edges counted", result.CanonicalWrites)
	}
}

// TestAdvisoryGroupHandlerImpactWriterErrorFailsIntent proves an impact
// write failure fails the intent rather than acknowledging a half-written
// group.
func TestAdvisoryGroupHandlerImpactWriterErrorFailsIntent(t *testing.T) {
	t.Parallel()
	boom := errors.New("bolt down")
	reader := &fakeWinnersReader{watermark: handlerTestEnqueuedAt, rowsByGroup: map[string][]WinnerRow{
		"CVE-2026-0001": {{RepositoryID: "repository:r_1", PackageID: "pkg:npm/a", CVEID: "CVE-2026-0001", SubjectDigest: impactDigestA}},
	}}
	_, err := (Handler{Winners: reader, Writer: &fakeWriter{}, ImpactWriter: &fakeImpactWriter{err: boom}}).Handle(
		context.Background(), advisoryGroupIntent(EntityKey("CVE-2026-0001")))
	if !errors.Is(err, boom) {
		t.Fatalf("Handle error = %v, want wrapped %v", err, boom)
	}
}

// TestExactImageDigestBoundaries pins the exact-digest rule at every boundary
// of the lowercase hex ranges: 71 characters with the sha256: prefix, and
// each hex position checked against the characters just outside '0'-'9' and
// 'a'-'f' ('/', ':', '`', 'g') and against uppercase hex ('A', 'F').
func TestExactImageDigestBoundaries(t *testing.T) {
	t.Parallel()
	hex := func(c byte) string { return "sha256:" + strings.Repeat(string(c), 64) }
	for _, tc := range []struct {
		name   string
		digest string
		want   bool
	}{
		{"all zero", hex('0'), true},
		{"all nine", hex('9'), true},
		{"all a", hex('a'), true},
		{"all f", hex('f'), true},
		{"mixed", "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", true},
		{"slash below zero", hex('/'), false},
		{"colon above nine", hex(':'), false},
		{"backtick below a", hex('`'), false},
		{"g above f", hex('g'), false},
		{"uppercase A", hex('A'), false},
		{"uppercase F", hex('F'), false},
		{"one uppercase tail", "sha256:" + strings.Repeat("a", 63) + "A", false},
		{"one g head", "sha256:g" + strings.Repeat("a", 63), false},
		{"63 hex", "sha256:" + strings.Repeat("a", 63), false},
		{"65 hex", "sha256:" + strings.Repeat("a", 65), false},
		{"other algorithm same length", "sha512:" + strings.Repeat("a", 64), false},
		{"blank", "", false},
	} {
		if got := ExactImageDigest(tc.digest); got != tc.want {
			t.Fatalf("%s: ExactImageDigest(%q) = %v, want %v", tc.name, tc.digest, got, tc.want)
		}
	}
}

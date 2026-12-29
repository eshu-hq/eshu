// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iacreachability

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

func runStreamAnalyzer(
	ctx context.Context,
	filesByRepo map[string][]File,
	opts Options,
	reverseAdd bool,
) ([]Row, error) {
	stream := NewStreamAnalyzer(opts)
	repoIDs := make([]string, 0, len(filesByRepo))
	for repoID := range filesByRepo {
		repoIDs = append(repoIDs, repoID)
	}
	sort.Strings(repoIDs)

	for _, repoID := range repoIDs {
		for _, f := range filesByRepo[repoID] {
			stream.DiscoverPath(repoID, f.RelativePath)
		}
	}
	for _, repoID := range repoIDs {
		for _, f := range filesByRepo[repoID] {
			if IsComposePath(f.RelativePath) {
				stream.DiscoverComposeFile(f)
			}
		}
	}
	if reverseAdd {
		for i := len(repoIDs) - 1; i >= 0; i-- {
			files := filesByRepo[repoIDs[i]]
			for j := len(files) - 1; j >= 0; j-- {
				if err := stream.AddFile(ctx, files[j]); err != nil {
					return nil, err
				}
			}
		}
	} else {
		for _, repoID := range repoIDs {
			for _, f := range filesByRepo[repoID] {
				if err := stream.AddFile(ctx, f); err != nil {
					return nil, err
				}
			}
		}
	}
	return stream.Finalize(ctx)
}

func TestStreamAnalyzerMatchesAnalyzeContextAcrossAllFamilies(t *testing.T) {
	t.Parallel()

	corpus := buildEquivalenceCorpus()
	cases := []struct {
		name string
		opts Options
	}{
		{name: "all_with_ambiguous", opts: Options{IncludeAmbiguous: true}},
		{name: "all_without_ambiguous", opts: Options{IncludeAmbiguous: false}},
		{name: "terraform_only", opts: Options{Families: map[string]bool{"terraform": true}, IncludeAmbiguous: true}},
		{name: "helm_only", opts: Options{Families: map[string]bool{"helm": true}, IncludeAmbiguous: true}},
		{name: "ansible_only", opts: Options{Families: map[string]bool{"ansible": true}, IncludeAmbiguous: true}},
		{name: "kustomize_only", opts: Options{Families: map[string]bool{"kustomize": true}, IncludeAmbiguous: true}},
		{name: "compose_only", opts: Options{Families: map[string]bool{"compose": true}, IncludeAmbiguous: true}},
		{name: "unknown_family", opts: Options{Families: map[string]bool{"cloudformation": true}, IncludeAmbiguous: true}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			want, err := AnalyzeContext(context.Background(), corpus, tc.opts)
			if err != nil {
				t.Fatalf("AnalyzeContext() error = %v", err)
			}
			got, err := runStreamAnalyzer(context.Background(), corpus, tc.opts, false)
			if err != nil {
				t.Fatalf("runStreamAnalyzer() error = %v", err)
			}
			if !reflect.DeepEqual(normalizeRowEvidence(got), normalizeRowEvidence(want)) {
				t.Fatalf("stream mismatch:\ngot:  %#v\nwant: %#v", got, want)
			}
		})
	}
}

func TestStreamAnalyzerOrderIndependenceForAnsibleAndCompose(t *testing.T) {
	t.Parallel()

	// Single repository with deterministic sorted file order, containing:
	// - Ansible playbook both before and after controller files, static + dynamic + unreached
	// - Dynamic playbook containing multiple case variants of the same role name
	// - Compose files where compose-b references a service defined in compose-a and vice versa
	// - Controller scripts referencing compose services before the compose file alphabetically
	singleRepo := map[string][]File{
		"mono": {
			{RepoID: "mono", RelativePath: "a_ci/deploy.yml", Content: "sh 'docker compose up -d api'\nsh 'docker compose start ${DYN_SVC}'\n// DYN_SVC=dyn_svc\n"},
			{RepoID: "mono", RelativePath: "a_playbooks/00_early.yml", Content: "roles:\n  - early_role\n"},
			{RepoID: "mono", RelativePath: "b_playbooks/01_dyn.yml", Content: "roles:\n  - \"{{ target }}\"\n# Dynamic_Role dynamic_role dynamic_role\n"},
			{RepoID: "mono", RelativePath: "b_playbooks/02_unreached.yml", Content: "roles:\n  - dead_role\n"},
			{RepoID: "mono", RelativePath: "c_compose/compose.yaml", Content: "services:\n  api:\n    image: api\n  cross_svc:\n    image: cross\n  dead_svc:\n    image: dead\n"},
			{RepoID: "mono", RelativePath: "charts/app/Chart.yaml", Content: "name: app\n"},
			{RepoID: "mono", RelativePath: "charts/unused/Chart.yaml", Content: "name: unused\n"},
			{RepoID: "mono", RelativePath: "deploy/helm.yaml", Content: "path: charts/app\n"},
			{RepoID: "mono", RelativePath: "kustomize/base/a/kustomization.yaml", Content: "resources:\n  - deploy.yaml\n"},
			{RepoID: "mono", RelativePath: "kustomize/overlays/prod/kustomization.yaml", Content: "resources:\n  - ../../base/a\n"},
			{RepoID: "mono", RelativePath: "modules/net/main.tf", Content: `resource "aws_vpc" "this" {}`},
			{RepoID: "mono", RelativePath: "modules/unused_tf/main.tf", Content: `resource "aws_s3_bucket" "this" {}`},
			{RepoID: "mono", RelativePath: "roles/dead_role/tasks/main.yml", Content: "- debug: msg=dead\n"},
			{RepoID: "mono", RelativePath: "roles/dynamic_role/tasks/main.yml", Content: "- debug: msg=dyn\n"},
			{RepoID: "mono", RelativePath: "roles/early_role/tasks/main.yml", Content: "- debug: msg=early\n"},
			{RepoID: "mono", RelativePath: "stacks/main.tf", Content: "module \"net\" {\n  source = \"../modules/net\"\n}\n"},
			{RepoID: "mono", RelativePath: "z_compose/docker-compose.yml", Content: "services:\n  dyn_svc:\n    image: dyn\n# helper: docker compose up -d cross_svc\n"},
			{RepoID: "mono", RelativePath: "z_workflows/ansible.yaml", Content: "run: ansible-playbook a_playbooks/00_early.yml\nrun2: ansible-playbook b_playbooks/01_dyn.yml\n"},
		},
	}

	want, err := AnalyzeContext(context.Background(), singleRepo, Options{IncludeAmbiguous: true})
	if err != nil {
		t.Fatalf("AnalyzeContext() error = %v", err)
	}

	// Forward AddFile order must match AnalyzeContext byte-for-byte without even normalizing Evidence.
	gotForward, err := runStreamAnalyzer(context.Background(), singleRepo, Options{IncludeAmbiguous: true}, false)
	if err != nil {
		t.Fatalf("forward runStreamAnalyzer() error = %v", err)
	}
	if !reflect.DeepEqual(gotForward, want) {
		t.Fatalf("forward stream != AnalyzeContext:\ngot:  %#v\nwant: %#v", gotForward, want)
	}

	// Reverse AddFile order must produce identical classifications and normalized evidence.
	gotReverse, err := runStreamAnalyzer(context.Background(), singleRepo, Options{IncludeAmbiguous: true}, true)
	if err != nil {
		t.Fatalf("reverse runStreamAnalyzer() error = %v", err)
	}
	if !reflect.DeepEqual(normalizeRowEvidence(gotReverse), normalizeRowEvidence(want)) {
		t.Fatalf("reverse stream != AnalyzeContext:\ngot:  %#v\nwant: %#v", gotReverse, want)
	}
}

func TestStreamAnalyzerEmptyAndNoArtifactCases(t *testing.T) {
	t.Parallel()

	t.Run("empty", func(t *testing.T) {
		t.Parallel()
		want, err := AnalyzeContext(context.Background(), nil, Options{IncludeAmbiguous: true})
		if err != nil {
			t.Fatalf("AnalyzeContext() error = %v", err)
		}
		stream := NewStreamAnalyzer(Options{IncludeAmbiguous: true})
		got, err := stream.Finalize(nil) //nolint:staticcheck // intentionally pins nil ctx handling matching AnalyzeContext
		if err != nil {
			t.Fatalf("Finalize(nil) error = %v", err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got = %#v, want %#v", got, want)
		}
	})

	t.Run("no artifacts with noise files", func(t *testing.T) {
		t.Parallel()
		files := map[string][]File{
			"repo-empty": {
				{RepoID: "repo-empty", RelativePath: "main.tf", Content: `resource "aws_s3_bucket" "b" {}`},
				{RepoID: "repo-empty", RelativePath: "deploy.yaml", Content: "apiVersion: v1\nkind: ConfigMap\n"},
				{RepoID: "repo-empty", RelativePath: "empty.yaml", Content: ""},
			},
		}
		want, err := AnalyzeContext(context.Background(), files, Options{IncludeAmbiguous: true})
		if err != nil {
			t.Fatalf("AnalyzeContext() error = %v", err)
		}
		got, err := runStreamAnalyzer(context.Background(), files, Options{IncludeAmbiguous: true}, false)
		if err != nil {
			t.Fatalf("runStreamAnalyzer() error = %v", err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got = %#v, want %#v", got, want)
		}
	})
}

func TestStreamAnalyzerRetainsNoFileContent(t *testing.T) {
	stream := NewStreamAnalyzer(Options{IncludeAmbiguous: true})
	stream.DiscoverPath("repo-mem", "roles/known_role/tasks/main.yml")
	stream.DiscoverPath("repo-mem", "modules/known_mod/main.tf")

	const (
		fileCount = 160
		fileSize  = 512 << 10 // 80 MiB total streamed
	)
	padding := strings.Repeat("  - name: item\n    value: steady\n", fileSize/34)

	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)

	for i := 0; i < fileCount; i++ {
		// Force a fresh heap-backed string per file so strings cannot share one backing array.
		buf := make([]byte, 0, len(padding)+128)
		switch i % 3 {
		case 0:
			buf = append(buf, fmt.Sprintf("# file %d {{ template_noise }}\n", i)...)
		case 1:
			buf = append(buf, fmt.Sprintf("run: ansible-playbook playbooks/p_%03d.yml\n", i)...)
		default:
			buf = append(buf, fmt.Sprintf("roles:\n  - known_role\n# {{ dyn_%d }}\n", i)...)
		}
		buf = append(buf, padding...)
		relPath := fmt.Sprintf("deploy/file_%03d.yaml", i)
		if i%3 == 2 {
			relPath = fmt.Sprintf("playbooks/p_%03d.yml", i)
		}
		if err := stream.AddFile(context.Background(), File{
			RepoID:       "repo-mem",
			RelativePath: relPath,
			Content:      string(buf),
		}); err != nil {
			t.Fatalf("AddFile(%d) error = %v", i, err)
		}
	}

	runtime.GC()
	runtime.GC()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)

	retainedDelta := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	const maxRetainedBytes = 4 << 20 // 4 MiB ceiling for 80 MiB streamed
	if retainedDelta > maxRetainedBytes {
		t.Fatalf("retained HeapAlloc delta = %d bytes after 80 MiB streamed, want <= %d (file.Content leaked)", retainedDelta, maxRetainedBytes)
	}

	rows, err := stream.Finalize(context.Background())
	if err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
}

func TestStreamAnalyzerCancellation(t *testing.T) {
	t.Parallel()

	t.Run("AddFile canceled", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		stream := NewStreamAnalyzer(Options{IncludeAmbiguous: true})
		err := stream.AddFile(ctx, File{RepoID: "r", RelativePath: "main.tf", Content: "x"})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("AddFile err = %v, want context.Canceled", err)
		}
	})

	t.Run("AddFile deadline exceeded", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		stream := NewStreamAnalyzer(Options{IncludeAmbiguous: true})
		err := stream.AddFile(ctx, File{RepoID: "r", RelativePath: "main.tf", Content: "x"})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("AddFile err = %v, want context.DeadlineExceeded", err)
		}
	})

	t.Run("Finalize canceled", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		stream := NewStreamAnalyzer(Options{IncludeAmbiguous: true})
		stream.DiscoverPath("r", "modules/a/main.tf")
		rows, err := stream.Finalize(ctx)
		if !errors.Is(err, context.Canceled) || rows != nil {
			t.Fatalf("Finalize = (%v, %v), want (nil, context.Canceled)", rows, err)
		}
	})

	t.Run("Finalize mid-flight cancel", func(t *testing.T) {
		t.Parallel()
		for _, stage := range []string{"joinReachedAnsiblePlaybooks", "classifyArtifacts"} {
			t.Run(stage, func(t *testing.T) {
				t.Parallel()
				stream := NewStreamAnalyzer(Options{IncludeAmbiguous: true})
				for i := 0; i < 200; i++ {
					stream.DiscoverPath("r", fmt.Sprintf("roles/role_%03d/tasks/main.yml", i))
					if err := stream.AddFile(context.Background(), File{
						RepoID:       "r",
						RelativePath: fmt.Sprintf("playbooks/p_%03d.yml", i),
						Content:      fmt.Sprintf("roles:\n  - role_%03d\n", i),
					}); err != nil {
						t.Fatalf("AddFile() error = %v", err)
					}
				}
				ctx := newCancelInStageContext(stage, 2)
				start := time.Now()
				rows, err := stream.Finalize(ctx)
				elapsed := time.Since(start)
				if !ctx.triggered.Load() {
					t.Fatalf("stage %s never observed cancellation", stage)
				}
				if !errors.Is(err, context.Canceled) || rows != nil {
					t.Fatalf("Finalize = (%v, %v), want (nil, context.Canceled)", rows, err)
				}
				if elapsed >= time.Second {
					t.Fatalf("Finalize cancel took %v, want < 1s", elapsed)
				}
			})
		}
	})
}

func BenchmarkStreamAnalyzer120MiB(b *testing.B) {
	filesByRepo := build120MiBFixture()
	var totalBytes int64
	for _, files := range filesByRepo {
		for _, f := range files {
			totalBytes += int64(len(f.Content))
		}
	}
	b.SetBytes(totalBytes)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, err := runStreamAnalyzer(context.Background(), filesByRepo, Options{IncludeAmbiguous: true}, false)
		if err != nil {
			b.Fatalf("runStreamAnalyzer() error = %v", err)
		}
		if len(rows) == 0 {
			b.Fatal("expected non-empty rows")
		}
	}
}

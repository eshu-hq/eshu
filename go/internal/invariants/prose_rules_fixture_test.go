// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import "testing"

func TestRawTimeSleepSeeded(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name: "clean timer and test sleep allowed",
			files: map[string]string{
				"go/internal/contract/queue/worker.go":      "package queue\n\nimport \"time\"\n\nfunc f() { _ = time.NewTimer(time.Second) }\n",
				"go/internal/contract/queue/worker_test.go": "package queue\n\nimport \"time\"\n\nfunc g() { time.Sleep(time.Millisecond) }\n",
			},
		},
		{
			name: "raw time.Sleep in prod fails",
			files: map[string]string{
				"go/internal/contract/queue/worker.go": "package queue\n\nimport \"time\"\n\nfunc f() { time.Sleep(time.Second) }\n",
			},
			want: "go/internal/contract/queue/worker.go:5 calls time.Sleep in pipeline production code",
		},
		{
			name: "aliased time.Sleep in subpackage fails",
			files: map[string]string{
				"go/internal/contract/queue/sub/worker.go": "package sub\n\nimport clk \"time\"\n\nfunc f() { clk.Sleep(clk.Second) }\n",
			},
			want: "go/internal/contract/queue/sub/worker.go:5 calls time.Sleep in pipeline production code",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := rawTimeSleepProblems(writeTree(t, tt.files), []string{"go/internal/contract/queue"})
			expect(t, got, err, tt.want)
		})
	}
}

func TestTestContextInsideCleanupSeeded(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name: "background context in cleanup and t.Context outside cleanup pass",
			files: map[string]string{
				"go/internal/pkg/a_test.go": `package pkg

import (
	"context"
	"testing"
)

func TestOK(t *testing.T) {
	_ = t.Context()
	t.Cleanup(func() { _ = context.Background() })
}
`,
			},
		},
		{
			name: "t.Context inside t.Cleanup fails",
			files: map[string]string{
				"go/internal/pkg/a_test.go": `package pkg

import "testing"

func TestBad(t *testing.T) {
	t.Cleanup(func() { _ = t.Context() })
}
`,
			},
			want: "go/internal/pkg/a_test.go:6 calls t.Context() inside t.Cleanup",
		},
		{
			name: "tb.Context inside tb.Cleanup fails",
			files: map[string]string{
				"go/internal/pkg/helper_test.go": `package pkg

import "testing"

func helper(tb testing.TB) {
	tb.Cleanup(func() {
		ctx := tb.Context()
		_ = ctx
	})
}
`,
			},
			want: "go/internal/pkg/helper_test.go:7 calls tb.Context() inside tb.Cleanup",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := testContextInsideCleanupProblems(writeTree(t, tt.files))
			expect(t, got, err, tt.want)
		})
	}
}

func TestCompatFilesSeeded(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		files   map[string]string
		allowed map[string]bool
		want    string
	}{
		{
			name: "allowlisted compat file passes",
			files: map[string]string{
				"go/internal/a/compat_old.go": "package a\n",
				"go/internal/a/normal.go":     "package a\n",
			},
			allowed: map[string]bool{"go/internal/a/compat_old.go": true},
		},
		{
			name: "new compat file fails",
			files: map[string]string{
				"go/internal/a/compat_new.go": "package a\n",
			},
			allowed: map[string]bool{},
			want:    "go/internal/a/compat_new.go: new compat_*.go file is forbidden",
		},
		{
			name: "deleted allowlisted file prompts shrink",
			files: map[string]string{
				"go/internal/a/normal.go": "package a\n",
			},
			allowed: map[string]bool{"go/internal/a/compat_retired.go": true},
			want:    "go/internal/a/compat_retired.go: allowlisted compat_*.go file no longer exists",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := compatFilesProblems(writeTree(t, tt.files), tt.allowed)
			expect(t, got, err, tt.want)
		})
	}
}

func TestStdlibShadowPackageSeeded(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		files   map[string]string
		allowed map[string]bool
		want    string
	}{
		{
			name: "non-shadowing and allowlisted packages pass",
			files: map[string]string{
				"go/internal/ordering/a.go": "package ordering\n",
				"go/pkg/log/a.go":           "package log\n",
			},
			allowed: map[string]bool{"go/pkg/log": true},
		},
		{
			name: "new stdlib shadowing package fails",
			files: map[string]string{
				"go/internal/sort/a.go": "package sort\n",
			},
			allowed: map[string]bool{},
			want:    `go/internal/sort declares package "sort", shadowing Go stdlib package "sort"`,
		},
		{
			name: "retired allowlisted package prompts shrink",
			files: map[string]string{
				"go/internal/ordering/a.go": "package ordering\n",
			},
			allowed: map[string]bool{"go/internal/oldjson": true},
			want:    "go/internal/oldjson: allowlisted stdlib-shadowing package is gone or renamed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := stdlibShadowPackageProblems(writeTree(t, tt.files), tt.allowed)
			expect(t, got, err, tt.want)
		})
	}
}

func TestOrphanedBuildTagsSeeded(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		files   map[string]string
		allowed map[string]bool
		want    string
	}{
		{
			name: "wired custom tag and standard tags pass",
			files: map[string]string{
				"go/internal/a/a.go":          "//go:build linux && custom_wired\n\npackage a\n",
				".github/workflows/check.yml": "run: go test -tags custom_wired ./...\n",
			},
			allowed: map[string]bool{},
		},
		{
			name: "orphaned custom tag fails",
			files: map[string]string{
				"go/internal/a/a.go": "//go:build forgotten_tag\n\npackage a\n",
				"Makefile":           "test:\n\tgo test ./...\n",
			},
			allowed: map[string]bool{},
			want:    `orphaned //go:build tag "forgotten_tag"`,
		},
		{
			name: "allowlisted tag that becomes wired prompts shrink",
			files: map[string]string{
				"go/internal/a/a.go": "//go:build now_wired\n\npackage a\n",
				"scripts/run.sh":     "go test -tags now_wired ./...\n",
			},
			allowed: map[string]bool{"now_wired": true},
			want:    `allowlisted orphaned //go:build tag "now_wired" is now wired or retired`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := orphanedBuildTagProblems(writeTree(t, tt.files), tt.allowed)
			expect(t, got, err, tt.want)
		})
	}
}

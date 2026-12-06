// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"testing"
)

func TestQueryWriteGraphReadErrorAllowlistSeeded(t *testing.T) {
	t.Parallel()

	cleanWrapper := "package tracing\n\nimport \"github.com/eshu-hq/eshu/go/internal/query/querycontract\"\n\nfunc wrap() { _ = querycontract.WriteGraphReadError(nil, nil, nil, \"cap\") }\n"
	cleanSibling := "package sibling\n\nimport \"github.com/eshu-hq/eshu/go/internal/query/querycontract\"\n\nfunc handle() { _ = querycontract.WriteGraphReadError(nil, nil, nil, \"cap\") }\n"
	allowlist := map[string]int{
		"go/internal/query/sibling/handler.go": 1,
	}

	tests := []struct {
		name    string
		files   map[string]string
		allowed map[string]int
		want    string
	}{
		{
			name: "clean tree passes and ignores comments strings and tests",
			files: map[string]string{
				tracingWriteGraphReadErrorWrapper:        cleanWrapper,
				"go/internal/query/sibling/handler.go":   cleanSibling,
				"go/internal/query/impact/clean.go":      "package impact\n\n// querycontract.WriteGraphReadError is gone here\nvar doc = `querycontract.WriteGraphReadError(w, r, err, cap)`\n",
				"go/internal/query/impact/clean_test.go": "package impact\n\nimport \"github.com/eshu-hq/eshu/go/internal/query/querycontract\"\n\nfunc TestOK() { _ = querycontract.WriteGraphReadError(nil, nil, nil, \"cap\") }\n",
			},
			allowed: allowlist,
		},
		{
			name: "unlisted file calling querycontract.WriteGraphReadError fails",
			files: map[string]string{
				tracingWriteGraphReadErrorWrapper:      cleanWrapper,
				"go/internal/query/sibling/handler.go": cleanSibling,
				"go/internal/query/other/handler.go":   "package other\n\nimport \"github.com/eshu-hq/eshu/go/internal/query/querycontract\"\n\nfunc f() { _ = querycontract.WriteGraphReadError(nil, nil, nil, \"cap\") }\n",
			},
			allowed: allowlist,
			want:    "outside the shrink-only allowlist",
		},
		{
			name: "unlisted sdk file calling querycontract.WriteGraphReadError fails",
			files: map[string]string{
				tracingWriteGraphReadErrorWrapper:      cleanWrapper,
				"go/internal/query/sibling/handler.go": cleanSibling,
				"sdk/go/custom/handler.go":             "package custom\n\nimport qc \"github.com/eshu-hq/eshu/go/internal/query/querycontract\"\n\nfunc f() { _ = qc.WriteGraphReadError(nil, nil, nil, \"cap\") }\n",
			},
			allowed: allowlist,
			want:    "sdk/go/custom/handler.go has 1 querycontract.WriteGraphReadError reference(s) outside the shrink-only allowlist",
		},
		{
			name: "migrated package calling querycontract.WriteGraphReadError fails",
			files: map[string]string{
				tracingWriteGraphReadErrorWrapper:      cleanWrapper,
				"go/internal/query/sibling/handler.go": cleanSibling,
				"go/internal/query/impact/leak.go":     "package impact\n\nimport \"github.com/eshu-hq/eshu/go/internal/query/querycontract\"\n\nfunc f() { _ = querycontract.WriteGraphReadError(nil, nil, nil, \"cap\") }\n",
			},
			allowed: allowlist,
			want:    "migrated query/codequery/impact packages must use tracing.WriteGraphReadError",
		},
		{
			name: "exceeding file call ceiling fails",
			files: map[string]string{
				tracingWriteGraphReadErrorWrapper:      cleanWrapper,
				"go/internal/query/sibling/handler.go": "package sibling\n\nimport \"github.com/eshu-hq/eshu/go/internal/query/querycontract\"\n\nfunc handle() {\n\t_ = querycontract.WriteGraphReadError(nil, nil, nil, \"a\")\n\t_ = querycontract.WriteGraphReadError(nil, nil, nil, \"b\")\n}\n",
			},
			allowed: allowlist,
			want:    "exceeds ceiling 1",
		},
		{
			name: "dropping below ceiling prompts shrink",
			files: map[string]string{
				tracingWriteGraphReadErrorWrapper:      cleanWrapper,
				"go/internal/query/sibling/handler.go": cleanSibling,
			},
			allowed: map[string]int{
				"go/internal/query/sibling/handler.go": 2,
			},
			want: "below ceiling 2; lower its ceiling",
		},
		{
			name: "dropping to zero prompts allowlist removal",
			files: map[string]string{
				tracingWriteGraphReadErrorWrapper:      cleanWrapper,
				"go/internal/query/sibling/handler.go": "package sibling\n",
			},
			allowed: allowlist,
			want:    "has 0 querycontract.WriteGraphReadError references (ceiling 1); remove it",
		},
		{
			name: "dot import alias is caught",
			files: map[string]string{
				tracingWriteGraphReadErrorWrapper:      cleanWrapper,
				"go/internal/query/sibling/handler.go": cleanSibling,
				"go/internal/query/codequery/dot.go":   "package codequery\n\nimport . \"github.com/eshu-hq/eshu/go/internal/query/querycontract\"\n\nfunc f() { _ = WriteGraphReadError(nil, nil, nil, \"cap\") }\n",
			},
			allowed: allowlist,
			want:    "go/internal/query/codequery/dot.go has 1 querycontract.WriteGraphReadError reference(s)",
		},
		{
			name: "wrapper count mismatch fails",
			files: map[string]string{
				tracingWriteGraphReadErrorWrapper:      "package tracing\n",
				"go/internal/query/sibling/handler.go": cleanSibling,
			},
			allowed: allowlist,
			want:    "go/internal/query/tracing/server_failure.go has 0 querycontract.WriteGraphReadError references, want exactly 1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := queryWriteGraphReadErrorProblems(writeTree(t, tt.files), tracingWriteGraphReadErrorWrapper, tt.allowed)
			expect(t, got, err, tt.want)
		})
	}
}

func TestSnapshotExportSeamPinsSeeded(t *testing.T) {
	t.Parallel()

	pinned := map[string]map[string]bool{
		"BeginReadOnlySnapshotSet":     {"go/internal/query/codetopicparallel/reader.go": true},
		"InvestigateCodeTopic":         {"go/internal/query/codequery/topic.go": true},
		"FetchCodeSurface":             {"go/internal/query/impact/prechange.go": true},
		"ErrSnapshotExportUnqualified": {"go/internal/storage/postgres/db/read.go": true},
	}
	allowlist := map[string]int{
		"go/internal/query/sibling/handler.go": 1,
	}
	baseFiles := map[string]string{
		"go/internal/query/codetopicparallel/reader.go": "package codetopicparallel\n\nfunc run(s interface{ BeginReadOnlySnapshotSet() }) { s.BeginReadOnlySnapshotSet() }\n",
		"go/internal/query/codequery/topic.go":          "package codequery\n\nfunc run(s interface{ InvestigateCodeTopic() }) { s.InvestigateCodeTopic() }\n",
		"go/internal/query/impact/prechange.go":         "package impact\n\nfunc run(s interface{ FetchCodeSurface() }) { s.FetchCodeSurface() }\n",
		"go/internal/storage/postgres/db/read.go":       "package db\n\nvar ErrSnapshotExportUnqualified = error(nil)\n",
		"go/internal/query/sibling/handler.go":          "package sibling\n",
		"go/internal/query/openapi/paths/doc.go":        "package paths\n\n// BeginReadOnlySnapshotSet InvestigateCodeTopic\nvar desc = \"FetchCodeSurface ErrSnapshotExportUnqualified\"\n",
		"go/internal/query/other/seam_test.go":          "package other\n\nfunc TestSeam(s interface{ FetchCodeSurface() }) { s.FetchCodeSurface() }\n",
	}

	cloneFiles := func(extra map[string]string) map[string]string {
		out := make(map[string]string, len(baseFiles)+len(extra))
		for k, v := range baseFiles {
			out[k] = v
		}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}

	tests := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name:  "clean tree passes and ignores comments strings and tests",
			files: baseFiles,
		},
		{
			name: "new caller of BeginReadOnlySnapshotSet fails",
			files: cloneFiles(map[string]string{
				"go/internal/query/other/caller.go": "package other\n\nfunc f(s interface{ BeginReadOnlySnapshotSet() }) { s.BeginReadOnlySnapshotSet() }\n",
			}),
			want: "declares or references BeginReadOnlySnapshotSet outside pinnedSnapshotExportSeamFiles",
		},
		{
			name: "new caller of InvestigateCodeTopic fails",
			files: cloneFiles(map[string]string{
				"go/internal/query/other/caller.go": "package other\n\nfunc f(s interface{ InvestigateCodeTopic() }) { s.InvestigateCodeTopic() }\n",
			}),
			want: "declares or references InvestigateCodeTopic outside pinnedSnapshotExportSeamFiles",
		},
		{
			name: "new caller of FetchCodeSurface fails",
			files: cloneFiles(map[string]string{
				"go/internal/query/other/caller.go": "package other\n\nfunc f(s interface{ FetchCodeSurface() }) { s.FetchCodeSurface() }\n",
			}),
			want: "declares or references FetchCodeSurface outside pinnedSnapshotExportSeamFiles",
		},
		{
			name: "new producer or reader of ErrSnapshotExportUnqualified fails",
			files: cloneFiles(map[string]string{
				"go/internal/query/other/caller.go": "package other\n\nimport \"github.com/eshu-hq/eshu/go/internal/storage/postgres/db\"\n\nvar _ = db.ErrSnapshotExportUnqualified\n",
			}),
			want: "declares or references ErrSnapshotExportUnqualified outside pinnedSnapshotExportSeamFiles",
		},
		{
			name: "allowlisted package importing codetopicparallel fails",
			files: cloneFiles(map[string]string{
				"go/internal/query/sibling/parallel.go": "package sibling\n\nimport _ \"github.com/eshu-hq/eshu/go/internal/query/codetopicparallel\"\n",
			}),
			want: "imports github.com/eshu-hq/eshu/go/internal/query/codetopicparallel in package go/internal/query/sibling which still calls querycontract.WriteGraphReadError",
		},
		{
			name: "allowlisted package referencing seam symbol fails",
			files: cloneFiles(map[string]string{
				"go/internal/query/sibling/seam.go": "package sibling\n\nfunc f(s interface{ InvestigateCodeTopic() }) { s.InvestigateCodeTopic() }\n",
			}),
			want: "references InvestigateCodeTopic in package go/internal/query/sibling which still calls querycontract.WriteGraphReadError",
		},
		{
			name: "stale pin fails when pinned file drops symbol",
			files: cloneFiles(map[string]string{
				"go/internal/query/impact/prechange.go": "package impact\n\nfunc run() {}\n",
			}),
			want: "go/internal/query/impact/prechange.go no longer declares or references pinned symbol FetchCodeSurface",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := snapshotExportSeamProblems(writeTree(t, tt.files), pinned, allowlist)
			expect(t, got, err, tt.want)
		})
	}
}

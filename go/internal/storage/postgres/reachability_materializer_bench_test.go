// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/iacreachability"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

// buildScaledIaCCorpus builds repoCount repositories with one artifact per
// IaC family each, padded to roughly 1 KiB per file, so the streaming and
// in-memory materializer paths can be compared on the same corpus shape a
// hosted corpus presents.
func buildScaledIaCCorpus(repoCount int) []iacreachability.File {
	padding := strings.Repeat("# steady benchmark padding token line\n", 28)
	var files []iacreachability.File
	for i := 0; i < repoCount; i++ {
		repoID := fmt.Sprintf("repo-%03d", i)
		files = append(files,
			iacreachability.File{RepoID: repoID, RelativePath: "modules/vpc/main.tf", Content: `resource "aws_vpc" "main" {}` + "\n" + padding},
			iacreachability.File{RepoID: repoID, RelativePath: "modules/orphan/main.tf", Content: `resource "aws_s3_bucket" "x" {}` + "\n" + padding},
			iacreachability.File{RepoID: repoID, RelativePath: "stacks/main.tf", Content: "module \"vpc\" {\n  source = \"../modules/vpc\"\n}\n" + padding},
			iacreachability.File{RepoID: repoID, RelativePath: "charts/app/Chart.yaml", Content: "name: app\n" + padding},
			iacreachability.File{RepoID: repoID, RelativePath: "deploy/apps.yaml", Content: "path: charts/app\n" + padding},
			iacreachability.File{RepoID: repoID, RelativePath: "compose.yaml", Content: "services:\n  api:\n    image: api\n  dead_svc:\n    image: dead\n" + padding},
			iacreachability.File{RepoID: repoID, RelativePath: "ci/Jenkinsfile", Content: "sh 'docker compose up -d api'\n" + padding},
			iacreachability.File{RepoID: repoID, RelativePath: "base/kustomization.yaml", Content: "resources:\n  - deploy.yaml\n" + padding},
			iacreachability.File{RepoID: repoID, RelativePath: "overlays/prod/kustomization.yaml", Content: "resources:\n  - ../../base\n" + padding},
		)
	}
	return files
}

// scaledIaCResponses stages the three response row sets once; each
// benchmark iteration wraps them in a fresh ExecQueryer (the fake hands
// out a copy of each Rows, so the shared Data is never advanced).
func scaledIaCResponses(files []iacreachability.File) []fake.Rows {
	var generations [][]any
	seenGen := map[string]struct{}{}
	var paths [][]any
	for _, f := range files {
		if _, ok := seenGen[f.RepoID]; !ok {
			seenGen[f.RepoID] = struct{}{}
			generations = append(generations, []any{f.RepoID, "scope-" + f.RepoID, "gen-" + f.RepoID})
		}
		paths = append(paths, []any{f.RepoID, f.RelativePath})
	}
	ordered := append([]iacreachability.File(nil), files...)
	sort.SliceStable(ordered, func(i, j int) bool {
		iCompose, jCompose := iacreachability.IsComposePath(ordered[i].RelativePath), iacreachability.IsComposePath(ordered[j].RelativePath)
		if iCompose != jCompose {
			return iCompose
		}
		return false
	})
	var contents [][]any
	for _, f := range ordered {
		contents = append(contents, []any{f.RepoID, f.RelativePath, f.Content})
	}
	return []fake.Rows{{Data: generations}, {Data: paths}, {Data: contents}}
}

// BenchmarkMaterializeIaCReachabilityStreaming measures the production
// streaming path: two SQL passes through StreamAnalyzer, retaining no file
// bodies across rows.
func BenchmarkMaterializeIaCReachabilityStreaming(b *testing.B) {
	files := buildScaledIaCCorpus(30)
	var totalBytes int64
	for _, f := range files {
		totalBytes += int64(len(f.Content))
	}
	responses := scaledIaCResponses(files)
	b.SetBytes(totalBytes)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		store := postgres.NewIngestionStore(&fake.ExecQueryer{QueryResponses: responses})
		store.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
		if err := store.MaterializeIaCReachability(context.Background(), nil, nil); err != nil {
			b.Fatalf("MaterializeIaCReachability() error = %v", err)
		}
	}
}

// BenchmarkAnalyzeContextBaseline measures the pre-streaming production
// shape: every file body is first retained in a filesByRepo map, then the
// whole map is analyzed in memory. B/op here counts total bytes allocated,
// not peak retained heap: the retention difference between the two shapes
// is pinned by TestMaterializeIaCReachabilityStreamingRetainsNoFileContent,
// while the streaming benchmark additionally includes the fake-DB row
// scans and the iac_reachability_rows Upsert serialization.
func BenchmarkAnalyzeContextBaseline(b *testing.B) {
	files := buildScaledIaCCorpus(30)
	var totalBytes int64
	for _, f := range files {
		totalBytes += int64(len(f.Content))
	}
	b.SetBytes(totalBytes)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		filesByRepo := make(map[string][]iacreachability.File)
		for _, f := range files {
			filesByRepo[f.RepoID] = append(filesByRepo[f.RepoID], f)
		}
		rows, err := iacreachability.AnalyzeContext(context.Background(), filesByRepo, iacreachability.Options{IncludeAmbiguous: true})
		if err != nil {
			b.Fatalf("AnalyzeContext() error = %v", err)
		}
		if len(rows) == 0 {
			b.Fatal("AnalyzeContext() returned no rows")
		}
	}
}

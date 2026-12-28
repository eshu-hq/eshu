// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/iacreachability"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

// buildIaCParityCorpus is the multi-family corpus shared by the streaming
// parity test and the before/after benchmarks: Terraform, Helm, Ansible,
// Kustomize, Compose (including a Compose file that itself issues
// `docker compose` for a service defined in a later Compose file), and a
// cross-repo ArgoCD ApplicationSet reaching a Kustomize overlay.
func buildIaCParityCorpus() map[string][]iacreachability.File {
	return map[string][]iacreachability.File{
		"repository:r_tf": {
			{RepoID: "repository:r_tf", RelativePath: "modules/vpc/main.tf", Content: `resource "aws_vpc" "main" {}`},
			{RepoID: "repository:r_tf", RelativePath: "modules/orphan/main.tf", Content: `resource "aws_s3_bucket" "x" {}`},
			{RepoID: "repository:r_tf", RelativePath: "stacks/main.tf", Content: "module \"vpc\" {\n  source = \"../modules/vpc\"\n}\n"},
		},
		"repository:r_helm": {
			{RepoID: "repository:r_helm", RelativePath: "charts/app/Chart.yaml", Content: "name: app\n"},
			{RepoID: "repository:r_helm", RelativePath: "charts/dead/Chart.yaml", Content: "name: dead\n"},
			{RepoID: "repository:r_helm", RelativePath: "deploy/apps.yaml", Content: "path: charts/app\n"},
		},
		"repository:r_ansible": {
			{RepoID: "repository:r_ansible", RelativePath: "playbooks/deploy.yml", Content: "roles:\n  - web_tier\n"},
			{RepoID: "repository:r_ansible", RelativePath: "roles/web_tier/tasks/main.yml", Content: "- debug: msg=web\n"},
			{RepoID: "repository:r_ansible", RelativePath: "roles/dead_role/tasks/main.yml", Content: "- debug: msg=dead\n"},
			{RepoID: "repository:r_ansible", RelativePath: "workflows/ops.yml", Content: "run: ansible-playbook playbooks/deploy.yml\n"},
		},
		"repository:r_compose": {
			{RepoID: "repository:r_compose", RelativePath: "a/compose.yaml", Content: "services:\n  api:\n    image: api\n# docker compose up -d cross_svc\n"},
			{RepoID: "repository:r_compose", RelativePath: "ci/Jenkinsfile", Content: "sh 'docker compose up -d api'\n"},
			{RepoID: "repository:r_compose", RelativePath: "z/docker-compose.yml", Content: "services:\n  cross_svc:\n    image: cross\n  dead_svc:\n    image: dead\n"},
		},
		"repository:r_control": {
			{RepoID: "repository:r_control", RelativePath: "appsets/addons.yaml", Content: `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
metadata:
  name: cluster-addons
spec:
  generators:
    - git:
        repoURL: https://github.com/example-org/cluster-addons.git
        directories:
          - path: addons/prod/*
  template:
    spec:
      source:
        repoURL: https://github.com/example-org/cluster-addons.git
        path: '{{path}}'
`},
		},
		"repository:r_target": {
			{RepoID: "repository:r_target", RelativePath: "addons/prod/ingress/kustomization.yaml", Content: "resources:\n  - deployment.yaml\n"},
			{RepoID: "repository:r_target", RelativePath: "addons/staging/orphan/kustomization.yaml", Content: "resources:\n  - deployment.yaml\n"},
		},
	}
}

func iaCParityGenerations() [][]any {
	return [][]any{
		{"repository:r_ansible", "scope-ansible", "gen-ansible"},
		{"repository:r_compose", "scope-compose", "gen-compose"},
		{"repository:r_control", "scope-control", "gen-control"},
		{"repository:r_helm", "scope-helm", "gen-helm"},
		{"repository:r_target", "scope-target", "gen-target"},
		{"repository:r_tf", "scope-tf", "gen-tf"},
	}
}

func iaCParityRepoMetadata() map[string]iacreachability.RepoMetadata {
	return map[string]iacreachability.RepoMetadata{
		"repository:r_control": {Name: "gitops-control", RepoSlug: "example-org/gitops-control", RemoteURL: "https://github.com/example-org/gitops-control.git"},
		"repository:r_target":  {Name: "cluster-addons", RepoSlug: "example-org/cluster-addons", RemoteURL: "https://github.com/example-org/cluster-addons.git"},
	}
}

// iaCParityFakeDB stages the four-query streaming sequence for corpus:
// active generations, path-only Pass 1, Compose-first content Pass 2, and
// (when metadata is non-nil) the repository-metadata load.
func iaCParityFakeDB(corpus map[string][]iacreachability.File) *fake.ExecQueryer {
	repoIDs := make([]string, 0, len(corpus))
	for repoID := range corpus {
		repoIDs = append(repoIDs, repoID)
	}
	sort.Strings(repoIDs)

	var paths [][]any
	var contents []iacreachability.File
	for _, repoID := range repoIDs {
		files := append([]iacreachability.File(nil), corpus[repoID]...)
		sort.Slice(files, func(i, j int) bool { return files[i].RelativePath < files[j].RelativePath })
		for _, f := range files {
			paths = append(paths, []any{f.RepoID, f.RelativePath})
			contents = append(contents, f)
		}
	}
	sort.SliceStable(contents, func(i, j int) bool {
		iCompose, jCompose := iacreachability.IsComposePath(contents[i].RelativePath), iacreachability.IsComposePath(contents[j].RelativePath)
		if iCompose != jCompose {
			return iCompose
		}
		return false
	})
	var contentRows [][]any
	for _, f := range contents {
		contentRows = append(contentRows, []any{f.RepoID, f.RelativePath, f.Content})
	}

	responses := []fake.Rows{
		{Data: iaCParityGenerations()},
		{Data: paths},
		{Data: contentRows},
	}
	metadata := iaCParityRepoMetadata()
	var metadataRows [][]any
	for _, repoID := range repoIDs {
		if m, ok := metadata[repoID]; ok {
			metadataRows = append(metadataRows, []any{repoID, m.Name, m.RepoSlug, m.RemoteURL})
		}
	}
	if len(metadataRows) > 0 {
		responses = append(responses, fake.Rows{Data: metadataRows})
	}
	return &fake.ExecQueryer{QueryResponses: responses}
}

type materializedIaCRow struct {
	RepoID, Family, ArtifactPath, ArtifactName, Reachability, Finding string
	Confidence                                                        float64
	Evidence                                                          []string
}

func materializedIaCRowsFromExecs(t *testing.T, execs []fake.ExecCall) []materializedIaCRow {
	t.Helper()
	var out []materializedIaCRow
	for _, execCall := range execs {
		if !strings.Contains(execCall.Query, "INSERT INTO iac_reachability_rows") {
			continue
		}
		const columnsPerRow = 13
		for i := 0; i < len(execCall.Args); i += columnsPerRow {
			var ev []string
			if raw, ok := execCall.Args[i+9].([]byte); ok {
				if err := json.Unmarshal(raw, &ev); err != nil {
					t.Fatalf("decode evidence: %v", err)
				}
			}
			sort.Strings(ev)
			out = append(out, materializedIaCRow{
				RepoID: execCall.Args[i+2].(string), Family: execCall.Args[i+3].(string),
				ArtifactPath: execCall.Args[i+4].(string), ArtifactName: execCall.Args[i+5].(string),
				Reachability: execCall.Args[i+6].(string), Finding: execCall.Args[i+7].(string),
				Confidence: execCall.Args[i+8].(float64), Evidence: ev,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].RepoID+"/"+out[i].Family+"/"+out[i].ArtifactPath < out[j].RepoID+"/"+out[j].Family+"/"+out[j].ArtifactPath
	})
	return out
}

// TestMaterializeIaCReachabilityStreamingMatchesAnalyzeContext proves the
// streaming materializer writes exactly the rows the in-memory
// AnalyzeContext produces for the same multi-family corpus, including the
// deferred Compose self-reference and the cross-repo ArgoCD overlay.
func TestMaterializeIaCReachabilityStreamingMatchesAnalyzeContext(t *testing.T) {
	t.Parallel()

	corpus := buildIaCParityCorpus()
	wantRows, err := iacreachability.AnalyzeContext(context.Background(), corpus, iacreachability.Options{
		IncludeAmbiguous: true,
		Repos:            iaCParityRepoMetadata(),
	})
	if err != nil {
		t.Fatalf("AnalyzeContext() error = %v", err)
	}
	if len(wantRows) == 0 {
		t.Fatal("AnalyzeContext() returned no rows for the parity corpus")
	}

	database := iaCParityFakeDB(corpus)
	store := postgres.NewIngestionStore(database)
	store.Now = func() time.Time { return time.Date(2026, time.May, 2, 10, 0, 0, 0, time.UTC) }
	if err := store.MaterializeIaCReachability(context.Background(), nil, nil); err != nil {
		t.Fatalf("MaterializeIaCReachability() error = %v", err)
	}
	if got, want := len(database.Queries), 4; got != want {
		t.Fatalf("query count = %d, want %d (generations + paths + contents + repo metadata)", got, want)
	}

	var want []materializedIaCRow
	for _, row := range wantRows {
		ev := append([]string(nil), row.Evidence...)
		sort.Strings(ev)
		want = append(want, materializedIaCRow{
			RepoID: row.RepoID, Family: row.Family, ArtifactPath: row.ArtifactPath,
			ArtifactName: row.ArtifactName, Reachability: string(row.Reachability),
			Finding: string(row.Finding), Confidence: row.Confidence, Evidence: ev,
		})
	}
	sort.Slice(want, func(i, j int) bool {
		return want[i].RepoID+"/"+want[i].Family+"/"+want[i].ArtifactPath < want[j].RepoID+"/"+want[j].Family+"/"+want[j].ArtifactPath
	})

	got := materializedIaCRowsFromExecs(t, database.Execs)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("streaming rows != AnalyzeContext rows:\ngot:  %#v\nwant: %#v", got, want)
	}

	byKey := map[string]materializedIaCRow{}
	for _, row := range got {
		byKey[row.Family+":"+row.ArtifactPath] = row
	}
	if row := byKey["compose:services/cross_svc"]; row.Reachability != "used" {
		t.Fatalf("cross_svc reachability = %q, want used (deferred Compose self-reference): %#v", row.Reachability, row)
	}
	if row := byKey["kustomize:addons/prod/ingress"]; row.Reachability != "used" {
		t.Fatalf("cross-repo overlay reachability = %q, want used: %#v", row.Reachability, row)
	}
}

// generatingIaCDB serves the materializer's three reads with file bodies
// generated fresh inside Scan, so nothing but the materializer itself can
// retain a body after its row is scanned. It records live heap at the last
// content row, while the pass is still running.
type generatingIaCDB struct {
	fileCount  int
	padding    string
	heapAtLast int64
	execRows   int
}

func (g *generatingIaCDB) ExecContext(_ context.Context, _ string, args ...any) (sql.Result, error) {
	g.execRows += len(args) / 13
	return fake.Result{}, nil
}

func (g *generatingIaCDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	switch {
	case !strings.Contains(query, "FROM content_files"):
		return &fake.Rows{Data: [][]any{{"repo-mem", "scope-mem", "gen-mem"}}}, nil
	case !strings.Contains(query, ", content"):
		data := [][]any{{"repo-mem", "modules/known/main.tf"}}
		for i := 0; i < g.fileCount; i++ {
			data = append(data, []any{"repo-mem", fmt.Sprintf("stacks/file_%03d.tf", i)})
		}
		return &fake.Rows{Data: data}, nil
	default:
		return &generatingContentRows{db: g, total: g.fileCount + 1, index: -1}, nil
	}
}

type generatingContentRows struct {
	db    *generatingIaCDB
	total int
	index int
}

func (r *generatingContentRows) Next() bool {
	r.index++
	return r.index < r.total
}

func (r *generatingContentRows) Scan(dest ...any) error {
	if len(dest) != 3 {
		return fmt.Errorf("scan destinations = %d, want 3", len(dest))
	}
	repo, path, content := dest[0].(*string), dest[1].(*string), dest[2].(*string)
	*repo = "repo-mem"
	if r.index == 0 {
		*path = "modules/known/main.tf"
		*content = `resource "null_resource" "known" {}` + "\n"
		return nil
	}
	if r.index == r.total-1 {
		runtime.GC()
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		r.db.heapAtLast = int64(mem.HeapAlloc)
	}
	*path = fmt.Sprintf("stacks/file_%03d.tf", r.index-1)
	var b strings.Builder
	b.Grow(len(r.db.padding) + 64)
	b.WriteString("module \"known\" {\n  source = \"../modules/known\"\n}\n")
	b.WriteString(r.db.padding)
	*content = b.String()
	return nil
}

func (r *generatingContentRows) Err() error   { return nil }
func (r *generatingContentRows) Close() error { return nil }

// TestMaterializeIaCReachabilityStreamingRetainsNoFileContent streams about
// 25 MiB of generated file bodies through the production materializer and
// asserts live heap near the end of the pass stays far below the streamed
// total. Not parallel: it measures process heap.
func TestMaterializeIaCReachabilityStreamingRetainsNoFileContent(t *testing.T) {
	const (
		fileCount = 100
		fileSize  = 256 << 10
	)
	generating := &generatingIaCDB{
		fileCount: fileCount,
		padding:   strings.Repeat("# steady padding token line for retention proof\n", fileSize/47),
	}
	store := postgres.NewIngestionStore(generating)

	runtime.GC()
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)

	if err := store.MaterializeIaCReachability(context.Background(), nil, nil); err != nil {
		t.Fatalf("MaterializeIaCReachability() error = %v", err)
	}
	if generating.execRows != 1 {
		t.Fatalf("materialized rows = %d, want 1 (modules/known)", generating.execRows)
	}
	if generating.heapAtLast == 0 {
		t.Fatal("heap at last content row was never sampled")
	}
	streamed := int64(fileCount * len(generating.padding))
	retained := generating.heapAtLast - int64(before.HeapAlloc)
	if maxRetained := streamed / 4; retained > maxRetained {
		t.Fatalf("live heap grew %d bytes while streaming %d content bytes, want <= %d (file bodies retained)", retained, streamed, maxRetained)
	}
}

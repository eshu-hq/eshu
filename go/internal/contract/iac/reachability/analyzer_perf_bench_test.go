// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iacreachability

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

const (
	benchRepoCount    = 3
	benchFilesPerRepo = 10000
	benchFileBytes    = 4096
)

func padContentToSize(prefix, line string, target int) string {
	if len(prefix) >= target {
		return prefix[:target]
	}
	var b strings.Builder
	b.Grow(target)
	b.WriteString(prefix)
	for b.Len()+len(line) <= target {
		b.WriteString(line)
	}
	if rem := target - b.Len(); rem > 0 {
		b.WriteString(strings.Repeat("#", rem))
	}
	return b.String()
}

// build120MiBFixture builds the #12145 representative corpus:
// 3 repositories x 10,000 files x 4 KiB (~120 MiB) spanning all 5 IaC families.
func build120MiBFixture() map[string][]File {
	tfPadLine := "resource \"aws_ssm_parameter\" \"cfg\" { name = \"/app/config\" type = \"String\" value = \"enabled\" }\n"
	yamlPadLine := "    - name: config-entry\n      value: \"steady-state-configuration-value-for-workload\"\n"

	tfGeneric := padContentToSize("# terraform workload config\n", tfPadLine, benchFileBytes)
	yamlGeneric := padContentToSize("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: app-config\ndata:\n  items:\n", yamlPadLine, benchFileBytes)

	filesByRepo := make(map[string][]File, benchRepoCount)
	for r := 0; r < benchRepoCount; r++ {
		repoID := fmt.Sprintf("repo-%d", r)
		files := make([]File, 0, benchFilesPerRepo)
		for i := 0; i < benchFilesPerRepo; i++ {
			switch {
			case i < 20:
				files = append(files, File{
					RepoID:       repoID,
					RelativePath: fmt.Sprintf("modules/mod-%d-%d/main.tf", r, i),
					Content:      tfGeneric,
				})
			case i < 30:
				idx := i - 20
				prefix := fmt.Sprintf("module \"m_%d\" {\n  source = \"../repo-%d/modules/mod-%d-%d\"\n}\n", idx, r, r, idx)
				if idx == 9 {
					prefix = fmt.Sprintf("module \"dyn\" {\n  source = \"../repo-%d/modules/${var.mod_name}\"\n}\nvariable \"mod_name\" {\n  default = \"mod-%d-10\"\n}\n", r, r)
				}
				files = append(files, File{
					RepoID:       repoID,
					RelativePath: fmt.Sprintf("stacks/stack-%d/main.tf", idx),
					Content:      padContentToSize(prefix, tfPadLine, benchFileBytes),
				})
			case i < 50:
				idx := i - 30
				files = append(files, File{
					RepoID:       repoID,
					RelativePath: fmt.Sprintf("charts/chart-%d-%d/Chart.yaml", r, idx),
					Content:      padContentToSize(fmt.Sprintf("apiVersion: v2\nname: chart-%d-%d\n", r, idx), yamlPadLine, benchFileBytes),
				})
			case i < 60:
				idx := i - 50
				prefix := fmt.Sprintf("path: charts/chart-%d-%d\n", r, idx)
				if idx == 9 {
					prefix = fmt.Sprintf("path: \"charts/{{chart}}\"\n- chart: chart-%d-10\n", r)
				}
				files = append(files, File{
					RepoID:       repoID,
					RelativePath: fmt.Sprintf("argocd/helm-%d.yaml", idx),
					Content:      padContentToSize(prefix, yamlPadLine, benchFileBytes),
				})
			case i < 80:
				idx := i - 60
				files = append(files, File{
					RepoID:       repoID,
					RelativePath: fmt.Sprintf("roles/role_%d_%d/tasks/main.yml", r, idx),
					Content:      yamlGeneric,
				})
			case i < 85:
				idx := i - 80
				prefix := fmt.Sprintf("roles:\n  - role_%d_%d\n", r, idx)
				if idx == 4 {
					prefix = fmt.Sprintf("roles:\n  - \"{{ selected_role }}\"\nvars:\n  selected_role: role_%d_5\n", r)
				}
				files = append(files, File{
					RepoID:       repoID,
					RelativePath: fmt.Sprintf("playbooks/site-%d.yml", idx),
					Content:      padContentToSize(prefix, yamlPadLine, benchFileBytes),
				})
			case i < 90:
				idx := i - 85
				prefix := fmt.Sprintf("steps:\n  - run: ansible-playbook playbooks/site-%d.yml\n", idx)
				files = append(files, File{
					RepoID:       repoID,
					RelativePath: fmt.Sprintf(".github/workflows/ansible-%d.yaml", idx),
					Content:      padContentToSize(prefix, yamlPadLine, benchFileBytes),
				})
			case i < 110:
				idx := i - 90
				prefix := fmt.Sprintf("resources:\n  - ../../base/overlay-%d-%d\n", r, idx)
				files = append(files, File{
					RepoID:       repoID,
					RelativePath: fmt.Sprintf("base/overlay-%d-%d/kustomization.yaml", r, idx),
					Content:      padContentToSize(prefix, yamlPadLine, benchFileBytes),
				})
			case i < 120:
				idx := i - 110
				prefix := fmt.Sprintf("path: base/overlay-%d-%d\n", r, idx)
				if idx == 9 {
					prefix = fmt.Sprintf("path: \"base/{{overlay}}\"\n- overlay: overlay-%d-10\n", r)
				}
				files = append(files, File{
					RepoID:       repoID,
					RelativePath: fmt.Sprintf("argocd/kustomize-%d.yaml", idx),
					Content:      padContentToSize(prefix, yamlPadLine, benchFileBytes),
				})
			case i == 120:
				prefix := fmt.Sprintf("services:\n  api-%d:\n    image: app:1\n  worker-%d:\n    image: app:1\n  orphan-%d:\n    image: app:1\n  dyn-%d:\n    image: app:1\n", r, r, r, r)
				files = append(files, File{
					RepoID:       repoID,
					RelativePath: "compose.yaml",
					Content:      prefix,
				})
			case i == 121:
				prefix := fmt.Sprintf("steps:\n  - run: docker compose -f compose.yaml up -d api-%d worker-%d\n  - run: docker compose -f compose.yaml up -d ${SVC}\nenv:\n  SVC: dyn-%d\n", r, r, r)
				files = append(files, File{
					RepoID:       repoID,
					RelativePath: ".github/workflows/compose.yaml",
					Content:      padContentToSize(prefix, yamlPadLine, benchFileBytes),
				})
			case i%3 == 0:
				files = append(files, File{
					RepoID:       repoID,
					RelativePath: fmt.Sprintf("infra/service-%05d/main.tf", i),
					Content:      tfGeneric,
				})
			default:
				files = append(files, File{
					RepoID:       repoID,
					RelativePath: fmt.Sprintf("deploy/manifests/service-%05d.yaml", i),
					Content:      yamlGeneric,
				})
			}
		}
		filesByRepo[repoID] = files
	}
	return filesByRepo
}

func BenchmarkAnalyze120MiB(b *testing.B) {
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
		rows, err := AnalyzeContext(context.Background(), filesByRepo, Options{IncludeAmbiguous: true})
		if err != nil {
			b.Fatalf("AnalyzeContext returned error: %v", err)
		}
		if len(rows) == 0 {
			b.Fatal("expected non-empty rows")
		}
	}
}

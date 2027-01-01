// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type prManagementStep struct {
	Name string            `yaml:"name"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	With map[string]string `yaml:"with"`
}

type prManagementWorkflow struct {
	On          map[string]any `yaml:"on"`
	Permissions map[string]any `yaml:"permissions"`
	Jobs        map[string]struct {
		Permissions map[string]string  `yaml:"permissions"`
		Steps       []prManagementStep `yaml:"steps"`
	} `yaml:"jobs"`
}

var (
	prMgmtSHAPinRe      = regexp.MustCompile(`^[^@]+@[0-9a-f]{40}$`)
	prMgmtTypesRe       = regexp.MustCompile(`const conventionalTitle = /\^\(([^)]+)\)\(`)
	prMgmtRequiredTypes = []string{
		"feat", "fix", "docs", "style", "refactor",
		"perf", "test", "build", "ci", "chore", "revert",
	}
)

// checkPRManagementWorkflow pins the metadata-only pull_request_target
// invariants for .github/workflows/pr-management.yml: zero checkout, zero run
// steps, empty top-level permissions, least-privilege job permissions, 40-hex
// SHA-pinned actions, bot ownership check on marker comments, and idempotent
// 422 tolerance on concurrent label creation.
func checkPRManagementWorkflow(raw []byte) string {
	var wf prManagementWorkflow
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		return err.Error()
	}
	if len(wf.On) != 1 {
		return "pr-management.yml must declare exactly one trigger: pull_request_target"
	}
	prt, ok := wf.On["pull_request_target"].(map[string]any)
	if !ok {
		return "pr-management.yml must trigger only on pull_request_target"
	}
	rawTypes, _ := prt["types"].([]any)
	gotTypes := make([]string, 0, len(rawTypes))
	for _, t := range rawTypes {
		if s, ok := t.(string); ok {
			gotTypes = append(gotTypes, s)
		}
	}
	wantTypes := []string{"opened", "edited", "reopened"}
	if !slices.Equal(gotTypes, wantTypes) {
		return "pull_request_target types must be exactly [opened, edited, reopened]"
	}
	if len(wf.Permissions) != 0 {
		return "workflow-level permissions must remain empty"
	}
	if len(wf.Jobs) != 1 {
		return "pr-management.yml must contain exactly one job (triage)"
	}
	job, ok := wf.Jobs["triage"]
	if !ok {
		return "pr-management.yml must define the triage job"
	}
	if len(job.Permissions) != 2 ||
		job.Permissions["pull-requests"] != "write" ||
		job.Permissions["issues"] != "write" {
		return "triage job permissions must be exactly {pull-requests: write, issues: write}"
	}
	if len(job.Steps) == 0 {
		return "triage job must define at least one step"
	}
	foundScript := false
	for _, step := range job.Steps {
		if strings.TrimSpace(step.Run) != "" {
			return "pr-management.yml must never execute shell run: steps under pull_request_target"
		}
		if strings.Contains(step.Uses, "actions/checkout") {
			return "pr-management.yml must never use actions/checkout under pull_request_target"
		}
		if !prMgmtSHAPinRe.MatchString(step.Uses) {
			return "every step uses: must be pinned to a 40-hex commit SHA, got " + step.Uses
		}
		if strings.HasPrefix(step.Uses, "actions/github-script@") {
			foundScript = true
			script := step.With["script"]
			if strings.Contains(script, "${{") {
				return "github-script body must never interpolate ${{ expressions under pull_request_target"
			}
			if !strings.Contains(script, "comment.user.type === 'Bot'") ||
				!strings.Contains(script, "comment.user.login === 'github-actions[bot]'") {
				return "marker comment lookup must verify github-actions[bot] ownership"
			}
			if !strings.Contains(script, "createError.status !== 422") {
				return "createLabel must tolerate concurrent 422 already_exists responses"
			}
			if !strings.Contains(script, "core.warning(") {
				return "returning-contributor lookup must warn non-fatally on API errors"
			}
			m := prMgmtTypesRe.FindStringSubmatch(script)
			if len(m) != 2 {
				return "conventionalTitle regex missing from github-script body"
			}
			if !slices.Equal(strings.Split(m[1], "|"), prMgmtRequiredTypes) {
				return "conventionalTitle types drifted from required list: " + m[1]
			}
		}
	}
	if !foundScript {
		return "triage job must use actions/github-script"
	}
	return ""
}

func TestPRManagementWorkflowWiring(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..", "..")
	wfPath := filepath.Join(root, ".github", "workflows", "pr-management.yml")
	raw, err := os.ReadFile(wfPath)
	if err != nil {
		t.Fatalf("read %s: %v", wfPath, err)
	}
	if msg := checkPRManagementWorkflow(raw); msg != "" {
		t.Fatalf("real pr-management.yml failed guard: %s", msg)
	}

	text := string(raw)
	cases := []struct {
		name   string
		mutate func(string) string
		want   string
	}{
		{
			name: "rejects actions/checkout injection",
			mutate: func(s string) string {
				return strings.Replace(s, "steps:\n", "steps:\n      - uses: actions/checkout@1111111111111111111111111111111111111111\n", 1)
			},
			want: "actions/checkout",
		},
		{
			name: "rejects shell run step injection",
			mutate: func(s string) string {
				return strings.Replace(s, "steps:\n", "steps:\n      - run: echo untrusted\n", 1)
			},
			want: "run:",
		},
		{
			name: "rejects contents write permission escalation",
			mutate: func(s string) string {
				return strings.Replace(s, "issues: write", "issues: write\n      contents: write", 1)
			},
			want: "triage job permissions",
		},
		{
			name: "rejects unpinned action tag",
			mutate: func(s string) string {
				return strings.Replace(s, "actions/github-script@3a2844b7e9c422d3c10d287c895573f7108da1b3", "actions/github-script@v9", 1)
			},
			want: "40-hex commit SHA",
		},
		{
			name: "rejects missing bot marker ownership check",
			mutate: func(s string) string {
				return strings.Replace(s, "comment.user.login === 'github-actions[bot]' &&", "", 1)
			},
			want: "github-actions[bot] ownership",
		},
		{
			name: "rejects missing concurrent 422 tolerance",
			mutate: func(s string) string {
				return strings.Replace(s, "createError.status !== 422", "createError.status !== 500", 1)
			},
			want: "422 already_exists",
		},
		{
			name: "rejects expression interpolation inside github-script body",
			mutate: func(s string) string {
				return strings.Replace(s, "const title = pr.title || '';", "const title = '${{ github.event.pull_request.title }}';", 1)
			},
			want: "interpolate ${{ expressions",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mutated := tc.mutate(text)
			if mutated == text {
				t.Fatalf("mutation %q did not change workflow text", tc.name)
			}
			got := checkPRManagementWorkflow([]byte(mutated))
			if !strings.Contains(got, tc.want) {
				t.Fatalf("checkPRManagementWorkflow(%s) = %q, want substring %q", tc.name, got, tc.want)
			}
		})
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

var queueWorkflowFiles = []string{
	"docker-publish.yml",
	"e2e-tests.yml",
	"golden-corpus-gate.yml",
	"ifa-determinism-gate.yml",
	"live-backend-tests.yml",
	"live-postgres-readiness.yml",
	"static-contract-gates.yml",
	"test.yml",
}

// Queue-path jobs carry no Docker Hub login step: every queue-path image
// resolves to a GHCR digest in specs/ci-images.v1.json, so a login only
// spends shared-runner pulls against the anonymous limit (#7886). This test
// pins the invariant for all eight workflows that carried one (frontend.yml
// left with the eshu-website/eshu-console extraction, and
// read-api-latency-gate.yml retired with the D13 removal); the readiness
// split test additionally pins the live job's shape.
func TestQueueWorkflowsCarryNoDockerHubLogin(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..", "..")
	for _, file := range queueWorkflowFiles {
		raw, err := os.ReadFile(filepath.Join(root, ".github", "workflows", file))
		if err != nil {
			t.Fatal(err)
		}
		var parsed loginSweepWorkflow
		if err := yaml.Unmarshal(raw, &parsed); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		for name, job := range parsed.Jobs {
			if _, ok := job.Env["DOCKERHUB_LOGIN_ENABLED"]; ok {
				t.Errorf("%s job %s carries a Docker Hub login flag", file, name)
			}
			for _, step := range job.Steps {
				if isDockerHubLoginStep(step.Uses, step.With) {
					t.Errorf("%s job %s logs in to Docker Hub", file, name)
				}
			}
		}
	}
}

// All workflow job container: (scalar or mapping image:) and
// services.<svc>.image references across .github/workflows/*.yml must carry an
// explicit non-Docker-Hub registry host (such as ghcr.io) so shared-runner
// pulls never fall back to Docker Hub (#13373).
func TestQueueWorkflowsUseNonDockerHubImages(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..", "..")
	workflowDir := filepath.Join(root, ".github", "workflows")
	entries, err := os.ReadDir(workflowDir)
	if err != nil {
		t.Fatal(err)
	}
	totalChecked := 0
	for _, entry := range entries {
		if entry.IsDir() || (!strings.HasSuffix(entry.Name(), ".yml") && !strings.HasSuffix(entry.Name(), ".yaml")) {
			continue
		}
		file := entry.Name()
		raw, err := os.ReadFile(filepath.Join(workflowDir, file))
		if err != nil {
			t.Fatal(err)
		}
		checked, findings, err := checkQueueWorkflowImages(file, raw)
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		totalChecked += checked
		for _, finding := range findings {
			t.Error(finding)
		}
	}
	if totalChecked < 14 {
		t.Fatalf("expected at least 14 live container/service images across .github/workflows, checked %d", totalChecked)
	}

	t.Run("synthetic", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name        string
			yaml        string
			wantFinding bool
		}{
			{"string container on ghcr passes", "jobs:\n  gate:\n    container: ghcr.io/eshu-hq/ci-tools@sha256:abc\n", false},
			{"mapping container on ghcr passes", "jobs:\n  gate:\n    container:\n      image: ghcr.io/eshu-hq/ci-tools@sha256:abc\n      options: --user 1001\n", false},
			{"service image on ghcr passes", "jobs:\n  readiness:\n    services:\n      postgres:\n        image: ghcr.io/eshu-hq/ci-postgres-bookworm@sha256:afc\n", false},
			{"conditional ghcr container passes", "jobs:\n  gate:\n    container: ${{ inputs.run && 'ghcr.io/eshu-hq/ci-tools@sha256:abc' || '' }}\n", false},
			{"workflow env ghcr mirror passes", "env:\n  ESHU_LIVE_POSTGRES_IMAGE: ghcr.io/eshu-hq/ci-postgres-bookworm@sha256:afc\njobs:\n  readiness:\n    services:\n      postgres:\n        image: ${{ env.ESHU_LIVE_POSTGRES_IMAGE }}\n", false},
			{"string bare container fails", "jobs:\n  gate:\n    container: ubuntu:24.04\n", true},
			{"mapping container on docker.io fails", "jobs:\n  gate:\n    container:\n      image: docker.io/library/postgres:16\n", true},
			{"mapping container missing image fails", "jobs:\n  gate:\n    container:\n      options: --user 1001\n", true},
			{"service bare postgres image fails", "jobs:\n  readiness:\n    services:\n      postgres:\n        image: postgres:16\n", true},
			{"service library namespace fails", "jobs:\n  readiness:\n    services:\n      cache:\n        image: library/alpine:3.20\n", true},
			{"service registry-1.docker.io fails", "jobs:\n  readiness:\n    services:\n      db:\n        image: registry-1.docker.io/library/postgres:16\n", true},
			{"service index.docker.io fails", "jobs:\n  readiness:\n    services:\n      db:\n        image: index.docker.io/library/postgres:16\n", true},
			{"workflow env pointing at docker hub fails", "env:\n  POSTGRES_IMAGE: postgres:16\njobs:\n  readiness:\n    services:\n      postgres:\n        image: ${{ env.POSTGRES_IMAGE }}\n", true},
			{"two-hop env aliasing docker hub fails", "env:\n  BASE_IMAGE: postgres:16\n  POSTGRES_IMAGE: ${{ env.BASE_IMAGE }}\njobs:\n  readiness:\n    services:\n      postgres:\n        image: ${{ env.POSTGRES_IMAGE }}\n", true},
			{"unresolved env image fails closed", "jobs:\n  readiness:\n    services:\n      postgres:\n        image: ${{ env.POSTGRES_IMAGE }}\n", true},
			{"unresolved vars mirror fails closed", "jobs:\n  readiness:\n    services:\n      postgres:\n        image: ${{ vars.CI_MIRROR_POSTGRES }}\n", true},
			{"conditional docker hub container fails", "jobs:\n  gate:\n    container: ${{ inputs.run && 'postgres:16' || '' }}\n", true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				checked, findings, err := checkQueueWorkflowImages("synthetic.yml", []byte(tc.yaml))
				if err != nil {
					t.Fatalf("unexpected parse error: %v", err)
				}
				if checked == 0 {
					t.Fatalf("expected synthetic workflow to inspect at least one image")
				}
				if got := len(findings) > 0; got != tc.wantFinding {
					t.Errorf("findings=%v, wantFinding=%v", findings, tc.wantFinding)
				}
			})
		}
	})
}

func TestIsDockerHubLoginStep(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		uses  string
		with  map[string]string
		login bool
	}{
		{"not a login", "actions/checkout@v5", nil, false},
		{"ghcr login passes", "docker/login-action@v3", map[string]string{"registry": "ghcr.io"}, false},
		{"registry expression passes", "docker/login-action@v3", map[string]string{"registry": "${{ env.REGISTRY }}"}, false},
		{"bare login fails", "docker/login-action@v3", nil, true},
		{"empty registry fails", "docker/login-action@v3", map[string]string{"registry": ""}, true},
		{"docker.io registry fails", "docker/login-action@v3", map[string]string{"registry": "docker.io"}, true},
		{"uppercase DOCKER.IO registry fails", "docker/login-action@v3", map[string]string{"registry": "DOCKER.IO"}, true},
	} {
		if got := isDockerHubLoginStep(tc.uses, tc.with); got != tc.login {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.login)
		}
	}
}

func TestIsDockerHubImage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		ref  string
		hub  bool
	}{
		{"ghcr digest passes", "ghcr.io/eshu-hq/ci-tools@sha256:b5772d11246a4ac413d69d1ab0adc6b356bbc976c932fe39cf5c89a51f9bad1f", false},
		{"ghcr tag expression passes", "ghcr.io/eshu-hq/ci-tools:${{ inputs.tag }}", false},
		{"gcr image passes", "gcr.io/distroless/static:nonroot", false},
		{"quay image passes", "quay.io/prometheus/prometheus:v2.53.0", false},
		{"localhost registry passes", "localhost:5000/eshu/test:dev", false},
		{"custom port registry passes", "registry.example.com:5000/org/app:v1", false},
		{"conditional ghcr or empty passes", "${{ inputs.run && 'ghcr.io/eshu-hq/ci-tools@sha256:abc' || '' }}", false},
		{"conditional two ghcr branches passes", "${{ inputs.a && 'ghcr.io/eshu-hq/a:1' || 'ghcr.io/eshu-hq/b:2' }}", false},
		{"unresolved env image fails closed", "${{ env.POSTGRES_IMAGE }}", true},
		{"unresolved env live postgres fails closed", "${{ env.ESHU_LIVE_POSTGRES_IMAGE }}", true},
		{"unresolved vars mirror fails closed", "${{ vars.CI_MIRROR_POSTGRES }}", true},
		{"empty ref fails", "", true},
		{"bare official image fails", "postgres:16", true},
		{"bare official digest fails", "postgres@sha256:0123456789abcdef", true},
		{"bare untagged image fails", "alpine", true},
		{"library namespace fails", "library/alpine", true},
		{"library namespace with tag fails", "library/alpine:3.20", true},
		{"library namespace with digest fails", "library/postgres@sha256:0123456789abcdef", true},
		{"docker hub org repo fails", "eshu/app:latest", true},
		{"docker.io fails", "docker.io/library/postgres:16", true},
		{"docker.io digest fails", "docker.io/library/postgres@sha256:0123456789abcdef", true},
		{"docker.io short fails", "docker.io/postgres:16", true},
		{"docker.io trailing dot fails", "docker.io./library/postgres:16", true},
		{"uppercase docker.io fails", "DOCKER.IO/library/alpine:3", true},
		{"docker.io with port fails", "docker.io:443/library/postgres:16", true},
		{"index.docker.io fails", "index.docker.io/library/postgres:16", true},
		{"index.docker.io trailing dot with port fails", "index.docker.io.:443/library/postgres:16", true},
		{"registry-1.docker.io fails", "registry-1.docker.io/library/postgres:16", true},
		{"registry-1.docker.io trailing dot fails", "registry-1.docker.io./library/postgres:16", true},
		{"registry.hub.docker.com fails", "registry.hub.docker.com/library/postgres:16", true},
		{"registry.hub.docker.com trailing dot fails", "registry.hub.docker.com./library/postgres:16", true},
		{"empty host with port fails", ":5000/library/postgres:16", true},
		{"relative dot host fails", "./postgres:16", true},
		{"relative dotdot host fails", "../postgres:16", true},
		{"scheme prefix fails", "docker://postgres:16", true},
		{"host with digest at-sign fails", "docker.io@sha256:abc/foo", true},
		{"non-numeric port fails", "ghcr.io:abc/eshu-hq/ci-tools:1", true},
		{"empty port fails", "ghcr.io:/eshu-hq/ci-tools:1", true},
		{"host without repo fails", "ghcr.io/", true},
		{"conditional docker hub left fails", "${{ inputs.run && 'postgres:16' || '' }}", true},
		{"conditional docker hub right fails", "${{ inputs.run && 'ghcr.io/eshu-hq/ci-tools:1' || 'alpine:3' }}", true},
		{"conditional unresolved env fails", "${{ inputs.run && '${{ env.POSTGRES_IMAGE }}' || '' }}", true},
		{"arbitrary input expression fails", "${{ inputs.image }}", true},
		{"arbitrary matrix expression fails", "${{ matrix.image }}", true},
		{"non-mirror env expression fails", "${{ env.UNPINNED }}", true},
		{"expression in host fails", "${{ inputs.owner }}/app:latest", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := isDockerHubImage(tc.ref); got != tc.hub {
				t.Errorf("isDockerHubImage(%q) = %v, want %v", tc.ref, got, tc.hub)
			}
		})
	}
}

type loginSweepWorkflow struct {
	Env  map[string]string        `yaml:"env"`
	Jobs map[string]loginSweepJob `yaml:"jobs"`
}

type loginSweepJob struct {
	Env       map[string]string          `yaml:"env"`
	Container workflowContainer          `yaml:"container"`
	Services  map[string]workflowService `yaml:"services"`
	Steps     []loginSweepStep           `yaml:"steps"`
}

type workflowContainer struct {
	Set   bool
	Image string
}

func (c *workflowContainer) UnmarshalYAML(node *yaml.Node) error {
	c.Set = true
	switch node.Kind {
	case yaml.ScalarNode:
		c.Image = node.Value
		return nil
	case yaml.MappingNode:
		var m struct {
			Image string `yaml:"image"`
		}
		if err := node.Decode(&m); err != nil {
			return err
		}
		c.Image = m.Image
		return nil
	default:
		return fmt.Errorf("unexpected container YAML kind %d", node.Kind)
	}
}

type workflowService struct {
	Image string `yaml:"image"`
}

type loginSweepStep struct {
	Uses string            `yaml:"uses"`
	With map[string]string `yaml:"with"`
}

func checkQueueWorkflowImages(file string, raw []byte) (int, []string, error) {
	var parsed loginSweepWorkflow
	if err := yaml.Unmarshal(raw, &parsed); err != nil {
		return 0, nil, err
	}
	checked := 0
	var findings []string
	for _, jobName := range slices.Sorted(maps.Keys(parsed.Jobs)) {
		job := parsed.Jobs[jobName]
		if job.Container.Set {
			checked++
			if isDockerHubImage(expandWorkflowEnvExpr(job.Container.Image, parsed.Env, job.Env)) {
				findings = append(findings, fmt.Sprintf("%s job %s container image %q lacks an explicit non-Docker-Hub registry host", file, jobName, job.Container.Image))
			}
		}
		for _, svcName := range slices.Sorted(maps.Keys(job.Services)) {
			checked++
			svc := job.Services[svcName]
			if isDockerHubImage(expandWorkflowEnvExpr(svc.Image, parsed.Env, job.Env)) {
				findings = append(findings, fmt.Sprintf("%s job %s service %s image %q lacks an explicit non-Docker-Hub registry host", file, jobName, svcName, svc.Image))
			}
		}
	}
	return checked, findings, nil
}

// expandWorkflowEnvExpr transitively substitutes exact ${{ env.NAME }}
// references defined in the job or workflow env (with a cycle cap) so aliased
// env pins resolve before inspection and unresolved vars fail closed.
func expandWorkflowEnvExpr(ref string, wfEnv, jobEnv map[string]string) string {
	cur := ref
	for range 8 {
		trimmed := strings.TrimSpace(cur)
		if !strings.HasPrefix(trimmed, "${{") || !strings.HasSuffix(trimmed, "}}") {
			return cur
		}
		name, ok := strings.CutPrefix(strings.TrimSpace(trimmed[3:len(trimmed)-2]), "env.")
		if !ok || !isShellIdent(name) {
			return cur
		}
		if val, exists := jobEnv[name]; exists {
			cur = val
			continue
		}
		if val, exists := wfEnv[name]; exists {
			cur = val
			continue
		}
		return cur
	}
	return cur
}

// isDockerHubLoginStep reports whether a docker/login-action step
// authenticates to Docker Hub: no registry input means Docker Hub, as does
// an explicit docker.io registry. A GHCR registry (literal or expression)
// is not a Docker Hub login.
func isDockerHubLoginStep(uses string, with map[string]string) bool {
	if !strings.HasPrefix(uses, "docker/login-action@") {
		return false
	}
	registry, ok := with["registry"]
	return !ok || registry == "" || strings.Contains(strings.ToLower(registry), "docker.io")
}

// isDockerHubImage reports whether an image reference can pull from Docker Hub
// or lacks a valid explicit non-Docker-Hub registry host. Whole-value
// ${{ ... }} expressions fail closed unless every non-empty literal branch
// resolves to an explicit non-Docker-Hub host.
func isDockerHubImage(ref string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return true
	}
	if strings.HasPrefix(ref, "${{") && strings.HasSuffix(ref, "}}") && strings.Index(ref, "}}") == len(ref)-2 {
		body := strings.TrimSpace(ref[3 : len(ref)-2])
		return !conditionalBranchesNonDockerHub(body)
	}
	first, rest, hasSlash := strings.Cut(ref, "/")
	if !hasSlash || strings.TrimSpace(rest) == "" || strings.ContainsAny(first, "${}@ \t") {
		return true
	}
	rawHost := strings.ToLower(first)
	if !strings.ContainsAny(rawHost, ".:") && rawHost != "localhost" {
		return true
	}
	host, port, hasPort := strings.Cut(rawHost, ":")
	if hasPort && !isDigits(port) {
		return true
	}
	host = strings.TrimSuffix(host, ".")
	if host == "" || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || strings.Contains(host, "..") {
		return true
	}
	switch host {
	case "docker.io", "index.docker.io", "registry-1.docker.io", "registry.hub.docker.com":
		return true
	default:
		return false
	}
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isShellIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		letter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		if !letter && (i == 0 || c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// conditionalBranchesNonDockerHub parses a top-level guard && 'left' || 'right'
// GitHub expression and reports true iff both branches are single-quoted
// literals whose non-empty values have explicit non-Docker-Hub hosts.
func conditionalBranchesNonDockerHub(expr string) bool {
	depth, opCount, firstOp, secondOp := 0, 0, -1, -1
	quoted := false
	for i := 0; i < len(expr); i++ {
		if expr[i] == '\'' {
			if quoted && i+1 < len(expr) && expr[i+1] == '\'' {
				i++
				continue
			}
			quoted = !quoted
			continue
		}
		if quoted {
			continue
		}
		switch expr[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth < 0 {
				return false
			}
		case '"', '{', '}':
			return false
		default:
			if depth != 0 || i+1 >= len(expr) {
				continue
			}
			pair := expr[i : i+2]
			if pair != "&&" && pair != "||" {
				continue
			}
			opCount++
			if (opCount == 1 && pair != "&&") || (opCount == 2 && pair != "||") || opCount > 2 {
				return false
			}
			if opCount == 1 {
				firstOp = i
			} else {
				secondOp = i
			}
			i++
		}
	}
	if quoted || depth != 0 || opCount != 2 || strings.TrimSpace(expr[:firstOp]) == "" {
		return false
	}
	left, okL := parseSingleQuotedLiteral(expr[firstOp+2 : secondOp])
	right, okR := parseSingleQuotedLiteral(expr[secondOp+2:])
	return okL && okR && (left == "" || !isDockerHubImage(left)) && (right == "" || !isDockerHubImage(right))
}

func parseSingleQuotedLiteral(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if len(s) < 2 || s[0] != '\'' || s[len(s)-1] != '\'' || strings.Contains(s[1:len(s)-1], "'") {
		return "", false
	}
	return s[1 : len(s)-1], true
}

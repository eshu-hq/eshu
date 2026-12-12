// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package yaml_test

import (
	"path/filepath"
	"testing"
)

// pathEnvironmentFixtures is one file per entity kind that carries the
// path-declared environment (issue #12642), keyed by the file name written
// inside the directory under test and the bucket its entity lands in.
var pathEnvironmentFixtures = []struct {
	file   string
	bucket string
	body   string
}{
	{
		file:   "deployment.yaml",
		bucket: "k8s_resources",
		body: `apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
`,
	},
	{
		file:   "kustomization.yaml",
		bucket: "kustomize_overlays",
		body: `apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - ../../base
`,
	},
	{
		file:   "application.yaml",
		bucket: "argocd_applications",
		body: `apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: api
spec:
  project: default
  source:
    repoURL: https://github.com/example/gitops
    path: argocd/api
`,
	},
	{
		file:   "applicationset.yaml",
		bucket: "argocd_applicationsets",
		body: `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
metadata:
  name: api
spec:
  generators:
    - list:
        elements:
          - cluster: one
  template:
    spec:
      project: default
`,
	},
	{
		file:   "Chart.yaml",
		bucket: "helm_charts",
		body: `apiVersion: v2
name: api
version: 1.0.0
`,
	},
	{
		file:   "values.yaml",
		bucket: "helm_values",
		body: `replicaCount: 2
`,
	},
	{
		file:   "xrd.yaml",
		bucket: "crossplane_xrds",
		body: `apiVersion: apiextensions.crossplane.io/v1
kind: CompositeResourceDefinition
metadata:
  name: xbuckets.example.org
spec:
  group: example.org
  names:
    kind: XBucket
    plural: xbuckets
`,
	},
	{
		file:   "composition.yaml",
		bucket: "crossplane_compositions",
		body: `apiVersion: apiextensions.crossplane.io/v1
kind: Composition
metadata:
  name: xbuckets.example.org
spec:
  compositeTypeRef:
    apiVersion: example.org/v1
    kind: XBucket
`,
	},
}

// parsePathEnvironmentFixture writes one fixture under repoRoot/dir and
// returns the rows of its entity bucket, failing when the bucket is empty so
// an assertion over the rows can never pass vacuously.
func parsePathEnvironmentFixture(t *testing.T, repoRoot, dir, file, bucket, body string) []map[string]any {
	t.Helper()

	filePath := filepath.Join(repoRoot, filepath.FromSlash(dir), file)
	writeTestFile(t, filePath, body)

	engine, err := defaultEngine()
	if err != nil {
		t.Fatalf("DefaultEngine() error = %v, want nil", err)
	}
	payload, err := engine.ParsePath(repoRoot, filePath, false, parserOptions{})
	if err != nil {
		t.Fatalf("ParsePath(%s) error = %v, want nil", filePath, err)
	}
	rows, ok := payload[bucket].([]map[string]any)
	if !ok || len(rows) == 0 {
		t.Fatalf("%s/%s produced no %s rows: %#v", dir, file, bucket, payload[bucket])
	}
	return rows
}

func TestParsePathYAMLEntitiesCarryPathDeclaredEnvironment(t *testing.T) {
	t.Parallel()

	cases := []struct {
		dir  string
		want string
	}{
		{dir: "argocd/api/overlays/platform-qa", want: "platform-qa"},
		{dir: "argocd/api/overlays/platform-prod", want: "platform-prod"},
		{dir: "argocd/api/overlays/retail-dev", want: "retail-dev"},
		{dir: "argocd/api/overlays/retail-qa", want: "retail-qa"},
		{dir: "argocd/api/overlays/retail-prod", want: "retail-prod"},
		{dir: "environments/retail-qa", want: "retail-qa"},
		{dir: "envs/Production/platform", want: "prod"},
	}
	for _, tc := range cases {
		for _, fixture := range pathEnvironmentFixtures {
			t.Run(tc.dir+"/"+fixture.file, func(t *testing.T) {
				t.Parallel()

				rows := parsePathEnvironmentFixture(t, t.TempDir(), tc.dir, fixture.file, fixture.bucket, fixture.body)
				for _, row := range rows {
					if got := row["environment"]; got != tc.want {
						t.Fatalf("%s row %v environment = %#v, want %q", fixture.bucket, row["name"], got, tc.want)
					}
				}
			})
		}
	}
}

func TestParsePathYAMLEntitiesOutsideEnvironmentDirectoriesCarryNoEnvironment(t *testing.T) {
	t.Parallel()

	for _, dir := range []string{"base", "charts/api", "modules/network", "deploy/prod"} {
		for _, fixture := range pathEnvironmentFixtures {
			t.Run(dir+"/"+fixture.file, func(t *testing.T) {
				t.Parallel()

				rows := parsePathEnvironmentFixture(t, t.TempDir(), dir, fixture.file, fixture.bucket, fixture.body)
				for _, row := range rows {
					if got, present := row["environment"]; present {
						t.Fatalf("%s row %v environment = %#v, want the key absent", fixture.bucket, row["name"], got)
					}
				}
			})
		}
	}
}

// The checkout location belongs to the operator, not the repository author:
// a clone that happens to live under .../environments/prod/ must not stamp
// every entity inside it as prod.
func TestParsePathYAMLEnvironmentIgnoresDirectoriesAboveRepositoryRoot(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join(t.TempDir(), "environments", "prod", "gitops")
	fixture := pathEnvironmentFixtures[0]

	base := parsePathEnvironmentFixture(t, repoRoot, "base", fixture.file, fixture.bucket, fixture.body)
	if got, present := base[0]["environment"]; present {
		t.Fatalf("base environment = %#v, want the key absent", got)
	}

	overlay := parsePathEnvironmentFixture(t, repoRoot, "overlays/retail-dev", fixture.file, fixture.bucket, fixture.body)
	if got := overlay[0]["environment"]; got != "retail-dev" {
		t.Fatalf("overlay environment = %#v, want retail-dev", got)
	}
}

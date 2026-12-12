// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package hcl_test

import (
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/parser"
)

const pathEnvironmentTerraformSource = `resource "aws_s3_bucket" "logs" {
  bucket = "logs"
}

resource "aws_sqs_queue" "jobs" {
  name = "jobs"
}
`

// parseTerraformResourcesAt writes the shared Terraform source at
// repoRoot/relativePath and returns its terraform_resources rows, failing
// when there are none so a row assertion can never pass vacuously.
func parseTerraformResourcesAt(t *testing.T, repoRoot, relativePath string) []map[string]any {
	t.Helper()

	filePath := filepath.Join(repoRoot, filepath.FromSlash(relativePath))
	writeTestFile(t, filePath, pathEnvironmentTerraformSource)

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("parser.DefaultEngine() error = %v, want nil", err)
	}
	payload, err := engine.ParsePath(repoRoot, filePath, false, parser.Options{})
	if err != nil {
		t.Fatalf("ParsePath(%s) error = %v, want nil", filePath, err)
	}
	rows, ok := payload["terraform_resources"].([]map[string]any)
	if !ok || len(rows) != 2 {
		t.Fatalf("%s terraform_resources = %#v, want two rows", relativePath, payload["terraform_resources"])
	}
	return rows
}

func TestParsePathTerraformResourcesCarryPathDeclaredEnvironment(t *testing.T) {
	t.Parallel()

	cases := []struct {
		path string
		want string
	}{
		{path: "environments/retail-qa/main.tf", want: "retail-qa"},
		{path: "environments/platform-prod/eks/main.tf", want: "platform-prod"},
		{path: "envs/retail-dev/main.tf", want: "retail-dev"},
		{path: "terraform/overlays/platform-qa/main.tf", want: "platform-qa"},
		{path: "environments/Staging/main.tf", want: "stage"},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			t.Parallel()

			for _, row := range parseTerraformResourcesAt(t, t.TempDir(), tc.path) {
				if got := row["environment"]; got != tc.want {
					t.Fatalf("%v environment = %#v, want %q", row["name"], got, tc.want)
				}
			}
		})
	}
}

func TestParsePathTerraformResourcesOutsideEnvironmentDirectoriesCarryNoEnvironment(t *testing.T) {
	t.Parallel()

	for _, path := range []string{"main.tf", "modules/vpc/main.tf", "stacks/prod/main.tf"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()

			for _, row := range parseTerraformResourcesAt(t, t.TempDir(), path) {
				if got, present := row["environment"]; present {
					t.Fatalf("%v environment = %#v, want the key absent", row["name"], got)
				}
			}
		})
	}
}

// The checkout location belongs to the operator, not the repository author:
// a clone under .../environments/prod/ must not stamp a module as prod.
func TestParsePathTerraformEnvironmentIgnoresDirectoriesAboveRepositoryRoot(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join(t.TempDir(), "environments", "prod", "infra")

	for _, row := range parseTerraformResourcesAt(t, repoRoot, "modules/vpc/main.tf") {
		if got, present := row["environment"]; present {
			t.Fatalf("%v environment = %#v, want the key absent", row["name"], got)
		}
	}
	for _, row := range parseTerraformResourcesAt(t, repoRoot, "environments/retail-qa/main.tf") {
		if got := row["environment"]; got != "retail-qa" {
			t.Fatalf("%v environment = %#v, want retail-qa", row["name"], got)
		}
	}
}

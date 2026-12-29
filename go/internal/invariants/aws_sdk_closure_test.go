// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

const (
	awsSDKServicePkg  = "ext:github.com/aws/aws-sdk-go-v2/service/..."
	awsSDKConfigPkg   = "ext:github.com/aws/aws-sdk-go-v2/config"
	awsSDKSTSCredsPkg = "ext:github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	cmdTree           = "go/cmd/..."
	toolsCmdTree      = "go/tools/cmd/..."
	devcmdTree        = "go/tools/internal/devcmd/..."
)

// minCmdPackages guards against go/cmd, go/tools/cmd, or
// go/tools/internal/devcmd moving and the command-closure check seeing
// nothing (#12597). It sits one below the live package count across the
// parent and nested tools modules (#13507): 31 since the 3 mock IdP
// commands (mock-oidc-idp, mock-github, mock-saml-idp) moved to
// eshu-hq/eshu-e2e and the #13520 pure-Go excision retired
// go/cmd/projector, go/cmd/collector-git, go/cmd/core-api, and
// go/cmd/webhook-intake.
const minCmdPackages = 30

// commandAWSSDKClosureImports returns findings for every package under
// go/cmd/..., go/tools/cmd/..., and go/tools/internal/devcmd/... whose
// production or test import
// closure reaches the heavy AWS SDK v2 packages (service/..., config,
// credentials/stscreds), along with the count of checked packages across both
// trees.
func (r *repository) commandAWSSDKClosureImports() ([]string, int) {
	isForbidden := func(imported string) bool {
		return matches(imported, awsSDKServicePkg) ||
			matches(imported, awsSDKConfigPkg) ||
			matches(imported, awsSDKSTSCredsPkg)
	}
	cmds := slices.Concat(r.subjects(cmdTree), r.subjects(toolsCmdTree), r.subjects(devcmdTree))
	slices.Sort(cmds)
	var found []string
	for _, dir := range cmds {
		pkg := r.packages[dir]
		for imported := range r.reach(dir) {
			if !isForbidden(imported) {
				continue
			}
			where := pkg.prod[imported]
			if where == "" {
				where = dir + " (indirectly)"
			}
			found = append(found, fmt.Sprintf("%s imports %s", where, imported))
		}
		for _, testImports := range []map[string]string{pkg.test, pkg.xtest} {
			for direct, where := range testImports {
				if isForbidden(direct) {
					found = append(found, fmt.Sprintf("%s imports %s", where, direct))
					continue
				}
				if r.packages[direct] == nil {
					continue
				}
				for imported := range r.reach(direct) {
					if isForbidden(imported) {
						found = append(found, fmt.Sprintf("%s (indirectly via %s) imports %s", where, direct, imported))
					}
				}
			}
		}
	}
	slices.Sort(found)
	return found, len(cmds)
}

func TestCmdPackagesDoNotImportAWSSDK(t *testing.T) {
	t.Parallel()
	repo, err := loadRepository(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	findings, checked := repo.commandAWSSDKClosureImports()
	if checked < minCmdPackages {
		t.Fatalf("checked %d packages under %s, %s and %s, want at least %d", checked, cmdTree, toolsCmdTree, devcmdTree, minCmdPackages)
	}
	for _, finding := range findings {
		t.Error(finding)
	}
}

// expect checks the findings of one structural check against a fixture.
func expect(t *testing.T, got []string, err error, want string) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(got, "\n")
	if want == "" && joined != "" {
		t.Fatalf("findings = %q, want none", joined)
	}
	if !strings.Contains(joined, want) {
		t.Fatalf("findings = %q, want one containing %q", joined, want)
	}
}

func TestCommandAWSSDKClosureImportsFixtures(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{
		"go/go.mod":                                   "module example.test/go\n",
		"go/cmd/webhook-intake/main.go":               "package main\n\nfunc main() {}\n",
		"go/cmd/workflow-coordinator/main.go":         "package main\n\nfunc main() {}\n",
		"go/cmd/baz/qux/main.go":                      "package main\n\nimport _ \"github.com/aws/aws-sdk-go-v2/service/s3\"\n\nfunc main() {}\n",
		"go/cmd/cfg-user/main.go":                     "package main\n\nimport (\n\t_ \"github.com/aws/aws-sdk-go-v2/config\"\n\t_ \"github.com/aws/aws-sdk-go-v2/credentials/stscreds\"\n)\n\nfunc main() {}\n",
		"go/tools/internal/devcmd/clean-tool/main.go": "package main\n\nfunc main() {}\n",
		"go/tools/internal/devcmd/aws-tool/main.go":   "package main\n\nimport _ \"github.com/aws/aws-sdk-go-v2/service/sts\"\n\nfunc main() {}\n",
		"go/tools/cmd/clean-gate/main.go":             "package main\n\nfunc main() {}\n",
	})
	repo, err := loadRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	got, checked := repo.commandAWSSDKClosureImports()
	if checked != 7 {
		t.Fatalf("checked = %d, want 7", checked)
	}
	want := []string{
		"go/cmd/baz/qux/main.go:3 imports ext:github.com/aws/aws-sdk-go-v2/service/s3",
		"go/cmd/cfg-user/main.go:4 imports ext:github.com/aws/aws-sdk-go-v2/config",
		"go/cmd/cfg-user/main.go:5 imports ext:github.com/aws/aws-sdk-go-v2/credentials/stscreds",
		"go/tools/internal/devcmd/aws-tool/main.go:3 imports ext:github.com/aws/aws-sdk-go-v2/service/sts",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("findings = %q, want %q", got, want)
	}
}

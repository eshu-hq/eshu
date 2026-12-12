// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"strings"
	"testing"
)

const bindHead = `package runtimebind

import (
	"example.test/go/internal/collector/awscloud/awsruntime"
	"example.test/go/internal/collector/awscloud/service/x"
)
`

const bindGood = bindHead + `
func init() {
	awsruntime.Register(awsruntime.ScannerRegistration{
		Build: func(d awsruntime.ScannerDeps) (awsruntime.ServiceScanner, error) {
			return x.Scanner{Client: x.NewClient(d)}, nil
		},
	})
}
`

func TestRuntimeBindInitShape(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		files map[string]string
		want  string // substring of a finding; empty means clean
	}{
		{name: "good", files: map[string]string{"bind.go": bindGood}},
		{name: "register moved out of init", want: "has 0 func init", files: map[string]string{
			"bind.go": bindHead + "\nfunc Bind() { awsruntime.Register(awsruntime.ScannerRegistration{}) }\n",
		}},
		{name: "second statement", want: "init holds 2 statements", files: map[string]string{
			"bind.go": bindHead + "\nfunc init() {\n\tx.Load()\n\tawsruntime.Register(awsruntime.ScannerRegistration{})\n}\n",
		}},
		{name: "other call in init", want: "is not awsruntime.Register", files: map[string]string{
			"bind.go": bindHead + "\nfunc init() { x.Load() }\n",
		}},
		{name: "client built at init", want: "calls x.NewClient while the package loads", files: map[string]string{
			"bind.go": bindHead + "\nfunc init() {\n\tawsruntime.Register(awsruntime.ScannerRegistration{Client: x.NewClient()})\n}\n",
		}},
		{name: "package variable calls", want: "calls x.Load while the package loads", files: map[string]string{
			"bind.go": bindGood, "load.go": "package runtimebind\n\nimport \"example.test/x\"\n\nvar config = x.Load()\n",
		}},
		{name: "two inits", want: "has 2 func init", files: map[string]string{
			"bind.go": bindGood, "more.go": "package runtimebind\n\nfunc init() {}\n",
		}},
		{name: "register twice", want: "calls awsruntime.Register 2 times", files: map[string]string{
			"bind.go": bindGood + "\nfunc Again() { awsruntime.Register(awsruntime.ScannerRegistration{}) }\n",
		}},
		{name: "blank import", want: "imports example.test/side for its side effects", files: map[string]string{
			"bind.go": bindGood, "side.go": "package runtimebind\n\nimport _ \"example.test/side\"\n",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{}
			for name, body := range tt.files {
				files["pkg/"+name] = body
			}
			got, err := initShape(writeTree(t, files), "pkg")
			expect(t, got, err, tt.want)
		})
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

func TestAWSServiceWriteSide(t *testing.T) {
	t.Parallel()
	repo := &repository{packages: map[string]*goPackage{
		"go/internal/collector/awscloud/service/good": {prod: map[string]string{"go/internal/facts": "a.go:1"}},
		"go/internal/collector/awscloud/service/bad": {
			prod:  map[string]string{"go/internal/storage/postgres": "b.go:3", "go/internal/graph": "b.go:4"},
			test:  map[string]string{"go/internal/reducer": "b_test.go:3"},
			xtest: map[string]string{"go/internal/projector": "b_x_test.go:3", "go/internal/query/compare": "b_x_test.go:4"},
		},
		"go/internal/other": {prod: map[string]string{"go/internal/reducer": "c.go:1"}},
	}}
	got := repo.writeSideImports()
	want := []string{
		"b.go:3 imports go/internal/storage/postgres",
		"b.go:4 imports go/internal/graph",
		"b_test.go:3 imports go/internal/reducer",
		"b_x_test.go:3 imports go/internal/projector",
		"b_x_test.go:4 imports go/internal/query/compare",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("findings = %q, want %q", got, want)
	}
}

func TestAWSServiceBoundaries(t *testing.T) {
	t.Parallel()
	const service = "go/internal/collector/awscloud/service/"
	sdk := "ext:github.com/aws/aws-sdk-go-v2/service/x"
	repo := &repository{packages: map[string]*goPackage{
		service + "x": {
			prod: map[string]string{sdk: "scanner.go:3"},
			test: map[string]string{sdk: "scanner_test.go:3"},
		},
		service + "x/awssdk": {prod: map[string]string{sdk: "client.go:3"}},
		service + "x/runtimebind": {prod: map[string]string{
			service + "x":        "bind.go:3",
			service + "x/awssdk": "bind.go:4",
			service + "xy":       "bind.go:5",
		}},
		service + "y/runtimebind": {prod: map[string]string{service + "x/awssdk": "other.go:3"}},
	}}
	want := []string{
		"bind.go:5 imports " + service + "xy, another service",
		"other.go:3 imports " + service + "x/awssdk, another service",
		"scanner.go:3 imports " + sdk + ", the AWS SDK",
	}
	if got := repo.serviceBoundaryImports(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("findings = %q, want %q", got, want)
	}
}

func TestCommandAWSClosureImports(t *testing.T) {
	t.Parallel()
	const (
		bindings = "go/internal/collector/awscloud/awsruntime/bindings"
		sdkS3    = "ext:github.com/aws/aws-sdk-go-v2/service/s3"
		sdkEC2   = "ext:github.com/aws/aws-sdk-go-v2/service/ec2"
	)
	repo := &repository{packages: map[string]*goPackage{
		"go/cmd/clean": {
			prod: map[string]string{"go/internal/helper": "main.go:5"},
		},
		"go/internal/helper": {
			prod: map[string]string{"std:fmt": "helper.go:3"},
		},
		"go/cmd/direct-bindings": {
			prod: map[string]string{bindings: "main.go:10"},
		},
		bindings: {
			prod: map[string]string{sdkS3: "bindings.go:4"},
		},
		"go/cmd/indirect-sdk": {
			prod:  map[string]string{"go/internal/bridge": "main.go:8"},
			xtest: map[string]string{"go/internal/testbridge": "main_test.go:9"},
		},
		"go/internal/bridge": {
			prod: map[string]string{sdkEC2: "bridge.go:4"},
		},
		"go/internal/testbridge": {
			prod: map[string]string{"go/internal/collector/awscloud": "tb.go:4"},
		},
	}}
	got, checked := repo.commandAWSClosureImports()
	if checked != 3 {
		t.Fatalf("checked = %d, want 3", checked)
	}
	want := []string{
		"go/cmd/direct-bindings (indirectly) imports " + sdkS3,
		"go/cmd/indirect-sdk (indirectly) imports " + sdkEC2,
		"main.go:10 imports " + bindings,
		"main_test.go:9 (indirectly via go/internal/testbridge) imports go/internal/collector/awscloud",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("findings = %q, want %q", got, want)
	}
}

func TestCommandAWSClosureImportsNestedAndSDKEntrypoints(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{
		"go/go.mod":                           "module example.test/go\n",
		"go/cmd/webhook-intake/main.go":       "package main\n\nfunc main() {}\n",
		"go/cmd/workflow-coordinator/main.go": "package main\n\nfunc main() {}\n",
		"go/cmd/foo/bar/main.go":              "package main\n\nimport _ \"example.test/go/internal/collector/awscloud/awsruntime/bindings\"\n\nfunc main() {}\n",
		"go/cmd/baz/qux/main.go":              "package main\n\nimport _ \"github.com/aws/aws-sdk-go-v2/service/s3\"\n\nfunc main() {}\n",
		"go/cmd/cfg-user/main.go":             "package main\n\nimport (\n\t_ \"github.com/aws/aws-sdk-go-v2/config\"\n\t_ \"github.com/aws/aws-sdk-go-v2/credentials/stscreds\"\n)\n\nfunc main() {}\n",
		"go/internal/collector/awscloud/awsruntime/bindings/bindings.go": "package bindings\n",
	})
	repo, err := loadRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	got, checked := repo.commandAWSClosureImports()
	if checked != 5 {
		t.Fatalf("checked = %d, want 5", checked)
	}
	want := []string{
		"go/cmd/baz/qux/main.go:3 imports ext:github.com/aws/aws-sdk-go-v2/service/s3",
		"go/cmd/cfg-user/main.go:4 imports ext:github.com/aws/aws-sdk-go-v2/config",
		"go/cmd/cfg-user/main.go:5 imports ext:github.com/aws/aws-sdk-go-v2/credentials/stscreds",
		"go/cmd/foo/bar/main.go:3 imports go/internal/collector/awscloud/awsruntime/bindings",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("findings = %q, want %q", got, want)
	}
}

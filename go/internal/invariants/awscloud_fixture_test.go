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
			prod: map[string]string{"go/internal/storage/postgres": "b.go:3", "go/internal/graph": "b.go:4"},
			test: map[string]string{"go/internal/reducer": "b_test.go:3"},
		},
		"go/internal/other": {prod: map[string]string{"go/internal/reducer": "c.go:1"}},
	}}
	got := repo.writeSideImports()
	want := []string{
		"b.go:3 imports go/internal/storage/postgres",
		"b.go:4 imports go/internal/graph",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("findings = %q, want %q", got, want)
	}
}

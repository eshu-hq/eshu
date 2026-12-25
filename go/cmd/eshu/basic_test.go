// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestRunIndexPassesDiscoveryReportEnvToBootstrap(t *testing.T) {
	originalLookPath := indexLookPath
	originalExec := indexExec
	t.Cleanup(func() {
		indexLookPath = originalLookPath
		indexExec = originalExec
	})

	indexLookPath = func(file string) (string, error) {
		if file != "eshu-bootstrap-index" {
			t.Fatalf("indexLookPath(%q), want eshu-bootstrap-index", file)
		}
		return "/bin/eshu-bootstrap-index", nil
	}

	repoPath := t.TempDir()
	reportPath := filepath.Join(t.TempDir(), "reports", "advisory.json")
	var gotArgs []string
	var gotEnv []string
	indexExec = func(binary string, args []string, env []string) error {
		if binary != "/bin/eshu-bootstrap-index" {
			t.Fatalf("binary = %q, want /bin/eshu-bootstrap-index", binary)
		}
		gotArgs = append([]string(nil), args...)
		gotEnv = append([]string(nil), env...)
		return nil
	}

	cmd := &cobra.Command{}
	cmd.Flags().Bool("force", false, "")
	cmd.Flags().String("discovery-report", "", "")
	if err := cmd.Flags().Set("discovery-report", reportPath); err != nil {
		t.Fatalf("Set(discovery-report) error = %v, want nil", err)
	}

	if err := runIndex(cmd, []string{repoPath}); err != nil {
		t.Fatalf("runIndex() error = %v, want nil", err)
	}

	wantArgs := []string{"eshu-bootstrap-index", "--path", repoPath}
	if !slices.Equal(gotArgs, wantArgs) {
		t.Fatalf("args = %q, want element-wise %q (never user input, never a shell string)", gotArgs, wantArgs)
	}
	wantReportPath, err := filepath.Abs(reportPath)
	if err != nil {
		t.Fatalf("Abs(reportPath) error = %v, want nil", err)
	}
	if !envContains(gotEnv, "ESHU_DISCOVERY_REPORT="+wantReportPath) {
		t.Fatalf("env missing ESHU_DISCOVERY_REPORT=%q; env=%v", wantReportPath, gotEnv)
	}
}

func envContains(env []string, want string) bool {
	for _, item := range env {
		if item == want {
			return true
		}
	}
	return false
}

func TestRunIndexMissingBinaryPrintsInstallHint(t *testing.T) {
	originalLookPath := indexLookPath
	t.Cleanup(func() {
		indexLookPath = originalLookPath
	})

	indexLookPath = func(file string) (string, error) {
		return "", errors.New("executable file not found in $PATH")
	}

	origStdout := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe() error = %v, want nil", err)
	}
	os.Stdout = writer
	t.Cleanup(func() {
		os.Stdout = origStdout
		_ = reader.Close()
	})

	cmd := &cobra.Command{}
	cmd.Flags().Bool("force", false, "")
	cmd.Flags().String("discovery-report", "", "")

	runErr := runIndex(cmd, []string{t.TempDir()})
	_ = writer.Close()
	os.Stdout = origStdout

	outBytes, readErr := io.ReadAll(reader)
	if readErr != nil {
		t.Fatalf("io.ReadAll() error = %v, want nil", readErr)
	}
	out := string(outBytes)

	if runErr == nil || !strings.Contains(runErr.Error(), "eshu-bootstrap-index not found") {
		t.Fatalf("runIndex() error = %v, want eshu-bootstrap-index not found", runErr)
	}
	if strings.Contains(out, "-o bin/ ./cmd/bootstrap-index") {
		t.Fatalf("stdout = %q, must not suggest broken -o bin/ ./cmd/bootstrap-index command", out)
	}
	if !strings.Contains(out, "./scripts/install-local-binaries.sh") || !strings.Contains(out, "bin/eshu-bootstrap-index") {
		t.Fatalf("stdout = %q, want ./scripts/install-local-binaries.sh and bin/eshu-bootstrap-index guidance", out)
	}
}

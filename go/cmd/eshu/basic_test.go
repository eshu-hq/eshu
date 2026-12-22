// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestRunQueryPostsLanguageQueryRequest(t *testing.T) {
	t.Parallel()

	var gotPath string
	var gotBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Fatalf("json.Decode() error = %v, want nil", err)
		}
		_, _ = w.Write([]byte(`{"results":[]}`))
	}))
	defer server.Close()

	cmd := &cobra.Command{}
	addRemoteFlags(cmd)
	if err := cmd.Flags().Set("service-url", server.URL); err != nil {
		t.Fatalf("Set(service-url) error = %v, want nil", err)
	}

	if err := runQuery(cmd, []string{"Service"}); err != nil {
		t.Fatalf("runQuery() error = %v, want nil", err)
	}
	if got, want := gotPath, "/api/v0/code/language-query"; got != want {
		t.Fatalf("request path = %q, want %q", got, want)
	}
	if got, want := gotBody["query"], "Service"; got != want {
		t.Fatalf("body[query] = %#v, want %#v", got, want)
	}
}

func TestRunStatsPreservesRepositorySelector(t *testing.T) {
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		_, _ = w.Write([]byte(`{"repository":{}}`))
	}))
	defer server.Close()

	t.Setenv("ESHU_SERVICE_URL", server.URL)

	if err := runStats(&cobra.Command{}, []string{"acme/payments"}); err != nil {
		t.Fatalf("runStats() error = %v, want nil", err)
	}
	if got, want := gotPath, "/api/v0/repositories/"+url.PathEscape("acme/payments")+"/stats"; got != want {
		t.Fatalf("request path = %q, want %q", got, want)
	}
}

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

	if got, want := strings.Join(gotArgs, " "), "eshu-bootstrap-index --path "+repoPath; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}
	// The G702-annotated syscall.Exec call passes argv elements, never a
	// shell string: argv[0] is the fixed command name and each operand is
	// its own element.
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

func TestRunStatsCanonicalizesExistingPathSelector(t *testing.T) {
	absolutePath, err := filepath.Abs(t.TempDir())
	if err != nil {
		t.Fatalf("filepath.Abs() error = %v, want nil", err)
	}

	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		_, _ = w.Write([]byte(`{"repository":{}}`))
	}))
	defer server.Close()

	t.Setenv("ESHU_SERVICE_URL", server.URL)

	if err := runStats(&cobra.Command{}, []string{absolutePath}); err != nil {
		t.Fatalf("runStats() error = %v, want nil", err)
	}
	if got, want := gotPath, "/api/v0/repositories/"+url.PathEscape(absolutePath)+"/stats"; got != want {
		t.Fatalf("request path = %q, want %q", got, want)
	}
}

func TestRunDeleteAllReturnsRemovedContractError(t *testing.T) {
	t.Parallel()

	cmd := &cobra.Command{}
	cmd.Flags().Bool("all", false, "")
	if err := cmd.Flags().Set("all", "true"); err != nil {
		t.Fatalf("Set(all) error = %v, want nil", err)
	}

	err := runDelete(cmd, nil)
	if err == nil {
		t.Fatal("runDelete(--all) error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "removed") {
		t.Fatalf("runDelete(--all) error = %q, want removed guidance", err.Error())
	}
}

func TestRunCleanReturnsRemovedContractError(t *testing.T) {
	t.Parallel()

	err := runClean(&cobra.Command{}, nil)
	if err == nil {
		t.Fatal("runClean() error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "removed") {
		t.Fatalf("runClean() error = %q, want removed guidance", err.Error())
	}
}

func TestRunUnwatchReturnsRemovedContractError(t *testing.T) {
	t.Parallel()

	err := runUnwatch(&cobra.Command{}, []string{"/tmp/repo"})
	if err == nil {
		t.Fatal("runUnwatch() error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "removed") {
		t.Fatalf("runUnwatch() error = %q, want removed guidance", err.Error())
	}
}

func TestRunWatchingReturnsRemovedContractError(t *testing.T) {
	t.Parallel()

	err := runWatching(&cobra.Command{}, nil)
	if err == nil {
		t.Fatal("runWatching() error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "removed") {
		t.Fatalf("runWatching() error = %q, want removed guidance", err.Error())
	}
}

func TestRunAddPackageReturnsRemovedContractError(t *testing.T) {
	t.Parallel()

	err := runAddPackage(&cobra.Command{}, []string{"demo", "go"})
	if err == nil {
		t.Fatal("runAddPackage() error = nil, want non-nil")
	}
	if !strings.Contains(err.Error(), "removed") {
		t.Fatalf("runAddPackage() error = %q, want removed guidance", err.Error())
	}
}

func TestRunIndexStatusHonorsRemoteFlags(t *testing.T) {
	var gotPath string
	var gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"status":"ready"}`))
	}))
	defer server.Close()

	// Point env defaults elsewhere so only command flags can reach server.
	t.Setenv("ESHU_SERVICE_URL", "http://127.0.0.1:1")
	t.Setenv("ESHU_API_KEY", "wrong-env-key")

	cmd := &cobra.Command{}
	addRemoteFlags(cmd)
	if err := cmd.Flags().Set("service-url", server.URL); err != nil {
		t.Fatalf("Set(service-url) error = %v, want nil", err)
	}
	if err := cmd.Flags().Set("api-key", "flag-secret-token"); err != nil {
		t.Fatalf("Set(api-key) error = %v, want nil", err)
	}

	if err := runIndexStatus(cmd, nil); err != nil {
		t.Fatalf("runIndexStatus() error = %v, want nil", err)
	}
	if got, want := gotPath, "/api/v0/index-status"; got != want {
		t.Fatalf("request path = %q, want %q", got, want)
	}
	if got, want := gotAuth, "Bearer flag-secret-token"; got != want {
		t.Fatalf("Authorization header = %q, want %q", got, want)
	}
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

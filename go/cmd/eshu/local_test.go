// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/eshu-hq/eshu/go/internal/apicontract/resultshape"
	"github.com/eshu-hq/eshu/go/internal/localhooks"
)

func TestLocalCommandTreeAndFlagDefaults(t *testing.T) {
	lockCommandTree(t)

	for _, path := range [][]string{
		{"local"},
		{"local", "index"},
		{"local", "mcp"},
		{"local", "hooks"},
		{"local", "hooks", "install"},
		{"local", "hooks", "snippet"},
	} {
		cmd, remaining, err := rootCmd.Find(path)
		if err != nil || cmd == nil || len(remaining) > 0 {
			t.Fatalf("rootCmd.Find(%v) = (%v, %v, %v), want exact command", path, cmd, remaining, err)
		}
	}

	mcpCmd, _, err := rootCmd.Find([]string{"local", "mcp"})
	if err != nil {
		t.Fatalf("Find(local mcp) error = %v", err)
	}
	for flagName, want := range map[string]string{
		"worktree":   "",
		"surface":    "core_router",
		"shape":      "structured",
		"compact":    "true",
		"auto-index": "true",
	} {
		f := mcpCmd.Flags().Lookup(flagName)
		if f == nil {
			t.Fatalf("local mcp missing flag --%s", flagName)
		}
		if f.DefValue != want {
			t.Errorf("local mcp --%s default = %q, want %q", flagName, f.DefValue, want)
		}
	}

	indexCmd, _, err := rootCmd.Find([]string{"local", "index"})
	if err != nil {
		t.Fatalf("Find(local index) error = %v", err)
	}
	for flagName, want := range map[string]string{
		"worktree": "",
		"full":     "false",
		"json":     "false",
		"quiet":    "false",
	} {
		f := indexCmd.Flags().Lookup(flagName)
		if f == nil {
			t.Fatalf("local index missing flag --%s", flagName)
		}
		if f.DefValue != want {
			t.Errorf("local index --%s default = %q, want %q", flagName, f.DefValue, want)
		}
	}

	snippetCmd, _, err := rootCmd.Find([]string{"local", "hooks", "snippet"})
	if err != nil {
		t.Fatalf("Find(local hooks snippet) error = %v", err)
	}
	if f := snippetCmd.Flags().Lookup("client"); f == nil || f.DefValue != "claude" {
		t.Errorf("local hooks snippet --client flag = %v, want default claude", f)
	}

	installCmd, _, err := rootCmd.Find([]string{"local", "hooks", "install"})
	if err != nil {
		t.Fatalf("Find(local hooks install) error = %v", err)
	}
	if f := installCmd.Flags().Lookup("allow-external-hooks-dir"); f == nil || f.DefValue != "false" {
		t.Errorf("local hooks install --allow-external-hooks-dir flag = %v, want default false", f)
	}
}

func TestLocalHooksInstallAndSnippetEndToEnd(t *testing.T) {
	lockCommandTree(t)

	repo := t.TempDir()
	initCmd := exec.Command("git", "init", repo)
	if out, err := initCmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v (%s)", err, string(out))
	}

	installCmd, _, err := rootCmd.Find([]string{"local", "hooks", "install"})
	if err != nil {
		t.Fatalf("Find(local hooks install) error = %v", err)
	}

	var out bytes.Buffer
	installCmd.SetOut(&out)
	t.Cleanup(func() {
		installCmd.SetOut(nil)
		_ = installCmd.Flags().Set("worktree", "")
		_ = installCmd.Flags().Set("uninstall", "false")
		_ = installCmd.Flags().Set("dry-run", "false")
		_ = installCmd.Flags().Set("sync", "false")
		_ = installCmd.Flags().Set("binary", "")
		_ = installCmd.Flags().Set("allow-external-hooks-dir", "false")
	})

	if err := installCmd.Flags().Set("worktree", repo); err != nil {
		t.Fatalf("set --worktree: %v", err)
	}
	if err := execLocalHooksInstall(installCmd, nil); err != nil {
		t.Fatalf("execLocalHooksInstall() error = %v", err)
	}

	var res localhooks.HookInstallResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("Unmarshal hook result error = %v (output=%q)", err, out.String())
	}
	if len(res.Hooks) != 2 || res.Hooks[0].Action != "installed" || res.Hooks[1].Action != "installed" {
		t.Fatalf("unexpected hook install result: %+v", res)
	}

	out.Reset()
	if err := installCmd.Flags().Set("uninstall", "true"); err != nil {
		t.Fatalf("set --uninstall: %v", err)
	}
	if err := execLocalHooksInstall(installCmd, nil); err != nil {
		t.Fatalf("execLocalHooksInstall(--uninstall) error = %v", err)
	}
	var unRes localhooks.HookInstallResult
	if err := json.Unmarshal(out.Bytes(), &unRes); err != nil {
		t.Fatalf("Unmarshal uninstall result error = %v", err)
	}
	if len(unRes.Hooks) != 2 || unRes.Hooks[0].Action != "removed" {
		t.Fatalf("unexpected hook uninstall result: %+v", unRes)
	}

	snippetCmd, _, err := rootCmd.Find([]string{"local", "hooks", "snippet"})
	if err != nil {
		t.Fatalf("Find(local hooks snippet) error = %v", err)
	}
	var snippetOut bytes.Buffer
	snippetCmd.SetOut(&snippetOut)
	t.Cleanup(func() {
		snippetCmd.SetOut(nil)
		_ = snippetCmd.Flags().Set("client", localhooks.ClientClaude)
		_ = snippetCmd.Flags().Set("worktree", "")
	})
	if err := snippetCmd.Flags().Set("client", "codex"); err != nil {
		t.Fatalf("set --client: %v", err)
	}
	if err := snippetCmd.Flags().Set("worktree", repo); err != nil {
		t.Fatalf("set --worktree: %v", err)
	}
	if err := execLocalHooksSnippet(snippetCmd, nil); err != nil {
		t.Fatalf("execLocalHooksSnippet(codex) error = %v", err)
	}
	if !strings.Contains(snippetOut.String(), "[mcp_servers.eshu_local]") || !strings.Contains(snippetOut.String(), repo) {
		t.Errorf("unexpected codex snippet output:\n%s", snippetOut.String())
	}
}

func TestLocalIndexAndMCPRunnerDelegation(t *testing.T) {
	lockCommandTree(t)

	origIndex := runLocalIndex
	origMCP := runLocalMCP
	t.Cleanup(func() {
		runLocalIndex = origIndex
		runLocalMCP = origMCP
	})

	var gotIndex localIndexOptions
	runLocalIndex = func(_ *cobra.Command, opts localIndexOptions) error {
		gotIndex = opts
		return nil
	}
	var gotMCP localMCPOptions
	runLocalMCP = func(_ *cobra.Command, opts localMCPOptions) error {
		gotMCP = opts
		return nil
	}

	indexCmd, _, err := rootCmd.Find([]string{"local", "index"})
	if err != nil {
		t.Fatalf("Find(local index) error = %v", err)
	}
	t.Cleanup(func() {
		_ = indexCmd.Flags().Set("worktree", "")
		_ = indexCmd.Flags().Set("full", "false")
		_ = indexCmd.Flags().Set("json", "false")
		_ = indexCmd.Flags().Set("quiet", "false")
	})
	_ = indexCmd.Flags().Set("worktree", "/tmp/wt")
	_ = indexCmd.Flags().Set("full", "true")
	_ = indexCmd.Flags().Set("json", "true")
	_ = indexCmd.Flags().Set("quiet", "true")
	if err := execLocalIndex(indexCmd, nil); err != nil {
		t.Fatalf("execLocalIndex() error = %v", err)
	}
	if gotIndex != (localIndexOptions{Worktree: "/tmp/wt", Full: true, JSON: true, Quiet: true}) {
		t.Errorf("delegated index opts = %+v, want all true with /tmp/wt", gotIndex)
	}

	mcpCmd, _, err := rootCmd.Find([]string{"local", "mcp"})
	if err != nil {
		t.Fatalf("Find(local mcp) error = %v", err)
	}
	t.Cleanup(func() {
		_ = mcpCmd.Flags().Set("worktree", "")
		_ = mcpCmd.Flags().Set("surface", string(SurfaceCoreRouter))
		_ = mcpCmd.Flags().Set("shape", string(resultshape.Structured))
		_ = mcpCmd.Flags().Set("compact", "true")
		_ = mcpCmd.Flags().Set("auto-index", "true")
	})
	_ = mcpCmd.Flags().Set("worktree", "/tmp/wt")
	_ = mcpCmd.Flags().Set("surface", "router")
	_ = mcpCmd.Flags().Set("shape", "dual")
	_ = mcpCmd.Flags().Set("compact", "false")
	_ = mcpCmd.Flags().Set("auto-index", "false")
	if err := execLocalMCP(mcpCmd, nil); err != nil {
		t.Fatalf("execLocalMCP() error = %v", err)
	}
	wantMCP := localMCPOptions{
		Worktree:  "/tmp/wt",
		Surface:   SurfaceRouter,
		Shape:     resultshape.Dual,
		Compact:   false,
		AutoIndex: false,
	}
	if gotMCP != wantMCP {
		t.Errorf("delegated mcp opts = %+v, want %+v", gotMCP, wantMCP)
	}

	// Invalid surface fails closed before calling runner.
	_ = mcpCmd.Flags().Set("surface", "invalid_surface")
	if err := execLocalMCP(mcpCmd, nil); err == nil {
		t.Fatal("execLocalMCP(invalid_surface) succeeded, want error")
	}
}

func writeFakeMCPBinary(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-eshu-mcp")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake eshu-mcp binary: %v", err)
	}
	return path
}

func TestDefaultRunLocalMCPMissingBinaryReturnsActionableError(t *testing.T) {
	t.Setenv("ESHU_MCP_BIN", "")
	t.Setenv("PATH", t.TempDir())

	cmd := &cobra.Command{}
	var out, errBuf bytes.Buffer
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)

	err := defaultRunLocalMCP(cmd, localMCPOptions{
		Worktree:  t.TempDir(),
		Surface:   SurfaceCoreRouter,
		Shape:     resultshape.Structured,
		Compact:   true,
		AutoIndex: true,
	})
	if err == nil {
		t.Fatal("defaultRunLocalMCP() with missing eshu-mcp succeeded, want error")
	}
	if !errors.Is(err, ErrLocalMCPBinaryNotFound) {
		t.Fatalf("missing binary error = %v, want ErrLocalMCPBinaryNotFound", err)
	}
	if !strings.Contains(err.Error(), "eshu-mcp") || !strings.Contains(err.Error(), "ESHU_MCP_BIN") {
		t.Fatalf("missing binary error = %q, want remediation naming eshu-mcp and ESHU_MCP_BIN", err.Error())
	}
}

func TestDefaultRunLocalMCPInvalidOverrideBinaryFailsClosed(t *testing.T) {
	t.Setenv("ESHU_MCP_BIN", filepath.Join(t.TempDir(), "does-not-exist"))

	cmd := &cobra.Command{}
	var out, errBuf bytes.Buffer
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)

	err := defaultRunLocalMCP(cmd, localMCPOptions{
		Worktree:  t.TempDir(),
		Surface:   SurfaceCoreRouter,
		Shape:     resultshape.Structured,
		Compact:   true,
		AutoIndex: true,
	})
	if err == nil {
		t.Fatal("defaultRunLocalMCP() with nonexistent ESHU_MCP_BIN succeeded, want error")
	}
	if !errors.Is(err, ErrLocalMCPBinaryNotFound) {
		t.Fatalf("invalid override error = %v, want ErrLocalMCPBinaryNotFound", err)
	}
	if !strings.Contains(err.Error(), "ESHU_MCP_BIN") {
		t.Fatalf("invalid override error = %q, want ESHU_MCP_BIN reference", err.Error())
	}
}

func TestDefaultRunLocalMCPDelegatesArgsEnvAndStdio(t *testing.T) {
	repo := t.TempDir()
	initCmd := exec.Command("git", "init", repo)
	if out, err := initCmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v (%s)", err, string(out))
	}
	canonicalRepo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		canonicalRepo = repo
	}

	argsFile := filepath.Join(t.TempDir(), "args.txt")
	envFile := filepath.Join(t.TempDir(), "indexer.txt")
	fakeBin := writeFakeMCPBinary(t, `#!/usr/bin/env sh
set -eu
printf '%s\n' "$@" > "$TEST_ARGS_FILE"
printf '%s' "${ESHU_LOCAL_INDEXER_BIN:-}" > "$TEST_ENV_FILE"
cat
printf 'fake-stderr-line\n' >&2
`)

	t.Setenv("ESHU_MCP_BIN", fakeBin)
	t.Setenv("ESHU_LOCAL_INDEXER_BIN", "")
	t.Setenv("TEST_ARGS_FILE", argsFile)
	t.Setenv("TEST_ENV_FILE", envFile)

	cmd := &cobra.Command{}
	var stdout, stderr bytes.Buffer
	cmd.SetIn(strings.NewReader("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}\n"))
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)

	err = defaultRunLocalMCP(cmd, localMCPOptions{
		Worktree:  repo,
		Surface:   SurfaceRouter,
		Shape:     resultshape.Dual,
		Compact:   false,
		AutoIndex: false,
	})
	if err != nil {
		t.Fatalf("defaultRunLocalMCP() error = %v", err)
	}

	rawArgs, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read captured args: %v", err)
	}
	gotArgs := strings.Split(strings.TrimSuffix(string(rawArgs), "\n"), "\n")
	wantArgs := []string{
		"--transport", "stdio",
		"--local-sqlite",
		"--worktree", canonicalRepo,
		"--surface", "router",
		"--shape", "dual",
		"--compact=false",
		"--auto-index=false",
	}
	if strings.Join(gotArgs, "|") != strings.Join(wantArgs, "|") {
		t.Fatalf("forwarded args =\n  %q\nwant:\n  %q", gotArgs, wantArgs)
	}

	rawIndexer, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatalf("read captured ESHU_LOCAL_INDEXER_BIN: %v", err)
	}
	wantExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable(): %v", err)
	}
	if string(rawIndexer) != wantExe {
		t.Errorf("ESHU_LOCAL_INDEXER_BIN = %q, want current executable %q", string(rawIndexer), wantExe)
	}

	if stdout.String() != "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}\n" {
		t.Errorf("stdout = %q, want echoed stdin frame only", stdout.String())
	}
	if !strings.Contains(stderr.String(), "fake-stderr-line") {
		t.Errorf("stderr = %q, want child stderr forwarded", stderr.String())
	}
}

func TestDefaultRunLocalMCPPreservesExplicitIndexerBin(t *testing.T) {
	envFile := filepath.Join(t.TempDir(), "indexer.txt")
	fakeBin := writeFakeMCPBinary(t, `#!/usr/bin/env sh
set -eu
printf '%s' "${ESHU_LOCAL_INDEXER_BIN:-}" > "$TEST_ENV_FILE"
`)
	t.Setenv("ESHU_MCP_BIN", fakeBin)
	t.Setenv("ESHU_LOCAL_INDEXER_BIN", "/custom/bin/eshu")
	t.Setenv("TEST_ENV_FILE", envFile)

	cmd := &cobra.Command{}
	var stdout, stderr bytes.Buffer
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)

	if err := defaultRunLocalMCP(cmd, localMCPOptions{
		Worktree:  t.TempDir(),
		Surface:   SurfaceCoreRouter,
		Shape:     resultshape.Structured,
		Compact:   true,
		AutoIndex: true,
	}); err != nil {
		t.Fatalf("defaultRunLocalMCP() error = %v", err)
	}
	rawIndexer, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatalf("read captured ESHU_LOCAL_INDEXER_BIN: %v", err)
	}
	if string(rawIndexer) != "/custom/bin/eshu" {
		t.Errorf("ESHU_LOCAL_INDEXER_BIN = %q, want /custom/bin/eshu", string(rawIndexer))
	}
}

func TestDefaultRunLocalMCPPropagatesExitCodeAndUpgradeHint(t *testing.T) {
	t.Run("non-zero exit code", func(t *testing.T) {
		fakeBin := writeFakeMCPBinary(t, "#!/usr/bin/env sh\nexit 7\n")
		t.Setenv("ESHU_MCP_BIN", fakeBin)

		cmd := &cobra.Command{}
		var out, errBuf bytes.Buffer
		cmd.SetIn(strings.NewReader(""))
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)

		err := defaultRunLocalMCP(cmd, localMCPOptions{
			Worktree:  t.TempDir(),
			Surface:   SurfaceCoreRouter,
			Shape:     resultshape.Structured,
			Compact:   true,
			AutoIndex: true,
		})
		if err == nil {
			t.Fatal("defaultRunLocalMCP() succeeded on exit 7, want error")
		}
		var coded interface{ ExitCode() int }
		if !errors.As(err, &coded) {
			t.Fatalf("error %T (%v) does not implement ExitCode()", err, err)
		}
		if coded.ExitCode() != 7 {
			t.Errorf("ExitCode() = %d, want 7", coded.ExitCode())
		}
	})

	t.Run("old eshu-mcp rejecting --local-sqlite", func(t *testing.T) {
		fakeBin := writeFakeMCPBinary(t, "#!/usr/bin/env sh\necho 'flag provided but not defined: -local-sqlite' >&2\nexit 2\n")
		t.Setenv("ESHU_MCP_BIN", fakeBin)

		cmd := &cobra.Command{}
		var out, errBuf bytes.Buffer
		cmd.SetIn(strings.NewReader(""))
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)

		err := defaultRunLocalMCP(cmd, localMCPOptions{
			Worktree:  t.TempDir(),
			Surface:   SurfaceCoreRouter,
			Shape:     resultshape.Structured,
			Compact:   true,
			AutoIndex: true,
		})
		if err == nil {
			t.Fatal("defaultRunLocalMCP() succeeded when --local-sqlite rejected, want error")
		}
		var coded interface{ ExitCode() int }
		if !errors.As(err, &coded) || coded.ExitCode() != 2 {
			t.Fatalf("error = %v, want ExitCode() == 2", err)
		}
		if !strings.Contains(strings.ToLower(err.Error()), "upgrade") || !strings.Contains(err.Error(), "--local-sqlite") {
			t.Errorf("error = %q, want upgrade guidance mentioning --local-sqlite", err.Error())
		}
	})
}

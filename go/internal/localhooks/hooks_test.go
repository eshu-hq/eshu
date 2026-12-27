// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localhooks

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initTempGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command("git", "init", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v (%s)", err, string(out))
	}
	return dir
}

func TestInstallReinstallPreserveAndUninstallHooks(t *testing.T) {
	t.Parallel()

	repo := initTempGitRepo(t)
	hooksDir, err := ResolveGitHooksDir(repo)
	if err != nil {
		t.Fatalf("ResolveGitHooksDir() error = %v", err)
	}

	// Pre-populate post-commit with a user-authored hook to verify preservation.
	userPostCommit := "#!/usr/bin/env sh\necho 'user hook running'\n"
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(hooksDir, "post-commit"), []byte(userPostCommit), 0o755); err != nil {
		t.Fatalf("WriteFile(post-commit) error = %v", err)
	}

	// Dry-run install should not mutate files.
	dryRes, err := InstallHooks(repo, HookOptions{DryRun: true})
	if err != nil {
		t.Fatalf("InstallHooks(dryRun) error = %v", err)
	}
	if !dryRes.DryRun || len(dryRes.Hooks) != 2 {
		t.Fatalf("unexpected dry-run result: %+v", dryRes)
	}
	for _, h := range dryRes.Hooks {
		if h.Action != "would_install" {
			t.Errorf("dry-run hook %s action = %q, want would_install", h.Hook, h.Action)
		}
	}
	if _, err := os.Stat(filepath.Join(hooksDir, "post-checkout")); !os.IsNotExist(err) {
		t.Fatalf("dry-run created post-checkout hook unexpectedly")
	}

	// Real install.
	res, err := InstallHooks(repo, HookOptions{})
	if err != nil {
		t.Fatalf("InstallHooks() error = %v", err)
	}
	for _, h := range res.Hooks {
		if h.Action != "installed" {
			t.Errorf("install hook %s action = %q, want installed", h.Hook, h.Action)
		}
		info, err := os.Stat(h.Path)
		if err != nil {
			t.Fatalf("Stat(%s) error = %v", h.Path, err)
		}
		if info.Mode().Perm()&0o111 == 0 {
			t.Errorf("hook %s mode = %o, want executable (0755)", h.Path, info.Mode().Perm())
		}
	}

	pcRaw, err := os.ReadFile(filepath.Join(hooksDir, "post-commit"))
	if err != nil {
		t.Fatalf("ReadFile(post-commit) error = %v", err)
	}
	pcContent := string(pcRaw)
	if !strings.Contains(pcContent, "echo 'user hook running'") {
		t.Errorf("post-commit lost pre-existing user content: %q", pcContent)
	}
	if !strings.Contains(pcContent, HookFenceBegin) || !strings.Contains(pcContent, HookFenceEnd) {
		t.Errorf("post-commit missing fence markers: %q", pcContent)
	}
	if !strings.Contains(pcContent, `eshu local index --quiet --go-typecheck=false --worktree "$(git rev-parse --show-toplevel)"`) {
		t.Errorf("post-commit missing index command: %q", pcContent)
	}
	if !strings.Contains(pcContent, "&)") {
		t.Errorf("default post-commit should run backgrounded, got %q", pcContent)
	}

	// Idempotent re-install reports unchanged and does not duplicate fence blocks.
	reRes, err := InstallHooks(repo, HookOptions{})
	if err != nil {
		t.Fatalf("re-InstallHooks() error = %v", err)
	}
	for _, h := range reRes.Hooks {
		if h.Action != "unchanged" {
			t.Errorf("re-install hook %s action = %q, want unchanged", h.Hook, h.Action)
		}
	}
	pcAfterRaw, _ := os.ReadFile(filepath.Join(hooksDir, "post-commit"))
	if strings.Count(string(pcAfterRaw), HookFenceBegin) != 1 {
		t.Errorf("re-install duplicated fence block: %q", string(pcAfterRaw))
	}

	// Updating to sync mode updates both hooks without backgrounding.
	syncRes, err := InstallHooks(repo, HookOptions{Sync: true, Binary: "/usr/local/bin/eshu"})
	if err != nil {
		t.Fatalf("InstallHooks(sync) error = %v", err)
	}
	for _, h := range syncRes.Hooks {
		if h.Action != "updated" {
			t.Errorf("sync update hook %s action = %q, want updated", h.Hook, h.Action)
		}
	}
	coRaw, _ := os.ReadFile(filepath.Join(hooksDir, "post-checkout"))
	if strings.Contains(string(coRaw), "&)") || !strings.Contains(string(coRaw), "/usr/local/bin/eshu local index") {
		t.Errorf("sync post-checkout content unexpected: %q", string(coRaw))
	}

	// Dry-run uninstall does not remove files.
	dryUn, err := UninstallHooksWithOptions(repo, HookOptions{DryRun: true})
	if err != nil {
		t.Fatalf("UninstallHooksWithOptions(dryRun) error = %v", err)
	}
	for _, h := range dryUn.Hooks {
		if h.Action != "would_remove" {
			t.Errorf("dry-run uninstall %s action = %q, want would_remove", h.Hook, h.Action)
		}
	}

	// Real uninstall: preserves user content in post-commit and deletes empty post-checkout.
	unRes, err := UninstallHooksWithOptions(repo, HookOptions{})
	if err != nil {
		t.Fatalf("UninstallHooksWithOptions() error = %v", err)
	}
	for _, h := range unRes.Hooks {
		if h.Action != "removed" {
			t.Errorf("uninstall %s action = %q, want removed", h.Hook, h.Action)
		}
	}

	pcFinalRaw, err := os.ReadFile(filepath.Join(hooksDir, "post-commit"))
	if err != nil {
		t.Fatalf("post-commit with user hook should remain after uninstall: %v", err)
	}
	if strings.Contains(string(pcFinalRaw), HookFenceBegin) {
		t.Errorf("post-commit still contains Eshu fence after uninstall: %q", string(pcFinalRaw))
	}
	if !strings.Contains(string(pcFinalRaw), "echo 'user hook running'") {
		t.Errorf("post-commit lost user hook after uninstall: %q", string(pcFinalRaw))
	}
	if _, err := os.Stat(filepath.Join(hooksDir, "post-checkout")); !os.IsNotExist(err) {
		t.Errorf("eshu-only post-checkout should be removed after uninstall, stat err = %v", err)
	}
}

func TestClientSnippets(t *testing.T) {
	t.Parallel()

	root := "/tmp/example-repo"

	for _, client := range []string{ClientClaude, ClientAntigravity} {
		snippet, err := ClientSnippet(client, root)
		if err != nil {
			t.Fatalf("ClientSnippet(%s) error = %v", client, err)
		}
		var parsed jsonMCPConfig
		if err := json.Unmarshal([]byte(snippet), &parsed); err != nil {
			t.Fatalf("ClientSnippet(%s) invalid JSON: %v\n%s", client, err, snippet)
		}
		srv, ok := parsed.MCPServers["eshu-local"]
		if !ok {
			t.Fatalf("ClientSnippet(%s) missing eshu-local server: %s", client, snippet)
		}
		if srv.Command != "eshu" || strings.Join(srv.Args, " ") != "local mcp --worktree /tmp/example-repo" {
			t.Errorf("ClientSnippet(%s) command/args = %q %v", client, srv.Command, srv.Args)
		}
	}

	codex, err := ClientSnippet(ClientCodex, root)
	if err != nil {
		t.Fatalf("ClientSnippet(codex) error = %v", err)
	}
	if !strings.Contains(codex, "[mcp_servers.eshu_local]") ||
		!strings.Contains(codex, `command = "eshu"`) ||
		!strings.Contains(codex, `args = ["local", "mcp", "--worktree", "/tmp/example-repo"]`) {
		t.Errorf("unexpected codex snippet:\n%s", codex)
	}

	if _, err := ClientSnippet("unsupported-ide", root); err == nil {
		t.Fatal("ClientSnippet(unsupported-ide) succeeded, want error")
	}
}

func TestInstallHooksRejectsControlCharactersInBinary(t *testing.T) {
	t.Parallel()

	repo := initTempGitRepo(t)
	_, err := InstallHooks(repo, HookOptions{
		Binary: "eshu\n# END ESHU LOCAL CODEGRAPH\necho injected",
	})
	if err == nil {
		t.Fatal("InstallHooks() accepted newline in --binary, want error")
	}
}

func TestInstallAndUninstallHooksRejectExternalCoreHooksPathByDefault(t *testing.T) {
	t.Parallel()

	repo := initTempGitRepo(t)
	externalDir := filepath.Join(t.TempDir(), "external-hooks")

	cfgCmd := exec.Command("git", "-C", repo, "config", "core.hooksPath", externalDir)
	if out, err := cfgCmd.CombinedOutput(); err != nil {
		t.Fatalf("git config core.hooksPath failed: %v (%s)", err, string(out))
	}

	// Default install must fail closed and must not create externalDir.
	if _, err := InstallHooks(repo, HookOptions{}); !errors.Is(err, ErrExternalHooksDir) {
		t.Fatalf("InstallHooks() with external core.hooksPath = %v, want ErrExternalHooksDir", err)
	}
	if _, err := os.Stat(externalDir); !os.IsNotExist(err) {
		t.Fatalf("refused InstallHooks() created external dir %s unexpectedly", externalDir)
	}

	// Default uninstall must also fail closed.
	if _, err := UninstallHooksWithOptions(repo, HookOptions{}); !errors.Is(err, ErrExternalHooksDir) {
		t.Fatalf("UninstallHooksWithOptions() with external core.hooksPath = %v, want ErrExternalHooksDir", err)
	}

	// Explicit opt-in succeeds for both install and uninstall.
	res, err := InstallHooks(repo, HookOptions{AllowExternalHooksDir: true})
	if err != nil {
		t.Fatalf("InstallHooks(AllowExternalHooksDir=true) error = %v", err)
	}
	if len(res.Hooks) != 2 || res.Hooks[0].Action != "installed" {
		t.Fatalf("unexpected external install result: %+v", res)
	}
	unRes, err := UninstallHooksWithOptions(repo, HookOptions{AllowExternalHooksDir: true})
	if err != nil {
		t.Fatalf("UninstallHooksWithOptions(AllowExternalHooksDir=true) error = %v", err)
	}
	if len(unRes.Hooks) != 2 || unRes.Hooks[0].Action != "removed" {
		t.Fatalf("unexpected external uninstall result: %+v", unRes)
	}
}

func TestInstallHooksRejectsSymlinkEscapeInGitHooksDir(t *testing.T) {
	t.Parallel()

	repo := initTempGitRepo(t)
	outsideDir := t.TempDir()
	defaultHooks := filepath.Join(repo, ".git", "hooks")
	if err := os.RemoveAll(defaultHooks); err != nil {
		t.Fatalf("RemoveAll(.git/hooks): %v", err)
	}
	if err := os.Symlink(outsideDir, defaultHooks); err != nil {
		t.Fatalf("Symlink(.git/hooks -> outside): %v", err)
	}

	if _, err := InstallHooks(repo, HookOptions{}); !errors.Is(err, ErrExternalHooksDir) {
		t.Fatalf("InstallHooks() with symlinked .git/hooks = %v, want ErrExternalHooksDir", err)
	}
	if _, err := os.Stat(filepath.Join(outsideDir, "post-commit")); !os.IsNotExist(err) {
		t.Fatalf("refused InstallHooks() wrote into symlink target %s", outsideDir)
	}
}

func TestInstallHooksRejectsDanglingAndHookFileSymlinkEscapes(t *testing.T) {
	t.Parallel()

	// 1. Dangling symlink at .git/hooks must be refused.
	repo1 := initTempGitRepo(t)
	hooks1 := filepath.Join(repo1, ".git", "hooks")
	if err := os.RemoveAll(hooks1); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "nonexistent-target"), hooks1); err != nil {
		t.Fatalf("Symlink dangling: %v", err)
	}
	if _, err := InstallHooks(repo1, HookOptions{}); !errors.Is(err, ErrExternalHooksDir) {
		t.Fatalf("dangling .git/hooks symlink = %v, want ErrExternalHooksDir", err)
	}

	// 2. Individual hook file symlinked outside .git must also be refused.
	repo2 := initTempGitRepo(t)
	outsideFile := filepath.Join(t.TempDir(), "escape-script")
	if err := os.WriteFile(outsideFile, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	hookFile := filepath.Join(repo2, ".git", "hooks", "post-commit")
	_ = os.Remove(hookFile)
	if err := os.Symlink(outsideFile, hookFile); err != nil {
		t.Fatalf("Symlink hook file: %v", err)
	}
	if _, err := InstallHooks(repo2, HookOptions{}); !errors.Is(err, ErrExternalHooksDir) {
		t.Fatalf("symlinked post-commit file = %v, want ErrExternalHooksDir", err)
	}
}

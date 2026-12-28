// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testrepo

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation"
)

// Repo is a throwaway git repository on a feature branch that is one commit
// ahead of main, with origin/main pointing at main so flagless capture has a
// base to resolve.
type Repo struct {
	Root string
}

// New creates a Repo with no extra files on main.
func New(t *testing.T) Repo { return NewWith(t, nil) }

// NewWith creates a Repo whose main also carries baseFiles.
func NewWith(t *testing.T, baseFiles map[string]string) Repo {
	t.Helper()
	root := RealPath(t, t.TempDir())
	f := Repo{Root: filepath.Join(root, "repo")}
	if err := os.Mkdir(f.Root, 0o700); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	f.Git(t, "init", "-q", "-b", "main")
	f.Git(t, "config", "user.name", "attestation-test")
	f.Git(t, "config", "user.email", "attestation-test@example.invalid")
	f.Git(t, "config", "commit.gpgsign", "false")
	f.Git(t, "config", "gc.auto", "0")
	f.Git(t, "config", "maintenance.auto", "false")
	f.Write(t, "product.txt", "base\n")
	for name, content := range baseFiles {
		f.Write(t, name, content)
	}
	f.Git(t, "add", "-A")
	f.Git(t, "commit", "-q", "-m", "base")
	f.Git(t, "update-ref", "refs/remotes/origin/main", "main")
	f.Git(t, "checkout", "-q", "-b", "feat/example")
	f.Write(t, "product.txt", "feature\n")
	f.Git(t, "add", "product.txt")
	f.Git(t, "commit", "-q", "-m", "feature")
	return f
}

// RealPath resolves symlinks in path, failing the test on error.
func RealPath(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("resolve %s: %v", path, err)
	}
	return resolved
}

// Git runs git in the repository and returns trimmed combined output.
func (f Repo) Git(t *testing.T, args ...string) string {
	t.Helper()
	return GitIn(t, f.Root, args...)
}

// GitIn runs git in dir with ambient repository pointers removed.
func GitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := Command(dir, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// Command builds a git command for dir with ambient pointers removed. The
// caller decides how to treat its exit status.
func Command(dir string, args ...string) *exec.Cmd {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...) // #nosec G204 -- fixed "git" binary; dir and args come from test code in this module.
	cmd.Env = attestation.GitEnv(os.Environ())
	return cmd
}

// Write writes content at name under the repository root.
func (f Repo) Write(t *testing.T, name, content string) {
	t.Helper()
	WriteFile(t, filepath.Join(f.Root, name), content)
}

// Head returns the checked-out commit.
func (f Repo) Head(t *testing.T) string { return f.Git(t, "rev-parse", "HEAD") }

// Commit writes one file and commits it.
func (f Repo) Commit(t *testing.T, name, content, message string) {
	t.Helper()
	f.Write(t, name, content)
	f.Git(t, "add", name)
	f.Git(t, "commit", "-q", "-m", message)
}

// SeedInputs writes the three review inputs at their default locations.
func (f Repo) SeedInputs(t *testing.T) attestation.Paths {
	t.Helper()
	paths, err := attestation.DefaultPaths(f.Root)
	if err != nil {
		t.Fatalf("DefaultPaths: %v", err)
	}
	WriteFile(t, paths.Claims, "title\x00body\n")
	WriteFile(t, paths.Packet, "review packet\n")
	WriteFile(t, paths.Verdict, "P0=0 P1=0 P2-blocking=0\n")
	return paths
}

// WriteFile writes content at path, creating parent directories.
func WriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

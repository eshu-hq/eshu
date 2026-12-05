// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// repoFixture is a throwaway git repository on a feature branch that is one
// commit ahead of main, with origin/main pointing at main so flagless capture
// has a base to resolve.
type repoFixture struct {
	root string
}

func newRepoFixture(t *testing.T) repoFixture { return newRepoFixtureWith(t, nil) }

// newRepoFixtureWith is newRepoFixture with extra files committed on main.
func newRepoFixtureWith(t *testing.T, baseFiles map[string]string) repoFixture {
	t.Helper()
	root := realPath(t, t.TempDir())
	f := repoFixture{root: filepath.Join(root, "repo")}
	if err := os.Mkdir(f.root, 0o700); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	f.git(t, "init", "-q", "-b", "main")
	f.git(t, "config", "user.name", "attestation-test")
	f.git(t, "config", "user.email", "attestation-test@example.invalid")
	f.git(t, "config", "commit.gpgsign", "false")
	f.write(t, "product.txt", "base\n")
	for name, content := range baseFiles {
		f.write(t, name, content)
	}
	f.git(t, "add", "-A")
	f.git(t, "commit", "-q", "-m", "base")
	f.git(t, "update-ref", "refs/remotes/origin/main", "main")
	f.git(t, "checkout", "-q", "-b", "feat/example")
	f.write(t, "product.txt", "feature\n")
	f.git(t, "add", "product.txt")
	f.git(t, "commit", "-q", "-m", "feature")
	return f
}

func realPath(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("resolve %s: %v", path, err)
	}
	return resolved
}

func (f repoFixture) git(t *testing.T, args ...string) string {
	t.Helper()
	return gitIn(t, f.root, args...)
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = gitEnv(os.Environ())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f repoFixture) write(t *testing.T, name, content string) {
	t.Helper()
	writeFile(t, filepath.Join(f.root, name), content)
}

func (f repoFixture) head(t *testing.T) string { return f.git(t, "rev-parse", "HEAD") }

// seedInputs writes the three review inputs at their default locations.
func (f repoFixture) seedInputs(t *testing.T) Paths {
	t.Helper()
	paths, err := DefaultPaths(f.root)
	if err != nil {
		t.Fatalf("DefaultPaths: %v", err)
	}
	writeFile(t, paths.Claims, "title\x00body\n")
	writeFile(t, paths.Packet, "review packet\n")
	writeFile(t, paths.Verdict, "P0=0 P1=0 P2-blocking=0\n")
	return paths
}

func (f repoFixture) commit(t *testing.T, name, content, message string) {
	t.Helper()
	f.write(t, name, content)
	f.git(t, "add", name)
	f.git(t, "commit", "-q", "-m", message)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// gitCommand builds a git command for dir with ambient pointers removed. The
// caller decides how to treat its exit status.
func gitCommand(dir string, args ...string) *exec.Cmd {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = gitEnv(os.Environ())
	return cmd
}

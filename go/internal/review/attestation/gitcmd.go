// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// gitRepo runs git against one explicit checkout with ambient repository
// pointers removed.
type gitRepo struct {
	root string
}

func (g gitRepo) output(args ...string) ([]byte, error) {
	// #nosec G204 -- the executable is the literal git; arguments are fixed
	// attestation operations plus the operator-selected repository and base.
	cmd := exec.Command("git", append([]string{"-C", g.root}, args...)...)
	cmd.Env = gitEnv(os.Environ())
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

func (g gitRepo) text(args ...string) (string, error) {
	out, err := g.output(args...)
	return strings.TrimSpace(string(out)), err
}

// branch returns the short name of the checked-out branch.
func (g gitRepo) branch() (string, error) {
	name, err := g.text("symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil || name == "" {
		return "", fmt.Errorf("HEAD must be a named branch")
	}
	return name, nil
}

// gitEnv removes ambient repository pointers so the explicit repo root is the
// only checkout an attestation can bind. Git exports GIT_DIR to pre-push hooks
// in linked worktrees; review attestation always describes the committed tree
// and must not honor a pending or foreign index.
func gitEnv(env []string) []string {
	retargeting := map[string]struct{}{
		"GIT_DIR":                          {},
		"GIT_WORK_TREE":                    {},
		"GIT_COMMON_DIR":                   {},
		"GIT_INDEX_FILE":                   {},
		"GIT_OBJECT_DIRECTORY":             {},
		"GIT_ALTERNATE_OBJECT_DIRECTORIES": {},
		"GIT_NAMESPACE":                    {},
		"GIT_CEILING_DIRECTORIES":          {},
		"GIT_DISCOVERY_ACROSS_FILESYSTEM":  {},
	}
	kept := make([]string, 0, len(env))
	for _, entry := range env {
		name, _, ok := strings.Cut(entry, "=")
		if ok {
			if _, drop := retargeting[name]; drop {
				continue
			}
		}
		kept = append(kept, entry)
	}
	return kept
}

// exitStatus runs git and reports its exit code. A non-zero exit is not an
// error here: callers such as git merge-tree and git grep use it as an answer.
// err is non-nil only when git could not be run at all.
func (g gitRepo) exitStatus(args ...string) (stdout []byte, code int, err error) {
	// #nosec G204 -- the executable is the literal git; arguments are fixed
	// attestation operations plus commits and paths read from the repository.
	cmd := exec.Command("git", append([]string{"-C", g.root}, args...)...)
	cmd.Env = gitEnv(os.Environ())
	out, runErr := cmd.Output()
	if runErr == nil {
		return out, 0, nil
	}
	var exit *exec.ExitError
	if errors.As(runErr, &exit) {
		return out, exit.ExitCode(), nil
	}
	return nil, -1, fmt.Errorf("git %s: %w", strings.Join(args, " "), runErr)
}

// isAncestor reports whether ancestor is an ancestor of (or equal to) commit.
func (g gitRepo) isAncestor(ancestor, commit string) (bool, error) {
	_, code, err := g.exitStatus("merge-base", "--is-ancestor", ancestor, commit)
	if err != nil {
		return false, err
	}
	switch code {
	case 0:
		return true, nil
	case 1:
		return false, nil
	default:
		return false, fmt.Errorf("git merge-base --is-ancestor %s %s exited %d", shortHash(ancestor), shortHash(commit), code)
	}
}

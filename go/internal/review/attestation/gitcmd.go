// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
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

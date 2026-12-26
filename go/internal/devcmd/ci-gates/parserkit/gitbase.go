// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import (
	"bytes"
	"fmt"
	"io"
	"os/exec"
	"strings"
)

func gitOutput(repoRoot string, args ...string) ([]byte, error) {
	fullArgs := append([]string{"-C", repoRoot}, args...)
	// #nosec G204 -- executable is the literal "git" with controlled internal arguments.
	cmd := exec.Command("git", fullArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

func gitRun(repoRoot string, args ...string) error {
	_, err := gitOutput(repoRoot, args...)
	return err
}

// resolveMergeRefParent returns the first parent of a pull-request merge ref
// when running under GITHUB_EVENT_NAME=pull_request on a two-parent HEAD whose
// first parent commit object exists locally (#10222).
func resolveMergeRefParent(repoRoot, githubEventName string) string {
	if githubEventName != "pull_request" {
		return ""
	}
	out, err := gitOutput(repoRoot, "rev-list", "--parents", "-n", "1", "HEAD")
	if err != nil {
		return ""
	}
	fields := strings.Fields(strings.TrimSpace(string(out)))
	if len(fields) != 3 {
		return ""
	}
	parent1 := fields[1]
	if err := gitRun(repoRoot, "cat-file", "-e", parent1+"^{commit}"); err != nil {
		return ""
	}
	return parent1
}

// fetchBase fetches a base refspec without shallowing a full clone (#8078).
func fetchBase(repoRoot, refspec string) error {
	out, err := gitOutput(repoRoot, "rev-parse", "--is-shallow-repository")
	if err == nil && strings.TrimSpace(string(out)) == "false" {
		return gitRun(repoRoot, "fetch", "--no-tags", "origin", refspec)
	}
	return gitRun(repoRoot, "fetch", "--no-tags", "--depth=1", "origin", refspec)
}

// resolveDiffBase resolves the commit to diff HEAD against in precedence order:
// explicit override (or PR merge-ref parent) -> origin/$GITHUB_BASE_REF ->
// merge-base with origin/main -> HEAD~1. Returns "" if no base is available.
func resolveDiffBase(repoRoot, explicitBase, githubEventName, githubBaseRef string, stdout io.Writer) string {
	base := explicitBase
	if base == "" {
		base = resolveMergeRefParent(repoRoot, githubEventName)
	}

	if base == "" && githubBaseRef != "" {
		refspec := fmt.Sprintf("%s:refs/remotes/origin/%s", githubBaseRef, githubBaseRef)
		_ = fetchBase(repoRoot, refspec)
		if gitRun(repoRoot, "rev-parse", "--verify", "origin/"+githubBaseRef) == nil {
			base = "origin/" + githubBaseRef
		}
	}

	if base == "" {
		if gitRun(repoRoot, "rev-parse", "--verify", "origin/main") == nil {
			mbOut, mbErr := gitOutput(repoRoot, "merge-base", "origin/main", "HEAD")
			headOut, headErr := gitOutput(repoRoot, "rev-parse", "HEAD")
			mb := strings.TrimSpace(string(mbOut))
			head := strings.TrimSpace(string(headOut))
			if mbErr == nil && headErr == nil && mb != "" && mb != head {
				base = mb
			}
		}
	}

	if base == "" {
		if gitRun(repoRoot, "rev-parse", "--verify", "HEAD~1") == nil {
			base = "HEAD~1"
		} else {
			_, _ = fmt.Fprintf(stdout, "verify-parser-relationship-kit: no base commit available, skipping diff checks\n")
			return ""
		}
	}

	return base
}

func resolveChangedFiles(repoRoot, base string) ([]string, error) {
	if base == "" {
		return nil, nil
	}
	out, err := gitOutput(repoRoot, "diff", "--name-only", base+"...HEAD")
	if err != nil {
		out, err = gitOutput(repoRoot, "diff", "--name-only", base, "HEAD")
		if err != nil {
			return nil, fmt.Errorf("resolve changed files against base %q: %w", base, err)
		}
	}
	var files []string
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimRight(line, "\r")
		if line != "" {
			files = append(files, line)
		}
	}
	return files, nil
}

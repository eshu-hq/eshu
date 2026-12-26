// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package webhook

import "testing"

// TestJenkinsTargetSHAPrefersAfterOverGitCommit pins the Wave 2 migration of
// jenkinsTargetSHA to textutil.FirstNonEmpty: the SHA is the first non-blank
// of after, git commit, then commit, with surrounding whitespace trimmed.
func TestJenkinsTargetSHAPrefersAfterOverGitCommit(t *testing.T) {
	t.Parallel()

	after := jenkinsPayload{After: "sha-after", GitCommit: "sha-git", Commit: "sha-c"}
	if got := jenkinsTargetSHA(after); got != "sha-after" {
		t.Fatalf("jenkinsTargetSHA(after) = %q, want the after SHA", got)
	}

	git := jenkinsPayload{After: "   ", GitCommit: "  sha-git  ", Commit: "sha-c"}
	if got := jenkinsTargetSHA(git); got != "sha-git" {
		t.Fatalf("jenkinsTargetSHA(blank after) = %q, want the trimmed git commit", got)
	}

	commit := jenkinsPayload{Commit: "  sha-c  "}
	if got := jenkinsTargetSHA(commit); got != "sha-c" {
		t.Fatalf("jenkinsTargetSHA(commit only) = %q, want the trimmed commit", got)
	}

	if got := jenkinsTargetSHA(jenkinsPayload{}); got != "" {
		t.Fatalf("jenkinsTargetSHA(empty) = %q, want empty", got)
	}
}

// TestGithubCommonDefaultBranchFallsBack pins the companion Wave 2 migration
// of the repository common() helpers to textutil.FirstNonEmpty: a padded
// default branch is trimmed, and a blank one falls back to the caller
// default.
func TestGithubCommonDefaultBranchFallsBack(t *testing.T) {
	t.Parallel()

	trimmed := githubRepository{FullName: "o/r", DefaultBranch: "  main  "}
	if got := trimmed.common("fallback"); got.defaultBranch != "main" {
		t.Fatalf("defaultBranch = %q, want the trimmed branch", got.defaultBranch)
	}

	blank := githubRepository{FullName: "o/r"}
	if got := blank.common("fallback"); got.defaultBranch != "fallback" {
		t.Fatalf("defaultBranch = %q, want the caller fallback", got.defaultBranch)
	}
}

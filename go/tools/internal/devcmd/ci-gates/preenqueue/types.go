// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package preenqueue

import (
	"errors"
	"fmt"
	"io"
	"strings"
)

const defaultReviewdAuthors = "reviewd[bot],eshu-reviewd[bot]"

// ExitError carries the process exit code (1 for arm failure, 2 for usage or
// setup error) and whether Run already printed diagnostics for the caller.
type ExitError struct {
	Code    int
	Message string
	Printed bool
}

func (e *ExitError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("exit status %d", e.Code)
}

// ExitCode maps an error returned by Run to its CLI exit code (0, 1, or 2).
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *ExitError
	if errors.As(err, &exitErr) {
		return exitErr.Code
	}
	return 1
}

// IsPrinted reports whether Run already emitted user-facing output for err.
func IsPrinted(err error) bool {
	var exitErr *ExitError
	return errors.As(err, &exitErr) && exitErr.Printed
}

// Disposition records one --dispositioned <context>=<issue-or-reason> flag.
type Disposition struct {
	Context string
	Reason  string
}

// PRInfo models the fields fetched from `gh pr view`.
type PRInfo struct {
	State            string   `json:"state"`
	IsDraft          bool     `json:"isDraft"`
	HeadRefOID       string   `json:"headRefOid"`
	MergeStateStatus string   `json:"mergeStateStatus"`
	Title            string   `json:"title"`
	Body             string   `json:"body"`
	Files            []PRFile `json:"files"`
	Reviews          []Review `json:"reviews"`
}

// PRFile models one file entry on a PR.
type PRFile struct {
	Path string `json:"path"`
}

// Review models one PR review entry.
type Review struct {
	State  string       `json:"state"`
	Author ReviewAuthor `json:"author"`
	Body   string       `json:"body"`
}

// ReviewAuthor models the login on a PR review.
type ReviewAuthor struct {
	Login string `json:"login"`
}

// QueueInfo models the GraphQL mergeQueue response.
type QueueInfo struct {
	HasNextPage bool         `json:"hasNextPage"`
	Entries     []QueueEntry `json:"entries"`
}

// QueueEntry models one entry in the merge queue.
type QueueEntry struct {
	Position   int    `json:"position"`
	HeadCommit string `json:"headCommit"`
	PRNumber   int    `json:"prNumber"`
}

// CheckRun models one REST check-runs row.
type CheckRun struct {
	ID          *int64 `json:"id"`
	Name        string `json:"name"`
	Status      string `json:"status"`
	Conclusion  string `json:"conclusion"`
	CompletedAt string `json:"completed_at"`
	Suite       int64  `json:"suite"`
}

// CommitStatus models one REST commit-status row.
type CommitStatus struct {
	Context string `json:"context"`
	State   string `json:"state"`
}

// ReviewThreadsInfo models the GraphQL reviewThreads response.
type ReviewThreadsInfo struct {
	TotalCount  int    `json:"totalCount"`
	HasNextPage bool   `json:"hasNextPage"`
	Nodes       []bool `json:"nodes"` // isResolved per thread
}

// CommitMessage models one commit from `git log`.
type CommitMessage struct {
	SHA     string
	Subject string
	Body    string
}

// GHClient abstracts read-only GitHub API calls for hermetic testing.
type GHClient interface {
	RepoSlug() (string, error)
	ViewPR(repo string, pr int) (*PRInfo, error)
	ViewPRFiles(repo string, pr int) ([]string, error)
	MergeQueue(owner, name string) (*QueueInfo, error)
	CheckRuns(repo, sha string, filterAll bool) ([]CheckRun, error)
	CommitStatuses(repo, sha string) ([]CommitStatus, error)
	ReviewThreads(owner, name string, pr int) (*ReviewThreadsInfo, error)
}

// GitClient abstracts read-only local git commands for hermetic testing.
type GitClient interface {
	EnsureCommit(remote, sha string) error
	FetchMain(remote string) error
	RevParse(ref string) (string, error)
	MergeBase(a, b string) (string, error)
	MergeTree(base, head string) (string, error)
	RevListCount(rangeSpec string) (int, error)
	DiffNameOnly(from, to string) ([]string, error)
	LogMessages(rangeSpec string) ([]CommitMessage, error)
	CommonDir(repoRoot string) (string, error)
}

// ContextLoader loads ruleset-required and manifest check contexts.
type ContextLoader interface {
	Load(repoRoot string) (ruleset []string, manifest []string, err error)
}

// ShapeChecker resolves and runs the publish skill's check-shape.sh --pr.
type ShapeChecker interface {
	Resolve(repoRoot string) (string, error)
	Run(scriptPath, body string) (output string, exitCode int, err error)
}

// PatternLoader returns the shared AI-attribution and private-identifier regexes.
type PatternLoader interface {
	LoadPatterns(repoRoot string) (aiPattern, privatePattern string, err error)
}

// Deps bundles injectable boundaries so tests run hermetically without network.
type Deps struct {
	GH          GHClient
	Git         GitClient
	Contexts    ContextLoader
	Shape       ShapeChecker
	Patterns    PatternLoader
	Getenv      func(string) string
	RepoRootFn  func(explicit string) (string, error)
	PreflightFn func() error
}

type defaultDirBinder interface {
	bindDefaultDir(dir string)
}

type reporter struct {
	stdout io.Writer
	failed []string
}

func (r *reporter) pass(arm, msg string) {
	_, _ = fmt.Fprintf(r.stdout, "PASS %-11s %s\n", arm, msg)
}

func (r *reporter) fail(arm, msg string) {
	_, _ = fmt.Fprintf(r.stdout, "FAIL %-11s %s\n", arm, msg)
	r.failed = append(r.failed, arm)
}

func (r *reporter) note(arm, msg string) {
	_, _ = fmt.Fprintf(r.stdout, "     %-11s %s\n", arm, msg)
}

func parseDisposition(val string) (Disposition, error) {
	eq := strings.IndexByte(val, '=')
	if eq < 0 {
		return Disposition{}, fmt.Errorf("missing '='")
	}
	ctx := val[:eq]
	reason := val[eq+1:]
	if strings.TrimSpace(ctx) == "" || strings.TrimSpace(reason) == "" {
		return Disposition{}, fmt.Errorf("blank context or reason")
	}
	if strings.ContainsAny(ctx, "\t\r\n") {
		return Disposition{}, fmt.Errorf("invalid control character in context")
	}
	return Disposition{Context: ctx, Reason: reason}, nil
}

func writeUsage(w io.Writer) {
	lines := []string{
		"usage: ci-gates pre-enqueue-check [--repo-root <path>] [--dispositioned <context>=<issue-or-reason>]... <pr-number> <expected-head-sha>",
		"",
		"Read-only, fail-closed pre-enqueue check. Arms (each prints PASS or FAIL):",
		"  pr-state        PR is OPEN, not draft, headRefOid == <expected-head-sha>",
		"  merge-main      git merge-tree --write-tree origin/main <head> is clean;",
		"                  notes base drift (commits past the merge base, files",
		"                  both sides changed; e.g. docs/internal/gates/registry.md)",
		"  merge-queue     clean against the main merge-queue tip (the last queued",
		"                  entry that is not this PR); prints file overlap per queued",
		"                  PR; an empty or absent queue (main has none) passes with",
		`                  "queue empty"`,
		"  checks          check runs for the head via REST check-runs API. Every",
		"                  context in `ci-gates contexts --ruleset-only` (check run or",
		"                  commit status, including reviewd) == success; a non-required",
		"                  check is a note while pending or absent; any latest-attempt",
		"                  completed red check run, unclassified conclusion, failure/error",
		"                  commit status, or pending/expected reviewd or reviewd/*",
		"                  commit status FAILS and cannot be waived with --dispositioned;",
		"                  a superseded red attempt of a non-ruleset, non-reviewd check",
		"                  whose latest attempt on HEAD is green fails unless",
		"                  --dispositioned names it with a linked root-cause or flake issue",
		"  threads         unresolved review threads == 0 and the latest non-dismissed",
		"                  reviewd review on HEAD (authored by ESHU_REVIEWD_AUTHORS)",
		"                  is not blocking",
		"  body            at least one issue reference (#N) or closing keyword,",
		"                  no AI attribution (scripts/lib/common/ai-attribution-pattern.sh),",
		"                  and no environment or organization identifier",
		"                  (scripts/lib/common/private-identifier-pattern.sh)",
		"  shape           the publish skill's check-shape.sh --pr on the body prints no",
		"                  FAIL line (#12129); a missing install exits 2, never skips",
		"  closing         no closing keyword in the PR title, body or branch commits",
		"                  unless line 1 of the body declares that issue (Fixes #N.)",
		"",
		"Exit: 0 all arms PASS; 1 any arm FAIL; 2 usage, missing tool, or ci-gates unreadable.",
		"",
		"Environment:",
		"  GH_TOKEN                 gh auth token",
		"  ESHU_REVIEWD_AUTHORS     comma-separated GitHub logins trusted to post reviewd",
		"                           verdict markers (default: reviewd[bot],eshu-reviewd[bot])",
		"  PRE_ENQUEUE_REPO         owner/name override (default: gh repo view)",
		"  PRE_ENQUEUE_REMOTE       git remote to fetch from (default: origin)",
		"  PRE_ENQUEUE_CI_GATES     ci-gates command override (default: in-process cigates)",
		"  PRE_ENQUEUE_REGISTRY     registry path (default: <repo>/specs/ci-gates.v1.yaml)",
		"  PRE_ENQUEUE_CHECK_SHAPE  check-shape.sh path override",
		"  GH, GIT                  command overrides for testing (default: gh, git)",
	}
	for _, line := range lines {
		_, _ = fmt.Fprintln(w, line)
	}
}

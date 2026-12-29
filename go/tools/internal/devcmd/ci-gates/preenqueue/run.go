// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package preenqueue

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	numericPRRE = regexp.MustCompile(`^[0-9]+$`)
	fullSHARE   = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// Run executes the pre-enqueue-check CLI using real git/gh/check-shape tools.
func Run(args []string, stdout, stderr io.Writer) error {
	return RunWithDeps(args, defaultDeps(os.Getenv), stdout, stderr)
}

type cliOpts struct {
	prNum        int
	want         string
	repoRootFlag string
	dispositions []Disposition
}

// RunWithDeps executes pre-enqueue-check with injected boundaries for testing.
func RunWithDeps(args []string, deps Deps, stdout, stderr io.Writer) error {
	if deps.Getenv == nil {
		deps.Getenv = os.Getenv
	}
	opts, err := parseCLIArgs(args, stderr)
	if err != nil {
		return err
	}

	if deps.PreflightFn != nil {
		if err := deps.PreflightFn(); err != nil {
			_, _ = fmt.Fprintln(stderr, err.Error())
			return &ExitError{Code: 2, Printed: true}
		}
	}

	repoRoot, err := deps.RepoRootFn(opts.repoRootFlag)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "pre-enqueue-check: cannot resolve repo root: %v\n", err)
		return &ExitError{Code: 2, Printed: true}
	}
	if binder, ok := deps.Git.(defaultDirBinder); ok {
		binder.bindDefaultDir(repoRoot)
	}
	if binder, ok := deps.GH.(defaultDirBinder); ok {
		binder.bindDefaultDir(repoRoot)
	}

	repo := deps.Getenv("PRE_ENQUEUE_REPO")
	if repo == "" {
		repo, _ = deps.GH.RepoSlug()
	}
	if repo == "" || !strings.Contains(repo, "/") {
		_, _ = fmt.Fprintln(stderr, "pre-enqueue-check: cannot resolve the repo slug (set PRE_ENQUEUE_REPO=owner/name)")
		return &ExitError{Code: 2, Printed: true}
	}
	slash := strings.IndexByte(repo, '/')
	owner, name := repo[:slash], repo[slash+1:]

	rulesetContexts, manifestContexts, err := deps.Contexts.Load(repoRoot)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "pre-enqueue-check: cannot read the ruleset-required contexts (%v); set PRE_ENQUEUE_CI_GATES or run from a checkout with Go\n", err)
		return &ExitError{Code: 2, Printed: true}
	}

	shapeScript, err := deps.Shape.Resolve(repoRoot)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "pre-enqueue-check: %v\n", err)
		return &ExitError{Code: 2, Printed: true}
	}

	remote := deps.Getenv("PRE_ENQUEUE_REMOTE")
	if remote == "" {
		remote = "origin"
	}

	rep := &reporter{stdout: stdout}

	prInfo, prFiles := runPRStateArm(rep, deps.GH, repo, opts.prNum, opts.want)
	headOK, mb, base := runMergeMainArm(rep, deps.Git, remote, opts.want)
	inGroup := runMergeQueueArm(rep, deps, owner, name, repo, remote, opts.want, opts.prNum, prFiles, headOK)
	runChecksArm(rep, deps.GH, repo, opts.want, prInfo, inGroup, rulesetContexts, manifestContexts, opts.dispositions)

	authorsCSV := deps.Getenv("ESHU_REVIEWD_AUTHORS")
	if authorsCSV == "" {
		authorsCSV = defaultReviewdAuthors
	}
	runThreadsArm(rep, deps.GH, owner, name, opts.prNum, opts.want, prInfo, authorsCSV)

	aiPat, privPat, patErr := deps.Patterns.LoadPatterns(repoRoot)
	runBodyArm(rep, prInfo.Body, aiPat, privPat, patErr)
	runShapeArm(rep, deps.Shape, shapeScript, prInfo.Body)
	runClosingArm(rep, deps.Git, prInfo.Title, prInfo.Body, mb, opts.want, base)

	if len(rep.failed) == 0 {
		_, _ = fmt.Fprintf(stdout, "pre-enqueue-check: PASS #%d @ %s\n", opts.prNum, opts.want)
		return nil
	}
	_, _ = fmt.Fprintf(stdout, "pre-enqueue-check: FAIL #%d @ %s (failed: %s)\n", opts.prNum, opts.want, strings.Join(rep.failed, " "))
	return &ExitError{Code: 1, Message: fmt.Sprintf("failed arms: %s", strings.Join(rep.failed, ", ")), Printed: true}
}

func parseCLIArgs(args []string, stderr io.Writer) (cliOpts, error) {
	var opts cliOpts
	var positional []string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--dispositioned":
			if i+1 >= len(args) {
				writeUsage(stderr)
				return cliOpts{}, &ExitError{Code: 2, Printed: true}
			}
			i++
			d, err := parseDisposition(args[i])
			if err != nil {
				_, _ = fmt.Fprintf(stderr, "pre-enqueue-check: --dispositioned wants <context>=<issue-or-reason>, got '%s'\n", args[i])
				writeUsage(stderr)
				return cliOpts{}, &ExitError{Code: 2, Printed: true}
			}
			opts.dispositions = append(opts.dispositions, d)
		case strings.HasPrefix(arg, "--dispositioned="):
			val := strings.TrimPrefix(arg, "--dispositioned=")
			d, err := parseDisposition(val)
			if err != nil {
				_, _ = fmt.Fprintf(stderr, "pre-enqueue-check: --dispositioned wants <context>=<issue-or-reason>, got '%s'\n", val)
				writeUsage(stderr)
				return cliOpts{}, &ExitError{Code: 2, Printed: true}
			}
			opts.dispositions = append(opts.dispositions, d)
		case arg == "--repo-root":
			if i+1 >= len(args) {
				writeUsage(stderr)
				return cliOpts{}, &ExitError{Code: 2, Printed: true}
			}
			i++
			opts.repoRootFlag = args[i]
		case strings.HasPrefix(arg, "--repo-root="):
			opts.repoRootFlag = strings.TrimPrefix(arg, "--repo-root=")
		case strings.HasPrefix(arg, "-"):
			writeUsage(stderr)
			return cliOpts{}, &ExitError{Code: 2, Printed: true}
		default:
			positional = append(positional, arg)
		}
	}

	if len(positional) != 2 {
		writeUsage(stderr)
		return cliOpts{}, &ExitError{Code: 2, Printed: true}
	}
	prStr, want := positional[0], positional[1]
	if !numericPRRE.MatchString(prStr) {
		_, _ = fmt.Fprintf(stderr, "pre-enqueue-check: pr-number must be numeric, got '%s'\n", prStr)
		return cliOpts{}, &ExitError{Code: 2, Printed: true}
	}
	if !fullSHARE.MatchString(want) {
		_, _ = fmt.Fprintf(stderr, "pre-enqueue-check: expected-head-sha must be a full 40-hex SHA, got '%s'\n", want)
		return cliOpts{}, &ExitError{Code: 2, Printed: true}
	}
	prNum, err := strconv.Atoi(prStr)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "pre-enqueue-check: pr-number must be numeric, got '%s'\n", prStr)
		return cliOpts{}, &ExitError{Code: 2, Printed: true}
	}
	opts.prNum = prNum
	opts.want = want
	return opts, nil
}

func runPRStateArm(rep *reporter, gh GHClient, repo string, prNum int, want string) (*PRInfo, []string) {
	prInfo, prErr := gh.ViewPR(repo, prNum)
	if prErr != nil || prInfo == nil {
		rep.fail("pr-state", fmt.Sprintf("gh pr view %d returned no PR JSON", prNum))
		prInfo = &PRInfo{}
	} else {
		state := prInfo.State
		if state == "" {
			state = "?"
		}
		head := prInfo.HeadRefOID
		if head == "" {
			head = "?"
		}
		switch {
		case state != "OPEN":
			rep.fail("pr-state", fmt.Sprintf("state=%s, want OPEN", state))
		case prInfo.IsDraft:
			rep.fail("pr-state", "isDraft=true, want false")
		case head != want:
			rep.fail("pr-state", fmt.Sprintf("headRefOid=%s != expected %s", head, want))
		default:
			rep.pass("pr-state", fmt.Sprintf("OPEN, ready, head %s", want))
		}
	}
	prFiles := make([]string, 0, len(prInfo.Files))
	for _, f := range prInfo.Files {
		if f.Path != "" {
			prFiles = append(prFiles, f.Path)
		}
	}
	return prInfo, uniqueSorted(prFiles)
}

func runMergeMainArm(rep *reporter, git GitClient, remote, want string) (headOK bool, mb, base string) {
	headOK = git.EnsureCommit(remote, want) == nil
	if err := git.FetchMain(remote); err != nil {
		rep.fail("merge-main", fmt.Sprintf("git fetch %s main failed", remote))
		return headOK, "", ""
	}
	if !headOK {
		rep.fail("merge-main", fmt.Sprintf("head %s not fetchable from %s", want, remote))
		return headOK, "", ""
	}
	base, _ = git.RevParse(remote + "/main")
	mb, _ = git.MergeBase(base, want)
	if mb == "" {
		rep.fail("merge-main", fmt.Sprintf("no merge base between %s/main and %s", remote, want))
		return headOK, mb, base
	}
	if out, err := git.MergeTree(base, want); err == nil {
		rep.pass("merge-main", fmt.Sprintf("clean against %s/main %s", remote, base))
	} else {
		rep.fail("merge-main", fmt.Sprintf("conflict against %s/main %s: %s", remote, base, conflictSummary(out)))
	}
	ahead, err1 := git.RevListCount(mb + ".." + base)
	mainFiles, err2 := git.DiffNameOnly(mb, base)
	headFiles, err3 := git.DiffNameOnly(mb, want)
	if err1 == nil && err2 == nil && err3 == nil {
		both := intersectSorted(uniqueSorted(mainFiles), uniqueSorted(headFiles))
		bothStr := "none"
		if len(both) > 0 {
			bothStr = strings.Join(both, ",")
		}
		rep.note("merge-main", fmt.Sprintf("base drift: %d commit(s) on %s/main since the merge base; files changed on both sides: %s", ahead, remote, bothStr))
	} else {
		rep.fail("merge-main", fmt.Sprintf("base drift could not be computed from merge base %s", mb))
	}
	return headOK, mb, base
}

func runMergeQueueArm(
	rep *reporter,
	deps Deps,
	owner, name, repo, remote, want string,
	prNum int,
	prFiles []string,
	headOK bool,
) bool {
	inGroup := false
	queueInfo, qErr := deps.GH.MergeQueue(owner, name)
	if qErr != nil || queueInfo == nil {
		rep.fail("merge-queue", "merge-queue GraphQL read failed")
		return false
	}
	if queueInfo.HasNextPage {
		rep.fail("merge-queue", "queue has more than 100 entries; cannot see the tip")
		return false
	}
	var others []QueueEntry
	for _, e := range queueInfo.Entries {
		if e.PRNumber == prNum {
			inGroup = true
		} else {
			others = append(others, e)
		}
	}
	if inGroup {
		rep.note("merge-queue", fmt.Sprintf("PR #%d is already queued", prNum))
	}
	sort.Slice(others, func(i, j int) bool { return others[i].Position < others[j].Position })
	if len(others) == 0 {
		rep.pass("merge-queue", "queue empty")
		return inGroup
	}
	for _, o := range others {
		qFiles, _ := deps.GH.ViewPRFiles(repo, o.PRNumber)
		overlap := intersectSorted(prFiles, uniqueSorted(qFiles))
		overlapStr := "none"
		if len(overlap) > 0 {
			overlapStr = strings.Join(overlap, ",")
		}
		rep.note("merge-queue", fmt.Sprintf("queued #%d (position %d) file overlap: %s", o.PRNumber, o.Position, overlapStr))
	}
	tip := others[len(others)-1]
	switch {
	case tip.HeadCommit == "":
		rep.fail("merge-queue", fmt.Sprintf("queue tip (#%d) has no headCommit", tip.PRNumber))
	case deps.Git.EnsureCommit(remote, tip.HeadCommit) != nil:
		rep.fail("merge-queue", fmt.Sprintf("queue tip %s (#%d) not fetchable from %s", tip.HeadCommit, tip.PRNumber, remote))
	case !headOK:
		rep.fail("merge-queue", fmt.Sprintf("head %s not fetchable from %s", want, remote))
	default:
		if out, err := deps.Git.MergeTree(tip.HeadCommit, want); err == nil {
			rep.pass("merge-queue", fmt.Sprintf("clean against queue tip %s (#%d)", tip.HeadCommit, tip.PRNumber))
		} else {
			rep.fail("merge-queue", fmt.Sprintf("conflict against queue tip %s (#%d): %s", tip.HeadCommit, tip.PRNumber, conflictSummary(out)))
		}
	}
	return inGroup
}

func conflictSummary(out string) string {
	lines := strings.Split(out, "\n")
	if len(lines) <= 1 {
		return ""
	}
	end := 6
	if len(lines) < end {
		end = len(lines)
	}
	return strings.Join(lines[1:end], " ") + " "
}

func intersectSorted(a, b []string) []string {
	bSet := toSet(b)
	var out []string
	for _, x := range a {
		if _, ok := bSet[x]; ok {
			out = append(out, x)
		}
	}
	return out
}

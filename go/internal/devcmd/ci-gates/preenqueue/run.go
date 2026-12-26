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

// RunWithDeps executes pre-enqueue-check with injected boundaries for testing.
func RunWithDeps(args []string, deps Deps, stdout, stderr io.Writer) error {
	if deps.Getenv == nil {
		deps.Getenv = os.Getenv
	}
	var dispositions []Disposition
	var positional []string
	repoRootFlag := ""

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--dispositioned":
			if i+1 >= len(args) {
				writeUsage(stderr)
				return &ExitError{Code: 2, Printed: true}
			}
			i++
			d, err := parseDisposition(args[i])
			if err != nil {
				_, _ = fmt.Fprintf(stderr, "pre-enqueue-check: --dispositioned wants <context>=<issue-or-reason>, got '%s'\n", args[i])
				writeUsage(stderr)
				return &ExitError{Code: 2, Printed: true}
			}
			dispositions = append(dispositions, d)
		case strings.HasPrefix(arg, "--dispositioned="):
			val := strings.TrimPrefix(arg, "--dispositioned=")
			d, err := parseDisposition(val)
			if err != nil {
				_, _ = fmt.Fprintf(stderr, "pre-enqueue-check: --dispositioned wants <context>=<issue-or-reason>, got '%s'\n", val)
				writeUsage(stderr)
				return &ExitError{Code: 2, Printed: true}
			}
			dispositions = append(dispositions, d)
		case arg == "--repo-root":
			if i+1 >= len(args) {
				writeUsage(stderr)
				return &ExitError{Code: 2, Printed: true}
			}
			i++
			repoRootFlag = args[i]
		case strings.HasPrefix(arg, "--repo-root="):
			repoRootFlag = strings.TrimPrefix(arg, "--repo-root=")
		case strings.HasPrefix(arg, "-"):
			writeUsage(stderr)
			return &ExitError{Code: 2, Printed: true}
		default:
			positional = append(positional, arg)
		}
	}

	if len(positional) != 2 {
		writeUsage(stderr)
		return &ExitError{Code: 2, Printed: true}
	}
	prStr, want := positional[0], positional[1]
	if !numericPRRE.MatchString(prStr) {
		_, _ = fmt.Fprintf(stderr, "pre-enqueue-check: pr-number must be numeric, got '%s'\n", prStr)
		return &ExitError{Code: 2, Printed: true}
	}
	if !fullSHARE.MatchString(want) {
		_, _ = fmt.Fprintf(stderr, "pre-enqueue-check: expected-head-sha must be a full 40-hex SHA, got '%s'\n", want)
		return &ExitError{Code: 2, Printed: true}
	}
	prNum, err := strconv.Atoi(prStr)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "pre-enqueue-check: pr-number must be numeric, got '%s'\n", prStr)
		return &ExitError{Code: 2, Printed: true}
	}

	if deps.PreflightFn != nil {
		if err := deps.PreflightFn(); err != nil {
			_, _ = fmt.Fprintln(stderr, err.Error())
			return &ExitError{Code: 2, Printed: true}
		}
	}

	repoRoot, err := deps.RepoRootFn(repoRootFlag)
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

	// --- arm 1: pr-state ---
	prInfo, prErr := deps.GH.ViewPR(repo, prNum)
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
	prFiles = uniqueSorted(prFiles)

	// --- arm 2: merge-main ---
	headOK := deps.Git.EnsureCommit(remote, want) == nil
	mb := ""
	base := ""
	if err := deps.Git.FetchMain(remote); err != nil {
		rep.fail("merge-main", fmt.Sprintf("git fetch %s main failed", remote))
	} else if !headOK {
		rep.fail("merge-main", fmt.Sprintf("head %s not fetchable from %s", want, remote))
	} else {
		base, _ = deps.Git.RevParse(remote + "/main")
		mb, _ = deps.Git.MergeBase(base, want)
		if mb == "" {
			rep.fail("merge-main", fmt.Sprintf("no merge base between %s/main and %s", remote, want))
		} else {
			if out, err := deps.Git.MergeTree(base, want); err == nil {
				rep.pass("merge-main", fmt.Sprintf("clean against %s/main %s", remote, base))
			} else {
				rep.fail("merge-main", fmt.Sprintf("conflict against %s/main %s: %s", remote, base, conflictSummary(out)))
			}
			ahead, err1 := deps.Git.RevListCount(mb + ".." + base)
			mainFiles, err2 := deps.Git.DiffNameOnly(mb, base)
			headFiles, err3 := deps.Git.DiffNameOnly(mb, want)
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
		}
	}

	// --- arm 3: merge-queue ---
	inGroup := false
	queueInfo, qErr := deps.GH.MergeQueue(owner, name)
	if qErr != nil || queueInfo == nil {
		rep.fail("merge-queue", "merge-queue GraphQL read failed")
	} else if queueInfo.HasNextPage {
		rep.fail("merge-queue", "queue has more than 100 entries; cannot see the tip")
	} else {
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
		} else {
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
		}
	}

	// --- arm 4: checks ---
	runChecksArm(rep, deps.GH, repo, want, prInfo, inGroup, rulesetContexts, manifestContexts, dispositions)

	// --- arm 5: threads ---
	authorsCSV := deps.Getenv("ESHU_REVIEWD_AUTHORS")
	if authorsCSV == "" {
		authorsCSV = defaultReviewdAuthors
	}
	runThreadsArm(rep, deps.GH, owner, name, prNum, want, prInfo, authorsCSV)

	// --- arm 6: body ---
	aiPat, privPat, patErr := deps.Patterns.LoadPatterns(repoRoot)
	runBodyArm(rep, prInfo.Body, aiPat, privPat, patErr)

	// --- arm 7: shape ---
	runShapeArm(rep, deps.Shape, shapeScript, prInfo.Body)

	// --- arm 8: closing ---
	runClosingArm(rep, deps.Git, prInfo.Title, prInfo.Body, mb, want, base)

	if len(rep.failed) == 0 {
		_, _ = fmt.Fprintf(stdout, "pre-enqueue-check: PASS #%d @ %s\n", prNum, want)
		return nil
	}
	_, _ = fmt.Fprintf(stdout, "pre-enqueue-check: FAIL #%d @ %s (failed: %s)\n", prNum, want, strings.Join(rep.failed, " "))
	return &ExitError{Code: 1, Message: fmt.Sprintf("failed arms: %s", strings.Join(rep.failed, ", ")), Printed: true}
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

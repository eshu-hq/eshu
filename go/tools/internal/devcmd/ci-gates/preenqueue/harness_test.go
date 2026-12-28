// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package preenqueue

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	testPR       = 100
	testRepoSlug = "eshu-hq/eshu"
	testHeadSHA  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testTipOK    = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	testTipBad   = "cccccccccccccccccccccccccccccccccccccccc"
)

func i64(v int64) *int64 { return &v }

func repoRootForTests(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := wd
	for {
		if isRegularFile(filepath.Join(dir, "specs", "ci-gates.v1.yaml")) {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate repo root from %s", wd)
		}
		dir = parent
	}
}

type fakeGH struct {
	slug           string
	pr             *PRInfo
	prErr          error
	prFilesByNum   map[int][]string
	queue          *QueueInfo
	queueErr       error
	checkRuns      []CheckRun
	checkRunsErr   error
	checkRunsAll   []CheckRun
	checkRunsAllOK bool
	checkAllErr    error
	statuses       []CommitStatus
	statusesErr    error
	threads        *ReviewThreadsInfo
	threadsErr     error
	calls          []string
}

func (f *fakeGH) RepoSlug() (string, error) {
	f.calls = append(f.calls, "repo view")
	return f.slug, nil
}

func (f *fakeGH) ViewPR(repo string, pr int) (*PRInfo, error) {
	f.calls = append(f.calls, fmt.Sprintf("pr view %d --repo %s", pr, repo))
	if f.prErr != nil {
		return nil, f.prErr
	}
	return f.pr, nil
}

func (f *fakeGH) ViewPRFiles(repo string, pr int) ([]string, error) {
	f.calls = append(f.calls, fmt.Sprintf("pr view %d --repo %s --json files", pr, repo))
	return f.prFilesByNum[pr], nil
}

func (f *fakeGH) MergeQueue(owner, name string) (*QueueInfo, error) {
	f.calls = append(f.calls, fmt.Sprintf("api graphql mergeQueue %s/%s", owner, name))
	if f.queueErr != nil {
		return nil, f.queueErr
	}
	return f.queue, nil
}

func (f *fakeGH) CheckRuns(repo, sha string, filterAll bool) ([]CheckRun, error) {
	if filterAll {
		f.calls = append(f.calls, fmt.Sprintf("api --paginate repos/%s/commits/%s/check-runs?per_page=100&filter=all", repo, sha))
		if f.checkAllErr != nil {
			return nil, f.checkAllErr
		}
		if f.checkRunsAllOK {
			return f.checkRunsAll, nil
		}
		return f.checkRuns, nil
	}
	f.calls = append(f.calls, fmt.Sprintf("api --paginate repos/%s/commits/%s/check-runs?per_page=100", repo, sha))
	if f.checkRunsErr != nil {
		return nil, f.checkRunsErr
	}
	return f.checkRuns, nil
}

func (f *fakeGH) CommitStatuses(repo, sha string) ([]CommitStatus, error) {
	f.calls = append(f.calls, fmt.Sprintf("api repos/%s/commits/%s/status?per_page=100", repo, sha))
	if f.statusesErr != nil {
		return nil, f.statusesErr
	}
	return f.statuses, nil
}

func (f *fakeGH) ReviewThreads(owner, name string, pr int) (*ReviewThreadsInfo, error) {
	f.calls = append(f.calls, fmt.Sprintf("api graphql reviewThreads %s/%s#%d", owner, name, pr))
	if f.threadsErr != nil {
		return nil, f.threadsErr
	}
	return f.threads, nil
}

type fakeGit struct {
	ensureErr    map[string]error
	fetchErr     error
	baseSHA      string
	mergeBase    string
	mergeTreeErr map[string]error
	mergeTreeOut map[string]string
	ahead        int
	revListErr   error
	mainFiles    []string
	mainFilesErr error
	headFiles    []string
	headFilesErr error
	commits      []CommitMessage
	logErr       error
	lastLogRange string
}

func (g *fakeGit) EnsureCommit(_, sha string) error {
	if g.ensureErr != nil {
		return g.ensureErr[sha]
	}
	return nil
}

func (g *fakeGit) FetchMain(string) error { return g.fetchErr }

func (g *fakeGit) RevParse(string) (string, error) { return g.baseSHA, nil }

func (g *fakeGit) MergeBase(string, string) (string, error) { return g.mergeBase, nil }

func (g *fakeGit) MergeTree(base, head string) (string, error) {
	key := base + ":" + head
	if g.mergeTreeErr != nil {
		if err := g.mergeTreeErr[key]; err != nil {
			return g.mergeTreeOut[key], err
		}
	}
	return "tree-oid\n", nil
}

func (g *fakeGit) RevListCount(string) (int, error) { return g.ahead, g.revListErr }

func (g *fakeGit) DiffNameOnly(_, to string) ([]string, error) {
	if to == g.baseSHA {
		return g.mainFiles, g.mainFilesErr
	}
	return g.headFiles, g.headFilesErr
}

func (g *fakeGit) LogMessages(rangeSpec string) ([]CommitMessage, error) {
	g.lastLogRange = rangeSpec
	return g.commits, g.logErr
}

func (g *fakeGit) CommonDir(repoRoot string) (string, error) {
	return filepath.Join(repoRoot, ".git"), nil
}

type fakeContexts struct {
	ruleset  []string
	manifest []string
	err      error
}

func (c *fakeContexts) Load(string) ([]string, []string, error) {
	if c.err != nil {
		return nil, nil, c.err
	}
	return normalizeContexts(c.ruleset, c.manifest)
}

type fakeShape struct {
	scriptPath string
	resolveErr error
	calls      []string
}

func (s *fakeShape) Resolve(string) (string, error) {
	if s.resolveErr != nil {
		return "", s.resolveErr
	}
	if s.scriptPath != "" {
		return s.scriptPath, nil
	}
	return "/fake/check-shape.sh", nil
}

func (s *fakeShape) Run(_ string, body string) (string, int, error) {
	s.calls = append(s.calls, "--pr")
	for _, line := range strings.Split(body, "\n") {
		switch {
		case strings.HasPrefix(line, "SHAPE-USAGE"):
			return "", 2, nil
		case strings.HasPrefix(line, "SHAPE-QUIET-FAIL"):
			return "", 1, nil
		case strings.HasPrefix(line, "SHAPE-FAIL"):
			return "FAIL lead: no lead: the first paragraph after the Refs line must be bold from start to end\n", 1, nil
		}
	}
	return "OK shape check passed (pr)\n", 0, nil
}

type testCaseEnv struct {
	gh       *fakeGH
	git      *fakeGit
	contexts *fakeContexts
	shape    *fakeShape
	patterns PatternLoader
	env      map[string]string
	repoRoot string
}

func newGreenEnv(t *testing.T) *testCaseEnv {
	t.Helper()
	root := repoRootForTests(t)
	return &testCaseEnv{
		repoRoot: root,
		gh: &fakeGH{
			slug: testRepoSlug,
			pr: &PRInfo{
				State:            "OPEN",
				IsDraft:          false,
				HeadRefOID:       testHeadSHA,
				MergeStateStatus: "CLEAN",
				Title:            "Tighten the gate",
				Body:             "Fixes #7332.\n\nTightens the gate.\n",
				Files:            []PRFile{{Path: "a.txt"}, {Path: "docs/x.md"}},
			},
			prFilesByNum: map[int][]string{
				201: {"docs/x.md"},
				202: {"b.txt"},
			},
			queue: &QueueInfo{
				Entries: []QueueEntry{
					{Position: 1, HeadCommit: "0000000000000000000000000000000000000001", PRNumber: 201},
					{Position: 2, HeadCommit: testTipOK, PRNumber: 202},
				},
			},
			checkRuns: []CheckRun{
				{Name: "lint", Status: "completed", Conclusion: "success"},
				{Name: "fail-closed-guard pending-rows", Status: "completed", Conclusion: "success"},
				{Name: "docs", Status: "completed", Conclusion: "skipped"},
				{Name: "notes", Status: "completed", Conclusion: "neutral"},
				{Name: "go-core-complete", Status: "completed", Conclusion: "success"},
				{Name: "go-race-complete", Status: "completed", Conclusion: "success"},
			},
			statuses: []CommitStatus{
				{Context: "required-gates-complete", State: "success"},
			},
			threads: &ReviewThreadsInfo{
				TotalCount: 2,
				Nodes:      []bool{true, true},
			},
		},
		git: &fakeGit{
			baseSHA:   "dddddddddddddddddddddddddddddddddddddddd",
			mergeBase: "dddddddddddddddddddddddddddddddddddddddd",
			commits:   []CommitMessage{{SHA: testHeadSHA, Subject: "feature", Body: "feature\n"}},
		},
		contexts: &fakeContexts{
			ruleset:  []string{"go-core-complete", "go-race-complete"},
			manifest: []string{"go-core-complete", "go-race-complete", "required-gates-complete"},
		},
		shape:    &fakeShape{},
		patterns: &execPatternLoader{},
		env: map[string]string{
			"PRE_ENQUEUE_REPO": testRepoSlug,
		},
	}
}

func (e *testCaseEnv) run(extraArgs ...string) (string, string, int) {
	args := append([]string{}, extraArgs...)
	args = append(args, fmt.Sprintf("%d", testPR), e.gh.pr.HeadRefOID)
	return e.runRaw(args...)
}

func (e *testCaseEnv) runWithSHA(sha string, extraArgs ...string) (string, string, int) {
	args := append([]string{}, extraArgs...)
	args = append(args, fmt.Sprintf("%d", testPR), sha)
	return e.runRaw(args...)
}

func (e *testCaseEnv) runRaw(args ...string) (string, string, int) {
	var stdout, stderr bytes.Buffer
	deps := Deps{
		GH:       e.gh,
		Git:      e.git,
		Contexts: e.contexts,
		Shape:    e.shape,
		Patterns: e.patterns,
		Getenv:   func(k string) string { return e.env[k] },
		RepoRootFn: func(string) (string, error) {
			return e.repoRoot, nil
		},
	}
	err := RunWithDeps(args, deps, &stdout, &stderr)
	return stdout.String(), stderr.String(), ExitCode(err)
}

func (e *testCaseEnv) queueSelf() {
	e.gh.queue.Entries = []QueueEntry{{Position: 1, HeadCommit: "x", PRNumber: testPR}}
	e.gh.pr.MergeStateStatus = "UNKNOWN"
}

func countPrefixLines(out, prefix string) int {
	n := 0
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, prefix) {
			n++
		}
	}
	return n
}

func assertSingleRed(t *testing.T, out string, code int, arm string) {
	t.Helper()
	if code != 1 {
		t.Fatalf("exit code = %d, want 1\noutput:\n%s", code, out)
	}
	if n := countPrefixLines(out, "FAIL "); n != 1 {
		t.Fatalf("FAIL line count = %d, want 1\noutput:\n%s", n, out)
	}
	if !regexp.MustCompile(`(?m)^FAIL ` + regexp.QuoteMeta(arm) + ` `).MatchString(out) {
		t.Fatalf("expected FAIL %s line\noutput:\n%s", arm, out)
	}
	if !regexp.MustCompile(`(?m)^pre-enqueue-check: FAIL .*\(failed: ` + regexp.QuoteMeta(arm) + `\)$`).MatchString(out) {
		t.Fatalf("expected summary failed: %s\noutput:\n%s", arm, out)
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

const zeroSHA = "0000000000000000000000000000000000000000"

type pushRun struct {
	stdout, stderr string
	err            error
	log            []LogEntry
}

// agentDeps simulates a push whose process tree holds a claude executable.
func agentDeps() PrePushDeps {
	return PrePushDeps{
		Table:  chainTable("-zsh", "claude"),
		Getenv: envOf(),
		Now:    func() time.Time { return time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC) },
		PID:    100,
	}
}

func humanDeps(env ...string) PrePushDeps {
	d := agentDeps()
	d.Table = chainTable("-zsh", "tmux: server")
	d.Getenv = envOf(env...)
	return d
}

func (f repoFixture) runPrePush(t *testing.T, deps PrePushDeps, stdin string) pushRun {
	t.Helper()
	var out, errb bytes.Buffer
	err := PrePush(context.Background(), PrePushInput{
		RepoRoot: f.root, Remote: "origin", RemoteURL: "git@example.invalid:eshu/eshu.git",
		Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errb,
	}, deps)
	log, logErr := ReadLog(f.root)
	if logErr != nil {
		t.Fatalf("ReadLog: %v", logErr)
	}
	return pushRun{stdout: out.String(), stderr: errb.String(), err: err, log: log}
}

// refLine builds one line of git's pre-push stdin.
func refLine(localRef, localSHA, remoteRef string) string {
	return localRef + " " + localSHA + " " + remoteRef + " " + zeroSHA + "\n"
}

func (f repoFixture) headLine(t *testing.T) string {
	return refLine("refs/heads/feat/example", f.head(t), "refs/heads/feat/example")
}

func lastLog(t *testing.T, r pushRun) LogEntry {
	t.Helper()
	if len(r.log) == 0 {
		t.Fatal("no push-log line was written")
	}
	return r.log[len(r.log)-1]
}

func TestAgentPushWithoutAReceiptIsRefusedAndTellsHowToFixIt(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	paths := f.seedInputs(t)

	r := f.runPrePush(t, agentDeps(), f.headLine(t))
	if !errors.Is(r.err, ErrPushRefused) {
		t.Fatalf("err = %v, want ErrPushRefused", r.err)
	}
	for _, want := range []string{paths.Receipt, "go -C go/tools run ./internal/devcmd/ci-gates review-attest capture", "no receipt"} {
		if !strings.Contains(r.stderr, want) {
			t.Fatalf("stderr missing %q:\n%s", want, r.stderr)
		}
	}
	entry := lastLog(t, r)
	if entry.Class != "agent" || entry.Result != ResultRefused || entry.Branch != "feat/example" || entry.SHA != f.head(t) || entry.Remote != "origin" {
		t.Fatalf("log entry = %+v", entry)
	}
}

func TestAgentPushWithMatchingReceiptPasses(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	f.seedInputs(t)
	if _, err := Capture(Options{RepoRoot: f.root}); err != nil {
		t.Fatalf("Capture: %v", err)
	}

	r := f.runPrePush(t, agentDeps(), f.headLine(t))
	if r.err != nil {
		t.Fatalf("err = %v\n%s", r.err, r.stderr)
	}
	entry := lastLog(t, r)
	if entry.Result != ResultPass || entry.Lane != LaneReceipt || entry.Class != "agent" || entry.Signal != "ancestor:claude" {
		t.Fatalf("log entry = %+v", entry)
	}
	if entry.Time != "2026-12-05T10:00:00Z" || entry.Ref != "refs/heads/feat/example" {
		t.Fatalf("log entry time/ref = %+v", entry)
	}
}

func TestAgentPushWithStaleReceiptIsRefusedNamingTheBinding(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, field string
		stale       func(t *testing.T, f repoFixture, p Paths)
	}{
		{"new commit", "head_commit", func(t *testing.T, f repoFixture, _ Paths) { f.commit(t, "more.txt", "more\n", "more") }},
		{"edited claims", "claims_sha256", func(t *testing.T, _ repoFixture, p Paths) { writeFile(t, p.Claims, "edited\n") }},
		{"edited verdict", "verdict_sha256", func(t *testing.T, _ repoFixture, p Paths) { writeFile(t, p.Verdict, "edited\n") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newRepoFixture(t)
			paths := f.seedInputs(t)
			if _, err := Capture(Options{RepoRoot: f.root}); err != nil {
				t.Fatalf("Capture: %v", err)
			}
			tc.stale(t, f, paths)

			r := f.runPrePush(t, agentDeps(), f.headLine(t))
			if !errors.Is(r.err, ErrPushRefused) {
				t.Fatalf("err = %v, want refusal", r.err)
			}
			if !strings.Contains(r.stderr, tc.field+" changed") || !strings.Contains(r.stderr, paths.Receipt) {
				t.Fatalf("stderr must name %s and the receipt path:\n%s", tc.field, r.stderr)
			}
		})
	}
}

func TestAgentPushWithDirtyTreeIsRefused(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	f.seedInputs(t)
	if _, err := Capture(Options{RepoRoot: f.root}); err != nil {
		t.Fatalf("Capture: %v", err)
	}
	f.write(t, "stray.txt", "x\n")

	r := f.runPrePush(t, agentDeps(), f.headLine(t))
	if !errors.Is(r.err, ErrPushRefused) || !strings.Contains(r.stderr, "not clean") {
		t.Fatalf("err = %v\n%s", r.err, r.stderr)
	}
}

func TestDeletesPassForAgents(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	for _, tc := range []struct{ name, line, lane string }{
		{"delete branch", refLine("(delete)", zeroSHA, "refs/heads/old"), LaneDelete},
	} {
		r := f.runPrePush(t, agentDeps(), tc.line)
		if r.err != nil {
			t.Fatalf("%s: %v\n%s", tc.name, r.err, r.stderr)
		}
		if got := lastLog(t, r); got.Lane != tc.lane || got.Result != ResultPass {
			t.Fatalf("%s: log = %+v", tc.name, got)
		}
	}
}

func TestAgentPushRefRulesRefuse(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	head := f.head(t)
	other := f.git(t, "rev-parse", "HEAD~1")
	for _, tc := range []struct{ name, line, want string }{
		{"main", refLine("refs/heads/feat/example", head, "refs/heads/main"), "main"},
		{"master", refLine("refs/heads/feat/example", head, "refs/heads/master"), "master"},
		{"notes namespace", refLine("refs/notes/x", head, "refs/notes/x"), "namespace"},
		{"gerrit namespace", refLine("HEAD", head, "refs/for/main"), "namespace"},
		{"local sha is not HEAD", refLine("refs/heads/feat/example", other, "refs/heads/feat/example"), "HEAD"},
		{"remote ref is another branch", refLine("refs/heads/feat/example", head, "refs/heads/feat/other"), "refs/heads/feat/example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := f.runPrePush(t, agentDeps(), tc.line)
			if !errors.Is(r.err, ErrPushRefused) || !strings.Contains(r.stderr, tc.want) {
				t.Fatalf("err = %v\n%s", r.err, r.stderr)
			}
		})
	}
}

func TestLocalRefNameIsNotChecked(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	f.seedInputs(t)
	if _, err := Capture(Options{RepoRoot: f.root}); err != nil {
		t.Fatalf("Capture: %v", err)
	}
	// `git push -u origin HEAD` reports the local ref as HEAD.
	r := f.runPrePush(t, agentDeps(), refLine("HEAD", f.head(t), "refs/heads/feat/example"))
	if r.err != nil {
		t.Fatalf("HEAD local ref must pass when the sha equals HEAD: %v\n%s", r.err, r.stderr)
	}
}

func TestMultiRefPushIsRefusedWhenAnyRefFails(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	f.seedInputs(t)
	if _, err := Capture(Options{RepoRoot: f.root}); err != nil {
		t.Fatalf("Capture: %v", err)
	}
	stdin := f.headLine(t) + refLine("refs/heads/feat/example", f.head(t), "refs/heads/main")

	r := f.runPrePush(t, agentDeps(), stdin)
	if !errors.Is(r.err, ErrPushRefused) {
		t.Fatalf("err = %v", r.err)
	}
	if len(r.log) != 2 || r.log[0].Result != ResultPass || r.log[1].Result != ResultRefused {
		t.Fatalf("expected one pass and one refusal log line, got %+v", r.log)
	}
}

func TestHumanPushPassesWithoutRulesAndLogsIt(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	other := f.git(t, "rev-parse", "HEAD~1")
	for _, tc := range []struct{ name, line string }{
		{"to main", refLine("refs/heads/feat/example", f.head(t), "refs/heads/main")},
		{"unknown namespace", refLine("refs/notes/x", f.head(t), "refs/notes/x")},
		{"sha is not HEAD", refLine("refs/heads/feat/example", other, "refs/heads/elsewhere")},
		{"no receipt at all", f.headLine(t)},
	} {
		r := f.runPrePush(t, humanDeps(), tc.line)
		if r.err != nil {
			t.Fatalf("%s: human push refused: %v\n%s", tc.name, r.err, r.stderr)
		}
		if !strings.Contains(r.stdout, "review-attest: human push (no agent ancestor); receipt not required") {
			t.Fatalf("%s: stdout = %q", tc.name, r.stdout)
		}
		got := lastLog(t, r)
		if got.Class != "human" || got.Result != ResultPass || got.Signal != SignalNoAgentAncestor {
			t.Fatalf("%s: log = %+v", tc.name, got)
		}
	}
}

func TestMarkersWithoutAnAgentAncestorPassAsHumanWithAWarning(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)

	r := f.runPrePush(t, humanDeps("CLAUDECODE", "1"), f.headLine(t))
	if r.err != nil {
		t.Fatalf("owner push must pass: %v", r.err)
	}
	if !strings.Contains(r.stderr, "CLAUDECODE") {
		t.Fatalf("stderr must warn naming the marker:\n%s", r.stderr)
	}
	got := lastLog(t, r)
	if got.Class != "human" || got.Signal != SignalHumanWithMarker || len(got.Markers) != 1 || got.Markers[0] != "CLAUDECODE" {
		t.Fatalf("log = %+v", got)
	}
}

func TestAgentAncestryClassifiesWithEveryMarkerUnset(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	r := f.runPrePush(t, agentDeps(), f.headLine(t))
	if !errors.Is(r.err, ErrPushRefused) || lastLog(t, r).Class != "agent" {
		t.Fatalf("agent ancestry with no markers must be an agent push: %v %+v", r.err, r.log)
	}
}

func TestProcessTableErrorRefusesTheWholePush(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	deps := agentDeps()
	deps.Table = fakeTable{err: errors.New("ps failed")}

	r := f.runPrePush(t, deps, f.headLine(t))
	if !errors.Is(r.err, ErrPushRefused) || !strings.Contains(r.stderr, "ps failed") {
		t.Fatalf("err = %v\n%s", r.err, r.stderr)
	}
	if got := lastLog(t, r); got.Result != ResultRefused || got.Signal != SignalProcessError {
		t.Fatalf("log = %+v", got)
	}
}

func TestForcedAgentOverrideMakesAHumanTreeAnAgentPush(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	r := f.runPrePush(t, humanDeps(ForceAgentEnv, ForceAgentValue), f.headLine(t))
	if !errors.Is(r.err, ErrPushRefused) {
		t.Fatalf("forced agent without a receipt must be refused: %v", r.err)
	}
	if got := lastLog(t, r); got.Class != "agent" || got.Signal != SignalForcedAgent {
		t.Fatalf("log = %+v", got)
	}
}

func TestEmptyStdinPasses(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	if r := f.runPrePush(t, agentDeps(), ""); r.err != nil {
		t.Fatalf("nothing to push must pass: %v", r.err)
	}
}

func TestMalformedStdinIsRefusedForAgentsAndPassesForHumans(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	if r := f.runPrePush(t, agentDeps(), "garbage\n"); !errors.Is(r.err, ErrPushRefused) {
		t.Fatalf("agent err = %v", r.err)
	}
	if r := f.runPrePush(t, humanDeps(), "garbage\n"); r.err != nil {
		t.Fatalf("human err = %v", r.err)
	}
}

// stubLanes lets a test stand in for the mechanical-lane checker.
type stubLanes struct {
	verdict LaneVerdict
	seen    *LaneRequest
}

func (s stubLanes) CheckLanes(_ context.Context, req LaneRequest) LaneVerdict {
	if s.seen != nil {
		*s.seen = req
	}
	return s.verdict
}

type stubOrders struct{ verdict OwnerOrderVerdict }

func (s stubOrders) CheckOwnerOrder(context.Context, OwnerOrderRequest) OwnerOrderVerdict {
	return s.verdict
}

func TestDefaultLaneAndOwnerOrderCheckersRefuseAndPrintEachReason(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	r := f.runPrePush(t, agentDeps(), f.headLine(t))
	if !strings.Contains(r.stderr, "not applicable") {
		t.Fatalf("each default checker must print 'not applicable: <reason>':\n%s", r.stderr)
	}
	if strings.Count(r.stderr, "not applicable") < 2 {
		t.Fatalf("lane and owner-order reasons must both print:\n%s", r.stderr)
	}
}

func TestLaneCheckerPassesAReceiptlessPushAndIsHandedTheContext(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	paths := f.seedInputs(t)
	if _, err := Capture(Options{RepoRoot: f.root}); err != nil {
		t.Fatalf("Capture: %v", err)
	}
	f.commit(t, "tiny.md", "tiny\n", "tiny doc fix")
	var seen LaneRequest
	deps := agentDeps()
	deps.Lanes = stubLanes{seen: &seen, verdict: LaneVerdict{
		Passed: true, Lane: "tier-s", AnchorHead: "abc", Counts: map[string]int{"files": 1}, Unenforced: []string{"open-findings"},
	}}

	r := f.runPrePush(t, deps, f.headLine(t))
	if r.err != nil {
		t.Fatalf("lane pass must allow the push: %v\n%s", r.err, r.stderr)
	}
	got := lastLog(t, r)
	if got.Lane != "tier-s" || got.AnchorHead != "abc" || got.Counts["files"] != 1 || len(got.Unenforced) != 1 {
		t.Fatalf("log = %+v", got)
	}
	if seen.Branch != "feat/example" || seen.Head != f.head(t) || seen.Paths != paths || seen.Stored == nil || seen.Stored.HeadCommit == f.head(t) || seen.Failure == nil {
		t.Fatalf("lane request incomplete: %+v", seen)
	}
	if len(seen.Chain) == 0 {
		t.Fatal("lane request must carry the ancestry chain")
	}
}

func TestOwnerOrderCheckerRunsAfterLanesFailAndLogsTheOrder(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	deps := agentDeps()
	deps.OwnerOrders = stubOrders{verdict: OwnerOrderVerdict{Passed: true, Order: "push it"}}

	r := f.runPrePush(t, deps, f.headLine(t))
	if r.err != nil {
		t.Fatalf("owner order must allow the push: %v\n%s", r.err, r.stderr)
	}
	got := lastLog(t, r)
	if got.Lane != LaneOwnerOrder || !strings.Contains(got.Reason, "push it") {
		t.Fatalf("log = %+v", got)
	}
}

func TestOwnerOrderIsNotConsultedWhenAReceiptMatches(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	f.seedInputs(t)
	if _, err := Capture(Options{RepoRoot: f.root}); err != nil {
		t.Fatalf("Capture: %v", err)
	}
	deps := agentDeps()
	deps.Lanes = panicLanes{}
	deps.OwnerOrders = panicOrders{}
	if r := f.runPrePush(t, deps, f.headLine(t)); r.err != nil {
		t.Fatalf("err = %v", r.err)
	}
}

type panicLanes struct{}

func (panicLanes) CheckLanes(context.Context, LaneRequest) LaneVerdict { panic("lanes consulted") }

type panicOrders struct{}

func (panicOrders) CheckOwnerOrder(context.Context, OwnerOrderRequest) OwnerOrderVerdict {
	panic("owner orders consulted")
}

// A v* tag starts the publish workflows and an sdk/go tag is permanent in the
// Go module proxy. An agent may create a tag on a commit that is already on
// origin/main (it went through review and CI); a tag on any other commit, a
// tag move and a tag delete are refused.
func TestAgentTagOnMergedCommitPasses(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	merged := f.git(t, "rev-parse", "refs/remotes/origin/main")
	f.git(t, "tag", "-a", "-m", "release", "v3", merged)
	annotated := f.git(t, "rev-parse", "v3") // the tag object, not the commit
	for _, tc := range []struct{ name, line string }{
		{"lightweight release tag", refLine("refs/tags/v1.2.3", merged, "refs/tags/v1.2.3")},
		{"annotated release tag (tag object sha)", refLine("refs/tags/v3", annotated, "refs/tags/v3")},
		{"sdk module tag", refLine("refs/tags/sdk/go/collector/v0.1.0", merged, "refs/tags/sdk/go/collector/v0.1.0")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := f.runPrePush(t, agentDeps(), tc.line)
			if r.err != nil {
				t.Fatalf("a tag on an origin/main commit is refused: %v\n%s", r.err, r.stderr)
			}
			if got := lastLog(t, r); got.Lane != LaneMergedTag || got.Result != ResultPass {
				t.Fatalf("log = %+v, want a %s pass", got, LaneMergedTag)
			}
		})
	}
}

func TestAgentTagRefusals(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	head := f.head(t) // the feature commit, not on origin/main
	merged := f.git(t, "rev-parse", "refs/remotes/origin/main")
	f.git(t, "tag", "-a", "-m", "release", "v2", head)
	annotated := f.git(t, "rev-parse", "v2")
	for _, tc := range []struct{ name, line string }{
		{"lightweight tag on an unmerged commit", refLine("refs/tags/v1", head, "refs/tags/v1")},
		{"annotated tag on an unmerged commit", refLine("refs/tags/v2", annotated, "refs/tags/v2")},
		{"sdk module tag on an unmerged commit", refLine("refs/tags/sdk/go/collector/v0.1.0", head, "refs/tags/sdk/go/collector/v0.1.0")},
		{"tag move onto a merged commit", "refs/tags/v1 " + merged + " refs/tags/v1 " + head + "\n"},
		{"tag delete", refLine("(delete)", zeroSHA, "refs/tags/v1")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := f.runPrePush(t, agentDeps(), tc.line)
			if !errors.Is(r.err, ErrPushRefused) || !strings.Contains(r.stderr, "tag") {
				t.Fatalf("err = %v\n%s", r.err, r.stderr)
			}
			if got := lastLog(t, r); got.Result != ResultRefused {
				t.Fatalf("log = %+v", got)
			}
		})
	}
}

func TestHumanTagPushStillPasses(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	for _, line := range []string{
		refLine("refs/tags/v1", f.head(t), "refs/tags/v1"),
		refLine("(delete)", zeroSHA, "refs/tags/v0"),
	} {
		r := f.runPrePush(t, humanDeps(), line)
		if r.err != nil {
			t.Fatalf("a human tag push is not checked: %v\n%s", r.err, r.stderr)
		}
		if got := lastLog(t, r); got.Lane != LaneHuman || got.Result != ResultPass {
			t.Fatalf("log = %+v, want a logged human pass", got)
		}
	}
}

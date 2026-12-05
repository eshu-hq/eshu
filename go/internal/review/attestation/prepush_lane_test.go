// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestAgentDeleteOfMainOrMasterIsRefused(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	for _, ref := range []string{"refs/heads/main", "refs/heads/master"} {
		r := f.runPrePush(t, agentDeps(), refLine("(delete)", zeroSHA, ref))
		if !errors.Is(r.err, ErrPushRefused) || !strings.Contains(r.stderr, ref) {
			t.Fatalf("agent delete of %s: err = %v\n%s", ref, r.err, r.stderr)
		}
		if got := lastLog(t, r); got.Result != ResultRefused {
			t.Fatalf("log = %+v", got)
		}
	}
}

func TestHumanDeleteOfMainStillPasses(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	r := f.runPrePush(t, humanDeps(), refLine("(delete)", zeroSHA, "refs/heads/main"))
	if r.err != nil {
		t.Fatalf("a human delete is not checked: %v\n%s", r.err, r.stderr)
	}
}

func TestLaneRefusalLogsAnchorCountsAndUnenforced(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	deps := agentDeps()
	deps.Lanes = stubLanes{verdict: LaneVerdict{
		AnchorHead: "abc123", Counts: map[string]int{"files": 9}, Unenforced: []string{"open-findings"},
		Failures: []LaneFailure{{Lane: "tier-s", Reason: "size: 9 files since the anchor, cap 5"}},
	}}
	r := f.runPrePush(t, deps, f.headLine(t))
	if !errors.Is(r.err, ErrPushRefused) {
		t.Fatalf("err = %v", r.err)
	}
	got := lastLog(t, r)
	if got.Result != ResultRefused || got.AnchorHead != "abc123" || got.Counts["files"] != 9 || len(got.Unenforced) != 1 {
		t.Fatalf("a refusal must log the same evidence as a pass: %+v", got)
	}
}

func TestLanePassPrintsTheLaneAndWhatIsUnenforced(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	deps := agentDeps()
	deps.Lanes = stubLanes{verdict: LaneVerdict{
		Passed: true, Lane: "tier-s", AnchorHead: "0123456789abcdef", Counts: map[string]int{"files": 2, "changed_lines": 7},
		Unenforced: []string{"open-findings", "claims", "checks", "pr-comment"},
	}}
	r := f.runPrePush(t, deps, f.headLine(t))
	if r.err != nil {
		t.Fatalf("err = %v", r.err)
	}
	for _, want := range []string{"lane tier-s", "0123456789ab", "files=2", "changed_lines=7", "unenforced: open-findings,claims,checks,pr-comment"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, r.stdout)
		}
	}
}

func TestRealLanesAndOrdersRefuseAPushWithNoAnchorAndPrintEveryReason(t *testing.T) {
	t.Parallel()
	f := newLaneFixture(t)
	deps := agentDeps()
	deps.Lanes, deps.OwnerOrders = Lanes{}, OwnerOrders{}
	r := f.runPrePush(t, deps, f.headLine(t))
	if !errors.Is(r.err, ErrPushRefused) {
		t.Fatalf("err = %v", r.err)
	}
	for _, want := range []string{"no anchor", "`push it`", "ci-gates review-attest owner-order", "review-attest capture"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, r.stderr)
		}
	}
}

func TestRealLanesPassTierSThroughThePush(t *testing.T) {
	t.Parallel()
	f := newLaneFixture(t)
	f.anchor(t)
	f.commitFiles(t, "docs", map[string]string{"docs/a.md": "x\n"})
	deps := agentDeps()
	deps.Lanes, deps.OwnerOrders = Lanes{}, OwnerOrders{}
	r := f.runPrePush(t, deps, f.headLine(t))
	if r.err != nil {
		t.Fatalf("err = %v\n%s", r.err, r.stderr)
	}
	got := lastLog(t, r)
	if got.Lane != LaneTierS || got.Result != ResultPass || got.Counts["files"] != 1 || got.AnchorHead == "" || len(got.Unenforced) != 4 {
		t.Fatalf("log = %+v", got)
	}
}

func TestRealOwnerOrderPassesThroughThePushAndIsSpentOnce(t *testing.T) {
	t.Parallel()
	f := newLaneFixture(t)
	f.anchor(t)
	f.commitFiles(t, "code", map[string]string{"go/pkg/pkg.go": "package pkg\n\nvar X = 1\n"}) // not tier S
	worktree, _ := WorktreeSHA256(f.root)
	putToken(t, f.repoFixture, terminalToken(tokenA, "feat/example", worktree))
	deps := agentDeps()
	deps.Lanes, deps.OwnerOrders = Lanes{}, OwnerOrders{Now: func() time.Time { return orderClock }}
	r := f.runPrePush(t, deps, f.headLine(t))
	if r.err != nil {
		t.Fatalf("err = %v\n%s", r.err, r.stderr)
	}
	if got := lastLog(t, r); got.Lane != LaneOwnerOrder || !strings.Contains(got.Reason, "push it, the rebase") {
		t.Fatalf("log = %+v", got)
	}
	if again := f.runPrePush(t, deps, f.headLine(t)); !errors.Is(again.err, ErrPushRefused) {
		t.Fatalf("a spent token opened a second push: %v", again.err)
	}
}

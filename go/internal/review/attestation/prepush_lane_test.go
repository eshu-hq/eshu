// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"context"
	"errors"
	"strings"
	"testing"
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

type spyOrders struct {
	calls   *int
	verdict OwnerOrderVerdict
}

func (s spyOrders) CheckOwnerOrder(context.Context, OwnerOrderRequest) OwnerOrderVerdict {
	*s.calls++
	return s.verdict
}

// An owner order covers one whole push. When another ref of the same push is
// already refused by the ref rules, the push fails, so spending the token on the
// ref that could go would use the order up for nothing.
func TestOwnerOrderIsNotSpentWhenAnotherRefOfThePushIsRefused(t *testing.T) {
	t.Parallel()
	passing := OwnerOrderVerdict{Passed: true, Order: "push it", Kind: "terminal", TokenID: "id"}
	t.Run("a refused sibling ref keeps the token", func(t *testing.T) {
		t.Parallel()
		f := newRepoFixture(t)
		calls := 0
		deps := agentDeps()
		deps.OwnerOrders = spyOrders{calls: &calls, verdict: passing}
		stdin := f.headLine(t) + refLine("refs/heads/feat/example", f.head(t), "refs/heads/main")
		r := f.runPrePush(t, deps, stdin)
		if !errors.Is(r.err, ErrPushRefused) {
			t.Fatalf("err = %v, want ErrPushRefused", r.err)
		}
		if calls != 0 {
			t.Fatalf("the owner order was consulted %d time(s) for a push that cannot go", calls)
		}
	})
	t.Run("a single clean ref spends it", func(t *testing.T) {
		t.Parallel()
		f := newRepoFixture(t)
		calls := 0
		deps := agentDeps()
		deps.OwnerOrders = spyOrders{calls: &calls, verdict: passing}
		r := f.runPrePush(t, deps, f.headLine(t))
		if r.err != nil || calls != 1 {
			t.Fatalf("err = %v, calls = %d, want a pass that spent the order once", r.err, calls)
		}
	})
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package lanes

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation"
)

// Lane names, as logged and printed.
const (
	TierS           = "tier-s"
	Row4a           = "row-4a"
	ConflictFix     = "conflict-fix"
	RebaseIdentical = "rebase-identical"

	// laneAnchor labels a failure that stops every lane at once.
	laneAnchor = "mechanical-lanes"
)

// laneUnenforced lists the criteria a lane pass does not check. They rest on
// GitHub state or on running proof; see the package README.
var laneUnenforced = []string{"open-findings", "claims", "checks", "pr-comment"}

// Checker is the production attestation.LaneChecker. It proves a receipt-less push belongs to
// tier S, row 4a, a one-file conflict fix or an identical rebase, from git
// objects alone. It holds no state.
type Checker struct{}

// laneContext is what every lane measurement shares.
type laneContext struct {
	g      attestation.GitRepo
	spec   Spec
	anchor anchor
	head   string
}

// anchor is the receipted review the lanes measure from.
type anchor struct {
	head      string
	mergeBase string
}

// CheckLanes measures the push against the anchor and returns the lane that
// proves it, or why each lane failed.
func (Checker) CheckLanes(_ context.Context, req attestation.LaneRequest) attestation.LaneVerdict {
	g := attestation.GitRepo{Root: req.RepoRoot}
	a, err := resolveAnchor(g, req)
	if err != nil {
		return laneStop(attestation.LaneVerdict{}, err)
	}
	verdict := attestation.LaneVerdict{AnchorHead: a.head, Unenforced: laneUnenforced}
	spec, err := LoadSpecAt(g, a.head)
	if err != nil {
		return laneStop(verdict, err)
	}
	c := laneContext{g: g, spec: spec, anchor: a, head: req.Head}
	forward, err := g.IsAncestor(a.head, req.Head)
	if err != nil {
		return laneStop(verdict, fmt.Errorf("compare the anchor with HEAD: %w", err))
	}
	if forward {
		return c.forwardPush(verdict)
	}
	return c.rewrittenPush(verdict)
}

// laneStop is a refusal that applies to every lane.
func laneStop(v attestation.LaneVerdict, err error) attestation.LaneVerdict {
	v.Failures = []attestation.LaneFailure{{Lane: laneAnchor, Reason: err.Error()}}
	return v
}

// resolveAnchor checks the receipt that every lane rests on (ruling 5.2): its
// schema is valid, it binds this repository, worktree and branch, and the
// claims, packet and verdict still hold the bytes it hashed.
func resolveAnchor(g attestation.GitRepo, req attestation.LaneRequest) (anchor, error) {
	stored := req.Stored
	if stored == nil {
		if req.StoredErr != nil {
			return anchor{}, fmt.Errorf("no anchor: %w; a lane measures from a receipted review, so a brand-new branch needs one review first", req.StoredErr)
		}
		return anchor{}, fmt.Errorf("no anchor: no receipt was read")
	}
	repository, worktree, err := attestation.IdentityHashes(g)
	if err != nil {
		return anchor{}, fmt.Errorf("anchor identity: %w", err)
	}
	branch, err := g.Branch()
	if err != nil {
		return anchor{}, fmt.Errorf("anchor branch: %w", err)
	}
	switch {
	case stored.RepositorySHA256 != repository:
		return anchor{}, fmt.Errorf("anchor receipt is for another repository")
	case stored.WorktreeSHA256 != worktree:
		return anchor{}, fmt.Errorf("anchor receipt is for another worktree")
	case stored.HeadRef != branch:
		return anchor{}, fmt.Errorf("anchor receipt is for branch %s, not %s", stored.HeadRef, branch)
	}
	for _, input := range []struct{ name, path, want string }{
		{"claims file", req.Paths.Claims, stored.ClaimsSHA256},
		{"review packet", req.Paths.Packet, stored.ReviewPacketSHA},
		{"verdict", req.Paths.Verdict, stored.VerdictSHA256},
	} {
		got, err := attestation.HashFile(input.path)
		if err != nil {
			return anchor{}, fmt.Errorf("anchor %s: %w", input.name, err)
		}
		if got != input.want {
			return anchor{}, fmt.Errorf("anchor %s changed since the receipt (%s -> %s), so the reviewed record it rests on is not intact", input.name, attestation.ShortHash(input.want), attestation.ShortHash(got))
		}
	}
	if _, err := g.Text("rev-parse", "--verify", stored.HeadCommit+"^{commit}"); err != nil {
		return anchor{}, fmt.Errorf("anchor head %s is not in this repository: %w", attestation.ShortHash(stored.HeadCommit), err)
	}
	return anchor{head: stored.HeadCommit, mergeBase: stored.MergeBase}, nil
}

// forwardPush handles a branch that only grew: HEAD descends from the anchor.
// Tier S is the only lane that applies.
func (c laneContext) forwardPush(v attestation.LaneVerdict) attestation.LaneVerdict {
	result := c.tierS(c.anchor.head, c.head)
	v.Counts = result.counts
	if result.reason == "" {
		v.Passed, v.Lane = true, TierS
		return v
	}
	v.Failures = []attestation.LaneFailure{
		{Lane: TierS, Reason: result.reason},
		{Lane: Row4a, Reason: "not applicable: HEAD descends from the anchor, so history was not rewritten"},
		{Lane: ConflictFix, Reason: "not applicable: HEAD descends from the anchor, so history was not rewritten"},
		{Lane: RebaseIdentical, Reason: "not applicable: HEAD descends from the anchor, so history was not rewritten"},
	}
	return v
}

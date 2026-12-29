// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"
)

// ErrPushRefused is returned by PrePush when the push must not go ahead. The
// reasons were already written to PrePushInput.Stderr.
var ErrPushRefused = errors.New("push refused by review-attest")

// captureCommand is the flagless capture a refusal tells the agent to run.
const captureCommand = "go -C go/tools run ./internal/devcmd/ci-gates review-attest capture"

// PrePushInput is what git hands a pre-push hook.
type PrePushInput struct {
	RepoRoot  string
	Remote    string
	RemoteURL string
	Stdin     io.Reader
	Stdout    io.Writer
	Stderr    io.Writer
}

// PrePushDeps are the seams PrePush needs. Zero fields take production values.
type PrePushDeps struct {
	// Table reads the process table (default SystemProcessTable).
	Table ProcessTable
	// Getenv reads the environment (default os.Getenv).
	Getenv func(string) string
	// Now stamps log entries (default time.Now).
	Now func() time.Time
	// PID is where the ancestry walk starts (default os.Getpid).
	PID int
	// Lanes proves receipt-less lanes (default NoLanes).
	Lanes LaneChecker
	// OwnerOrders consumes owner push orders (default NoOwnerOrders).
	OwnerOrders OwnerOrderChecker
}

func (d PrePushDeps) withDefaults() PrePushDeps {
	if d.Table == nil {
		d.Table = SystemProcessTable{}
	}
	if d.Getenv == nil {
		d.Getenv = os.Getenv
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.PID == 0 {
		d.PID = os.Getpid()
	}
	if d.Lanes == nil {
		d.Lanes = NoLanes{}
	}
	if d.OwnerOrders == nil {
		d.OwnerOrders = NoOwnerOrders{}
	}
	return d
}

// PrePush decides one push. Classification runs first: a human push passes with
// a logged line and no rules. An agent push must satisfy the ref rules, then
// carry a matching receipt, a proven receipt-less lane, or an owner order. It
// returns ErrPushRefused when any ref fails. A failure to append to the push
// log is reported on stderr and does not change the decision.
func PrePush(ctx context.Context, in PrePushInput, deps PrePushDeps) error {
	deps = deps.withDefaults()
	d := &prePushRun{in: in, deps: deps, git: GitRepo{Root: in.RepoRoot}}
	d.branch, _ = d.git.Branch()
	refs, parseErr := ParseRefUpdates(in.Stdin)

	class, err := Classify(deps.Table, deps.Getenv, deps.PID)
	if err != nil {
		_, _ = fmt.Fprintf(in.Stderr, "review-attest: refused: %v\n", err)
		d.log(LogEntry{Class: "unknown", Signal: SignalProcessError, Result: ResultRefused, Reason: err.Error()}, RefUpdate{})
		return ErrPushRefused
	}
	d.class = class
	if class.Class == ClassHuman {
		return d.humanPush(refs)
	}
	if parseErr != nil {
		_, _ = fmt.Fprintf(in.Stderr, "review-attest: refused: %v\n", parseErr)
		d.log(LogEntry{Result: ResultRefused, Reason: parseErr.Error()}, RefUpdate{})
		return ErrPushRefused
	}
	if len(refs) == 0 {
		d.log(LogEntry{Lane: LaneNoRefs, Result: ResultPass, Reason: "no refs to push"}, RefUpdate{})
		return nil
	}
	// Every ref's rules are checked before any owner order is spent: an order
	// covers one whole push, so spending it on one ref while another ref is
	// already refused would use it up for a push that cannot go.
	rules := make([]refVerdict, len(refs))
	ruleRefused := false
	for i, ref := range refs {
		rules[i] = checkRefRules(d.git, ref)
		if rules[i].done && !rules[i].pass {
			ruleRefused = true
		}
	}
	refused := false
	for i, ref := range refs {
		if !d.agentRef(ctx, ref, rules[i], !ruleRefused) {
			refused = true
		}
	}
	if refused {
		return ErrPushRefused
	}
	return nil
}

type prePushRun struct {
	in     PrePushInput
	deps   PrePushDeps
	git    GitRepo
	branch string
	class  Classification
}

func (d *prePushRun) humanPush(refs []RefUpdate) error {
	_, _ = fmt.Fprintln(d.in.Stdout, "review-attest: human push (no agent ancestor); receipt not required")
	if len(d.class.Markers) > 0 {
		_, _ = fmt.Fprintf(d.in.Stderr, "review-attest: warning: agent marker(s) %s set but no agent process is in this push's ancestry; treating it as a human push\n", strings.Join(d.class.Markers, ", "))
	}
	entry := LogEntry{Lane: LaneHuman, Result: ResultPass, Reason: "no agent ancestor; receipt not required"}
	if len(refs) == 0 {
		d.log(entry, RefUpdate{})
		return nil
	}
	for _, ref := range refs {
		d.log(entry, ref)
	}
	return nil
}

// agentRef decides one ref of an agent push and reports whether it may go.
// rule is the ref's rule verdict; mayOrder is false when another ref of the push
// was refused by its rules, which keeps owner orders unspent.
func (d *prePushRun) agentRef(ctx context.Context, ref RefUpdate, v refVerdict, mayOrder bool) bool {
	if v.done {
		if v.pass {
			d.log(LogEntry{Lane: v.lane, Result: ResultPass, Reason: v.reason}, ref)
			return true
		}
		d.refuse(ref, []string{v.reason}, nil)
		d.log(LogEntry{Result: ResultRefused, Reason: v.reason}, ref)
		return false
	}
	current, verifyErr := Verify(Options{RepoRoot: d.in.RepoRoot})
	if verifyErr == nil {
		d.log(LogEntry{Lane: LaneReceipt, Result: ResultPass, Reason: "matching receipt for " + ShortHash(current.HeadCommit)}, ref)
		return true
	}
	paths, _ := DefaultPaths(d.in.RepoRoot)
	lanes := d.deps.Lanes.CheckLanes(ctx, d.laneRequest(paths, verifyErr))
	if lanes.Passed {
		d.printLanePass(lanes)
		d.log(LogEntry{
			Lane: lanes.Lane, Result: ResultPass, Reason: "receipt-less lane proved from git",
			AnchorHead: lanes.AnchorHead, Counts: lanes.Counts, Unenforced: lanes.Unenforced,
		}, ref)
		return true
	}
	order := OwnerOrderVerdict{Reason: "not consulted: another ref of this push was refused by the ref rules, so no order is spent"}
	if mayOrder {
		worktree, _ := WorktreeSHA256(d.in.RepoRoot)
		order = d.deps.OwnerOrders.CheckOwnerOrder(ctx, OwnerOrderRequest{
			RepoRoot: d.in.RepoRoot, Branch: d.branch, Head: ref.LocalSHA, WorktreeSHA256: worktree,
			Classification: d.class, Chain: d.class.Chain,
		})
	}
	if order.Passed {
		_, _ = fmt.Fprintf(d.in.Stdout, "review-attest: owner order (%s token %s) spent for this push: %s\n", order.Kind, order.TokenID, order.Order)
		d.log(LogEntry{Lane: LaneOwnerOrder, Result: ResultPass, Reason: "owner order: " + order.Order, TokenID: order.TokenID, TokenKind: order.Kind}, ref)
		return true
	}
	reasons := []string{"receipt: " + verifyErr.Error()}
	for _, failure := range lanes.Failures {
		reasons = append(reasons, "lane "+failure.Lane+": "+failure.Reason)
	}
	reasons = append(reasons, "owner order: "+order.Reason)
	d.refuse(ref, reasons, &paths)
	d.log(LogEntry{
		Result: ResultRefused, Reason: strings.Join(reasons, "; "),
		AnchorHead: lanes.AnchorHead, Counts: lanes.Counts, Unenforced: lanes.Unenforced,
	}, ref)
	return false
}

// printLanePass tells the pusher which lane carried the push, what was measured
// and what the hook does not check.
func (d *prePushRun) printLanePass(v LaneVerdict) {
	keys := make([]string, 0, len(v.Counts))
	for key := range v.Counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	counts := make([]string, 0, len(keys))
	for _, key := range keys {
		counts = append(counts, fmt.Sprintf("%s=%d", key, v.Counts[key]))
	}
	_, _ = fmt.Fprintf(d.in.Stdout, "review-attest: lane %s passed (anchor %s; %s); unenforced: %s\n",
		v.Lane, ShortHash(v.AnchorHead), strings.Join(counts, " "), strings.Join(v.Unenforced, ","))
}

func (d *prePushRun) laneRequest(paths Paths, verifyErr error) LaneRequest {
	req := LaneRequest{
		RepoRoot: d.in.RepoRoot, Branch: d.branch, Paths: paths, Failure: verifyErr,
		Classification: d.class, Chain: d.class.Chain,
	}
	req.Head, _ = d.git.Text("rev-parse", "--verify", "HEAD^{commit}")
	if stored, err := ReadReceipt(paths.Receipt); err != nil {
		req.StoredErr = err
	} else {
		req.Stored = &stored
	}
	return req
}

// refuse prints why a ref was refused and, when a receipt could fix it, how.
func (d *prePushRun) refuse(ref RefUpdate, reasons []string, paths *Paths) {
	w := d.in.Stderr
	_, _ = fmt.Fprintf(w, "review-attest: refused agent push of %s (%s)\n", ref.RemoteRef, ShortHash(ref.LocalSHA))
	for _, reason := range reasons {
		_, _ = fmt.Fprintf(w, "  %s\n", reason)
	}
	if paths != nil {
		_, _ = fmt.Fprintf(w, "  expected receipt: %s\n", paths.Receipt)
		_, _ = fmt.Fprintf(w, "  review inputs: claims.md, packet.txt and verdict.md in %s\n", paths.Dir)
		_, _ = fmt.Fprintf(w, "  after the review, capture with defaults: %s\n", captureCommand)
	}
}

// log completes an entry with the run's common fields and appends it.
func (d *prePushRun) log(entry LogEntry, ref RefUpdate) {
	entry.Time = d.deps.Now().UTC().Format(time.RFC3339Nano)
	if d.class.Class != "" {
		entry.Class = string(d.class.Class)
		entry.Signal = d.class.Signal
	}
	entry.Markers = d.class.Markers
	if d.class.Agent != nil {
		entry.AgentPID = d.class.Agent.PID
		entry.AgentStart = d.class.Agent.Start
	}
	entry.Branch = d.branch
	entry.SHA = ref.LocalSHA
	entry.Remote = d.in.Remote
	entry.Ref = ref.RemoteRef
	if err := AppendLog(d.in.RepoRoot, entry); err != nil {
		_, _ = fmt.Fprintf(d.in.Stderr, "review-attest: warning: could not append to the push log: %v\n", err)
	}
}

// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import "context"

// CommitDispositionKind names what a commit that returned nil did with the
// generation.
type CommitDispositionKind string

const (
	// CommitDispositionCommitted means the generation is durably stored.
	CommitDispositionCommitted CommitDispositionKind = "committed"
	// CommitDispositionRefused means the committer stored nothing because a
	// guard rejected the generation, so the scope keeps its prior generation.
	CommitDispositionRefused CommitDispositionKind = "refused"
	// CommitDispositionUnchangedSkip means the committer stored nothing because
	// the scope already holds this content, or this generation was already
	// finalized.
	CommitDispositionUnchangedSkip CommitDispositionKind = "unchanged_skip"
)

// CommitRefusal says why a committer refused a generation.
type CommitRefusal struct {
	Reason string
	Rule   string
}

// CommitDisposition is the per-commit result box carried on the commit context.
type CommitDisposition struct {
	kind            CommitDispositionKind
	refusal         CommitRefusal
	finalizedReplay bool
}

type commitDispositionKey struct{}

// WithCommitDisposition returns a context carrying a fresh box and the box
// itself for the caller to read after the commit returns.
func WithCommitDisposition(ctx context.Context) (context.Context, *CommitDisposition) {
	box := &CommitDisposition{kind: CommitDispositionCommitted}
	return context.WithValue(ctx, commitDispositionKey{}, box), box
}

// MarkCommitRefused records a refusal on the box ctx carries.
func MarkCommitRefused(ctx context.Context, refusal CommitRefusal) {
	if box, _ := ctx.Value(commitDispositionKey{}).(*CommitDisposition); box != nil {
		box.kind = CommitDispositionRefused
		box.refusal = refusal
		box.finalizedReplay = false
	}
}

// MarkCommitUnchangedSkip records a freshness-hint unchanged skip on the box
// ctx carries.
func MarkCommitUnchangedSkip(ctx context.Context) {
	if box, _ := ctx.Value(commitDispositionKey{}).(*CommitDisposition); box != nil {
		box.kind = CommitDispositionUnchangedSkip
		box.refusal = CommitRefusal{}
		box.finalizedReplay = false
	}
}

// MarkCommitFreshnessSkip records a freshness-hint duplicate skip on the box
// ctx carries while preserving Kind() == CommitDispositionUnchangedSkip.
func MarkCommitFreshnessSkip(ctx context.Context) {
	MarkCommitUnchangedSkip(ctx)
}

// MarkCommitFinalizedReplay records that the generation was already finalized
// and skipped on replay.
func MarkCommitFinalizedReplay(ctx context.Context) {
	if box, _ := ctx.Value(commitDispositionKey{}).(*CommitDisposition); box != nil {
		box.kind = CommitDispositionUnchangedSkip
		box.refusal = CommitRefusal{}
		box.finalizedReplay = true
	}
}

// CommitRefused reports whether ctx carries a box marked refused.
func CommitRefused(ctx context.Context) bool {
	box, _ := ctx.Value(commitDispositionKey{}).(*CommitDisposition)
	return box != nil && box.kind == CommitDispositionRefused
}

// Kind returns the recorded disposition. A nil box reads as committed.
func (d *CommitDisposition) Kind() CommitDispositionKind {
	if d == nil {
		return CommitDispositionCommitted
	}
	return d.kind
}

// Refusal returns the recorded refusal and whether the commit was refused.
func (d *CommitDisposition) Refusal() (CommitRefusal, bool) {
	if d == nil || d.kind != CommitDispositionRefused {
		return CommitRefusal{}, false
	}
	return d.refusal, true
}

// IsFreshnessSkip reports whether the commit was short-circuited by a
// freshness-hint duplicate match.
func (d *CommitDisposition) IsFreshnessSkip() bool {
	return d != nil && d.kind == CommitDispositionUnchangedSkip && !d.finalizedReplay
}

// IsFinalizedReplay reports whether the commit was skipped because the target
// generation was already finalized.
func (d *CommitDisposition) IsFinalizedReplay() bool {
	return d != nil && d.kind == CommitDispositionUnchangedSkip && d.finalizedReplay
}

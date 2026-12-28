// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"fmt"
	"path/filepath"
)

// Paths locates the review files of one branch of one worktree.
type Paths struct {
	// Dir is <absolute-git-dir>/eshu-review/<branch>.
	Dir     string
	Receipt string
	Claims  string
	Packet  string
	Verdict string
}

// DefaultPaths returns the per-worktree, per-branch review directory. It lives
// under the worktree's own git dir, so it never shows in git status, and a
// worktree that switches branches never reads another branch's files. Slashes
// in the branch name become subdirectories.
func DefaultPaths(repoRoot string) (Paths, error) {
	g := GitRepo{Root: repoRoot}
	branch, err := g.Branch()
	if err != nil {
		return Paths{}, err
	}
	gitDir, err := g.Text("rev-parse", "--path-format=absolute", "--absolute-git-dir")
	if err != nil {
		return Paths{}, err
	}
	dir := filepath.Join(gitDir, "eshu-review", filepath.FromSlash(branch))
	return Paths{
		Dir:     dir,
		Receipt: filepath.Join(dir, "receipt.json"),
		Claims:  filepath.Join(dir, "claims.md"),
		Packet:  filepath.Join(dir, "packet.txt"),
		Verdict: filepath.Join(dir, "verdict.md"),
	}, nil
}

// Options selects what Capture and Verify bind. Every field except RepoRoot is
// optional: an empty file path means the DefaultPaths location, and an empty
// Base means the merge base of origin/main (capture) or the receipt's own
// base_ref (verify). An explicit value always wins.
type Options struct {
	RepoRoot    string
	Base        string
	ClaimsFile  string
	PacketFile  string
	VerdictFile string
	ReceiptFile string
}

// resolveFiles fills omitted file paths from DefaultPaths. It never creates a
// file: the claims, packet and verdict bytes come from the review itself.
func (o Options) resolveFiles() (Options, error) {
	if o.ClaimsFile != "" && o.PacketFile != "" && o.VerdictFile != "" && o.ReceiptFile != "" {
		return o, nil
	}
	defaults, err := DefaultPaths(o.RepoRoot)
	if err != nil {
		return o, fmt.Errorf("resolve default review paths: %w", err)
	}
	if o.ClaimsFile == "" {
		o.ClaimsFile = defaults.Claims
	}
	if o.PacketFile == "" {
		o.PacketFile = defaults.Packet
	}
	if o.VerdictFile == "" {
		o.VerdictFile = defaults.Verdict
	}
	if o.ReceiptFile == "" {
		o.ReceiptFile = defaults.Receipt
	}
	return o, nil
}

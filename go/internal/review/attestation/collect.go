// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"errors"
	"fmt"
	"io/fs"
	"time"
)

// Collect computes the receipt for the current state of the checkout at
// options.RepoRoot against options.Base, which must already be resolved. The
// result records whether the worktree is clean; it does not refuse a dirty one.
func Collect(options Options) (Receipt, error) {
	g := gitRepo{root: options.RepoRoot}
	headRef, err := g.branch()
	if err != nil {
		return Receipt{}, err
	}
	if headRef == "main" || headRef == "master" {
		return Receipt{}, fmt.Errorf("review attestation is not allowed on %s", headRef)
	}
	baseCommit, err := g.text("rev-parse", "--verify", options.Base+"^{commit}")
	if err != nil {
		return Receipt{}, err
	}
	baseTree, err := g.text("show", "-s", "--format=%T", baseCommit)
	if err != nil {
		return Receipt{}, err
	}
	headCommit, err := g.text("rev-parse", "HEAD^{commit}")
	if err != nil {
		return Receipt{}, err
	}
	headTree, err := g.text("show", "-s", "--format=%T", headCommit)
	if err != nil {
		return Receipt{}, err
	}
	mergeBase, err := g.text("merge-base", baseCommit, headCommit)
	if err != nil {
		return Receipt{}, err
	}
	repositoryHash, worktreeHash, err := identityHashes(g)
	if err != nil {
		return Receipt{}, err
	}
	binaryDiff, err := g.output("diff", "--binary", "--full-index", "--no-ext-diff", mergeBase, headCommit)
	if err != nil {
		return Receipt{}, err
	}
	rawDiff, err := g.output("diff", "--raw", "--no-abbrev", "-z", "--no-renames", mergeBase, headCommit)
	if err != nil {
		return Receipt{}, err
	}
	commitRange, err := g.output("log", "--format=%H%x00%P%x00%T%x00%B%x00", "-z", mergeBase+".."+headCommit)
	if err != nil {
		return Receipt{}, err
	}
	status, err := g.output("status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return Receipt{}, err
	}
	submodules, err := g.output("submodule", "status", "--recursive")
	if err != nil {
		return Receipt{}, err
	}
	claimsHash, err := hashInput("claims file", options.ClaimsFile)
	if err != nil {
		return Receipt{}, err
	}
	packetHash, err := hashInput("review packet", options.PacketFile)
	if err != nil {
		return Receipt{}, err
	}
	verdictHash, err := hashInput("verdict", options.VerdictFile)
	if err != nil {
		return Receipt{}, err
	}
	return Receipt{
		SchemaVersion:     SchemaVersion,
		CapturedAt:        time.Now().UTC().Format(time.RFC3339Nano),
		RepositorySHA256:  repositoryHash,
		WorktreeSHA256:    worktreeHash,
		BaseRef:           options.Base,
		BaseCommit:        baseCommit,
		BaseTree:          baseTree,
		MergeBase:         mergeBase,
		HeadRef:           headRef,
		HeadCommit:        headCommit,
		HeadTree:          headTree,
		BinaryDiffSHA256:  hashBytes(binaryDiff),
		RawDiffSHA256:     hashBytes(rawDiff),
		CommitRangeSHA256: hashBytes(commitRange),
		StatusSHA256:      hashBytes(status),
		SubmodulesSHA256:  hashBytes(submodules),
		ClaimsSHA256:      claimsHash,
		ReviewPacketSHA:   packetHash,
		VerdictSHA256:     verdictHash,
		WorktreeClean:     len(status) == 0,
	}, nil
}

// hashInput hashes one review input. A missing file names its path: capture
// never creates these files, because their bytes come from the review.
func hashInput(label, path string) (string, error) {
	sum, err := HashFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%s %s does not exist; the review writes it and capture never creates it: %w", label, path, err)
	}
	if err != nil {
		return "", fmt.Errorf("hash %s: %w", label, err)
	}
	return sum, nil
}

// identityHashes returns the repository hash (the git common dir) and the
// worktree hash (top level plus git dir) that a receipt binds. A linked
// worktree and a moved worktree each get their own worktree hash.
func identityHashes(g gitRepo) (repository, worktree string, err error) {
	commonDir, err := g.text("rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", "", err
	}
	topLevel, err := g.text("rev-parse", "--path-format=absolute", "--show-toplevel")
	if err != nil {
		return "", "", err
	}
	gitDir, err := g.text("rev-parse", "--path-format=absolute", "--absolute-git-dir")
	if err != nil {
		return "", "", err
	}
	return hashBytes([]byte(commonDir)), hashBytes([]byte(topLevel + "\x00" + gitDir)), nil
}

// WorktreeSHA256 returns the worktree identity hash a receipt captured in the
// checkout at repoRoot would carry.
func WorktreeSHA256(repoRoot string) (string, error) {
	_, worktree, err := identityHashes(gitRepo{root: repoRoot})
	return worktree, err
}

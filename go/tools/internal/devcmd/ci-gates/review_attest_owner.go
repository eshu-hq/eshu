// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation"
	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation/orders"
)

// runReviewAttestOwnerOrder is the terminal mint for an owner push order: the
// owner runs it in their own terminal where no agent prompt hook exists. It
// writes one kind=terminal token bound to the branch and the worktree, and it
// refuses when the process has an agent ancestor. table is nil in production
// (the real process table); tests inject one.
func runReviewAttestOwnerOrder(args []string, stdout io.Writer, table attestation.ProcessTable) error {
	fs := flag.NewFlagSet("review-attest owner-order", flag.ContinueOnError)
	repoRoot := fs.String("repo-root", "", "worktree the order binds (default: git toplevel)")
	branch := fs.String("branch", "", "branch the order covers (required)")
	note := fs.String("note", "", "the order you are giving, one line (required)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: review-attest owner-order --branch <branch> --note \"<order>\" [--repo-root R]")
	}
	root, err := resolveRepoRoot(*repoRoot)
	if err != nil {
		return fmt.Errorf("resolve repo root: %w", err)
	}
	token, err := orders.MintTerminal(orders.MintOptions{
		RepoRoot: root, Branch: *branch, Note: *note, Table: table,
	})
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "PASS: owner order minted for branch %s in %s; it covers one push until %s\n", token.Branch, root, token.ExpiresAt)
	return nil
}

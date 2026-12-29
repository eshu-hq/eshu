// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation"
	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation/lanes"
	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation/orders"
)

// runReviewAttest dispatches review-attest capture, verify, pre-push and
// owner-order. The
// binding logic lives in internal/review/attestation; this file only parses
// flags and wires the real process table.
func runReviewAttest(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("expected capture, verify, pre-push or owner-order")
	}
	switch args[0] {
	case "capture", "verify":
		return runReviewAttestBinding(args[0], args[1:])
	case "pre-push":
		return runReviewAttestPrePush(args[1:])
	case "owner-order":
		return runReviewAttestOwnerOrder(args[1:], os.Stdout, nil)
	default:
		return fmt.Errorf("expected capture, verify, pre-push or owner-order")
	}
}

func runReviewAttestBinding(action string, args []string) error {
	fs := flag.NewFlagSet("review-attest "+action, flag.ContinueOnError)
	repoRoot := fs.String("repo-root", "", "repository root (default: git toplevel)")
	base := fs.String("base", "", "review base ref (default: merge base of origin/main for capture, the receipt's base_ref for verify)")
	claims := fs.String("claims-file", "", "file containing the exact PR title and body bytes (default: <git-dir>/eshu-review/<branch>/claims.md)")
	packet := fs.String("review-packet", "", "file containing the reviewed diff packet (default: .../packet.txt)")
	verdict := fs.String("verdict", "", "file containing the review verdict, scoped rebase verdict, rebase waiver note, or fixed-awaiting-push transfer note (default: .../verdict.md)")
	receipt := fs.String("receipt", "", "local JSON receipt path (default: .../receipt.json)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	root, err := resolveRepoRoot(*repoRoot)
	if err != nil {
		return fmt.Errorf("resolve repo root: %w", err)
	}
	options := attestation.Options{
		RepoRoot:    root,
		Base:        *base,
		ClaimsFile:  *claims,
		PacketFile:  *packet,
		VerdictFile: *verdict,
		ReceiptFile: *receipt,
	}
	if action == "capture" {
		captured, err := attestation.Capture(options)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(os.Stdout, "PASS: captured review attestation for %s\n", captured.HeadCommit[:12])
		return nil
	}
	if _, err := attestation.Verify(options); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(os.Stdout, "PASS: review attestation matches exact inputs")
	return nil
}

// runReviewAttestPrePush is the pre-push hook entry: git passes the remote name
// and URL as arguments and one line per ref on stdin.
func runReviewAttestPrePush(args []string) error {
	fs := flag.NewFlagSet("review-attest pre-push", flag.ContinueOnError)
	repoRoot := fs.String("repo-root", "", "repository root (default: git toplevel)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return fmt.Errorf("usage: review-attest pre-push [--repo-root R] <remote-name> <remote-url>")
	}
	root, err := resolveRepoRoot(*repoRoot)
	if err != nil {
		return fmt.Errorf("resolve repo root: %w", err)
	}
	return attestation.PrePush(context.Background(), attestation.PrePushInput{
		RepoRoot:  root,
		Remote:    fs.Arg(0),
		RemoteURL: fs.Arg(1),
		Stdin:     os.Stdin,
		Stdout:    os.Stdout,
		Stderr:    os.Stderr,
	}, attestation.PrePushDeps{Lanes: lanes.Checker{}, OwnerOrders: orders.Checker{}})
}

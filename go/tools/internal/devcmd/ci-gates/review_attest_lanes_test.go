// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation"
	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation/lanes"
	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation/orders"
	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation/testrepo"
)

// chain is a process table whose pid 100 is a shell under the named harness.
func chain(harness string) ownerTable {
	return ownerTable{
		ppid:  map[int]int{100: 101, 101: 1},
		comms: map[int]string{100: "/bin/zsh", 101: harness, 1: "launchd"},
	}
}

// laneRepo is a repository whose main carries the real lane spec.
func laneRepo(t *testing.T) testrepo.Repo {
	t.Helper()
	spec, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "..", lanes.SpecPath))
	if err != nil {
		t.Fatalf("read the real lane spec: %v", err)
	}
	return testrepo.NewWith(t, map[string]string{lanes.SpecPath: string(spec)})
}

func pushThroughRealCheckers(t *testing.T, f testrepo.Repo, table ownerTable) (stdout, stderr string, err error) {
	t.Helper()
	var out, errb bytes.Buffer
	stdin := fmt.Sprintf("refs/heads/feat/example %s refs/heads/feat/example %s\n", f.Head(t), strings.Repeat("0", 40))
	err = attestation.PrePush(context.Background(), attestation.PrePushInput{
		RepoRoot: f.Root, Remote: "origin", RemoteURL: "git@example.invalid:eshu/eshu.git",
		Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errb,
	}, attestation.PrePushDeps{
		Table: table, Getenv: func(string) string { return "" }, PID: 100,
		Lanes: lanes.Checker{}, OwnerOrders: orders.Checker{},
	})
	return out.String(), errb.String(), err
}

func anchorAt(t *testing.T, f testrepo.Repo) {
	t.Helper()
	f.SeedInputs(t)
	if _, err := attestation.Capture(attestation.Options{RepoRoot: f.Root}); err != nil {
		t.Fatalf("Capture: %v", err)
	}
}

func TestRealCheckersRefuseAPushWithNoAnchorAndPrintEveryReason(t *testing.T) {
	t.Parallel()
	f := laneRepo(t)
	_, stderr, err := pushThroughRealCheckers(t, f, chain("claude"))
	if !errors.Is(err, attestation.ErrPushRefused) {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{"no anchor", "`push it`", "ci-gates review-attest owner-order", "review-attest capture"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
}

func TestRealCheckersPassTierSThroughThePush(t *testing.T) {
	t.Parallel()
	f := laneRepo(t)
	anchorAt(t, f)
	f.Commit(t, "docs/a.md", "x\n", "docs")
	stdout, stderr, err := pushThroughRealCheckers(t, f, chain("claude"))
	if err != nil {
		t.Fatalf("err = %v\n%s", err, stderr)
	}
	for _, want := range []string{"lane tier-s", "files=1", "unenforced: open-findings,claims,checks,pr-comment"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout)
		}
	}
}

func TestRealOwnerOrderPassesThroughThePushAndIsSpentOnce(t *testing.T) {
	t.Parallel()
	f := laneRepo(t)
	anchorAt(t, f)
	f.Commit(t, "go/pkg/pkg.go", "package pkg\n\nvar X = 1\n", "code") // not tier S
	if _, err := orders.MintTerminal(orders.MintOptions{
		RepoRoot: f.Root, Branch: "feat/example", Note: "push it, the rebase",
		Table: chain("zsh-human"), Getenv: func(string) string { return "" }, PID: 100,
	}); err != nil {
		t.Fatalf("mint: %v", err)
	}
	stdout, stderr, err := pushThroughRealCheckers(t, f, chain("claude"))
	if err != nil {
		t.Fatalf("err = %v\n%s", err, stderr)
	}
	if !strings.Contains(stdout, "push it, the rebase") {
		t.Errorf("stdout names no order:\n%s", stdout)
	}
	if _, _, again := pushThroughRealCheckers(t, f, chain("claude")); !errors.Is(again, attestation.ErrPushRefused) {
		t.Fatalf("a spent token opened a second push: %v", again)
	}
}

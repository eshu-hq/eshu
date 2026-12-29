// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation/orders"
)

// ownerTable is an in-memory process table; comms maps pid to the executable.
type ownerTable struct {
	ppid  map[int]int
	comms map[int]string
}

func (o ownerTable) Lookup(pid int) (int, string, error) {
	comm, ok := o.comms[pid]
	if !ok {
		return 0, "", fmt.Errorf("no such pid %d", pid)
	}
	return o.ppid[pid], comm, nil
}

func (o ownerTable) StartTime(pid int) (string, error) { return fmt.Sprintf("start-%d", pid), nil }

func ownerFixture(t *testing.T) reviewAttestFixture {
	t.Helper()
	return newReviewAttestFixture(t)
}

func TestReviewAttestOwnerOrderRefusesAnAgentAncestor(t *testing.T) {
	t.Parallel()
	fixture := ownerFixture(t)
	table := ownerTable{ppid: map[int]int{os.Getpid(): 30, 30: 1}, comms: map[int]string{os.Getpid(): "/x/ci-gates", 30: "/opt/claude", 1: "launchd"}}
	var out bytes.Buffer
	err := runReviewAttestOwnerOrder([]string{"--repo-root", fixture.repo, "--branch", "feature", "--note", "push it"}, &out, table)
	if !errors.Is(err, orders.ErrMintByAgent) {
		t.Fatalf("err = %v, want ErrMintByAgent", err)
	}
	if out.Len() != 0 {
		t.Fatalf("a refused mint printed %q", out.String())
	}
}

func TestReviewAttestOwnerOrderMintsForAHumanAncestry(t *testing.T) {
	t.Parallel()
	fixture := ownerFixture(t)
	table := ownerTable{ppid: map[int]int{os.Getpid(): 30, 30: 1}, comms: map[int]string{os.Getpid(): "/x/ci-gates", 30: "/bin/zsh", 1: "launchd"}}
	var out bytes.Buffer
	args := []string{"--repo-root", fixture.repo, "--branch", "feature", "--note", "push it, the rebase"}
	if err := runReviewAttestOwnerOrder(args, &out, table); err != nil {
		t.Fatalf("mint: %v", err)
	}
	if !strings.Contains(out.String(), "owner order minted for branch feature") || strings.Contains(out.String(), "token") {
		t.Fatalf("output = %q", out.String())
	}
	common := fixture.gitOutput(t, "rev-parse", "--path-format=absolute", "--git-common-dir")
	files, _ := filepath.Glob(filepath.Join(strings.TrimSpace(common), "eshu-review", "owner-orders", "*.json"))
	if len(files) != 1 {
		t.Fatalf("token files = %v, want one", files)
	}
}

func TestReviewAttestOwnerOrderRejectsBadFlags(t *testing.T) {
	t.Parallel()
	fixture := ownerFixture(t)
	table := ownerTable{ppid: map[int]int{os.Getpid(): 1}, comms: map[int]string{os.Getpid(): "/x/ci-gates", 1: "launchd"}}
	for name, args := range map[string][]string{
		"no branch":    {"--repo-root", fixture.repo, "--note", "push it"},
		"no note":      {"--repo-root", fixture.repo, "--branch", "feature"},
		"extra arg":    {"--repo-root", fixture.repo, "--branch", "feature", "--note", "push it", "extra"},
		"unknown flag": {"--repo-root", fixture.repo, "--force"},
	} {
		if err := runReviewAttestOwnerOrder(args, &bytes.Buffer{}, table); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestReviewAttestOwnerOrderBinaryRefusesUnderTheForceAgentOverride runs the
// real binary: the test-only override can only make the caller an agent, so the
// mint refuses whatever the process tree is.
func TestReviewAttestOwnerOrderBinaryRefusesUnderTheForceAgentOverride(t *testing.T) {
	t.Parallel()
	fixture := ownerFixture(t)
	cmd := exec.Command(fixture.binary, "review-attest", "owner-order", "--repo-root", fixture.repo, "--branch", "feature", "--note", "push it")
	cmd.Env = append(repositoryIndependentTestEnv(os.Environ()), "ESHU_REVIEW_ATTEST_FORCE_AGENT=1")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "agent ancestor") {
		t.Fatalf("mint must refuse under the override: %v\n%s", err, out)
	}
}

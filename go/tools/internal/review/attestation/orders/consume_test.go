// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package orders

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation"
	"github.com/eshu-hq/eshu/go/tools/internal/review/attestation/testrepo"
)

var orderClock = time.Date(2026, 12, 5, 15, 0, 0, 0, time.UTC)

// harnessChain is a push's ancestry: the git process, a shell, and a harness.
func harnessChain(pid int, start string) []attestation.Ancestor {
	return []attestation.Ancestor{
		{PID: 900, PPID: 800, Name: "git", Start: "Sat Dec 5 15:00:00 2026"},
		{PID: pid, PPID: 1, Name: "claude", Start: start},
	}
}

const harnessStart = "Sat Dec 5 08:47:58 2026"

func promptToken(id string) Token {
	return Token{
		Schema: Schema, ID: id, Kind: "prompt", OrderLine: "push it",
		MintedAt:  orderClock.Add(-5 * time.Minute).Format(orderTimeFormat),
		ExpiresAt: orderClock.Add(55 * time.Minute).Format(orderTimeFormat),
		SessionID: "s1", PromptSHA256: "ab", HarnessPID: 4242, HarnessStart: harnessStart, HarnessComm: "claude",
	}
}

func terminalToken(id, branch, worktree string) Token {
	return Token{
		Schema: Schema, ID: id, Kind: "terminal", OrderLine: "push it, the rebase",
		MintedAt:  orderClock.Add(-5 * time.Minute).Format(orderTimeFormat),
		ExpiresAt: orderClock.Add(55 * time.Minute).Format(orderTimeFormat),
		Branch:    branch, WorktreeSHA256: worktree, Note: "push it, the rebase",
	}
}

const (
	tokenA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	tokenB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// putToken writes the token where the kit's mint would.
func putToken(t *testing.T, f testrepo.Repo, token Token) string {
	t.Helper()
	dir, err := Dir(f.Root)
	if err != nil {
		t.Fatalf("Dir: %v", err)
	}
	tokenAt := filepath.Join(dir, token.ID+".json")
	testrepo.WriteFile(t, tokenAt, tokenJSON(t, token))
	return tokenAt
}

func tokenJSON(t *testing.T, token Token) string {
	t.Helper()
	raw, err := json.MarshalIndent(token, "", "  ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(raw) + "\n"
}

func orderRequest(t *testing.T, f testrepo.Repo, chain []attestation.Ancestor) attestation.OwnerOrderRequest {
	t.Helper()
	worktree, err := attestation.WorktreeSHA256(f.Root)
	if err != nil {
		t.Fatalf("WorktreeSHA256: %v", err)
	}
	return attestation.OwnerOrderRequest{
		RepoRoot: f.Root, Branch: "feat/example", Head: f.Head(t), WorktreeSHA256: worktree,
		Chain: chain,
	}
}

func spend(req attestation.OwnerOrderRequest) attestation.OwnerOrderVerdict {
	return Checker{Now: func() time.Time { return orderClock }}.CheckOwnerOrder(context.Background(), req)
}

func TestOwnerOrderIsSpentOnceAndRedOnReuse(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	path := putToken(t, f, promptToken(tokenA))
	req := orderRequest(t, f, harnessChain(4242, harnessStart))
	first := spend(req)
	if !first.Passed || first.Order != "push it" || first.TokenID != tokenA || first.Kind != "prompt" {
		t.Fatalf("first spend = %+v", first)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the token is still in the pool: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), "used", tokenA+".json")); err != nil {
		t.Fatalf("the token did not move to used/: %v", err)
	}
	if again := spend(req); again.Passed || !strings.Contains(again.Reason, "push it") {
		t.Fatalf("reuse = %+v, want a refusal that names the phrase", again)
	}
}

func TestOwnerOrderRefusalGivesThePhraseAndTheTerminalCommand(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	verdict := spend(orderRequest(t, f, harnessChain(4242, harnessStart)))
	for _, want := range []string{"`push it`", "ci-gates review-attest owner-order", "--branch feat/example", "--repo-root " + f.Root} {
		if !strings.Contains(verdict.Reason, want) {
			t.Errorf("reason %q lacks %q", verdict.Reason, want)
		}
	}
}

func TestOwnerOrderRedCases(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		token func(worktree string) Token
		chain []attestation.Ancestor
		want  string
	}{
		{"expired", func(string) Token {
			tok := promptToken(tokenA)
			tok.MintedAt = orderClock.Add(-90 * time.Minute).Format(orderTimeFormat)
			tok.ExpiresAt = orderClock.Add(-30 * time.Minute).Format(orderTimeFormat)
			return tok
		}, harnessChain(4242, harnessStart), "expired"},
		{
			"minted under pid A, consumed under pid B", func(string) Token { return promptToken(tokenA) },
			harnessChain(5555, harnessStart), "not an ancestor",
		},
		{
			"same pid, different start time", func(string) Token { return promptToken(tokenA) },
			harnessChain(4242, "Sat Dec 5 09:00:00 2026"), "not an ancestor",
		},
		{"a negated order line", func(string) Token {
			tok := promptToken(tokenA)
			tok.OrderLine = "push it? wait"
			return tok
		}, harnessChain(4242, harnessStart), "not a push order"},
		{
			"a terminal token for another branch", func(w string) Token { return terminalToken(tokenA, "feat/other", w) },
			nil, "branch feat/other",
		},
		{
			"a terminal token for another worktree", func(string) Token { return terminalToken(tokenA, "feat/example", "deadbeef") },
			nil, "another worktree",
		},
		{
			"no harness ancestor for a prompt token", func(string) Token { return promptToken(tokenA) },
			nil, "not an ancestor",
		},
		{"a token that lives longer than the TTL", func(string) Token {
			tok := promptToken(tokenA)
			tok.ExpiresAt = orderClock.Add(10 * time.Hour).Format(orderTimeFormat)
			return tok
		}, harnessChain(4242, harnessStart), "more than"},
		{"a future-dated minted_at beyond clock skew", func(string) Token {
			tok := promptToken(tokenA)
			tok.MintedAt = orderClock.Add(10 * time.Minute).Format(orderTimeFormat)
			tok.ExpiresAt = orderClock.Add(10*time.Minute + TTL).Format(orderTimeFormat)
			return tok
		}, harnessChain(4242, harnessStart), "in the future"},
		{"expires_at before minted_at", func(string) Token {
			tok := promptToken(tokenA)
			tok.MintedAt = orderClock.Add(time.Minute).Format(orderTimeFormat)
			tok.ExpiresAt = orderClock.Add(30 * time.Second).Format(orderTimeFormat)
			return tok
		}, harnessChain(4242, harnessStart), "before minted_at"},
		{"a wrong schema", func(string) Token {
			tok := promptToken(tokenA)
			tok.Schema = "eshu.owner-order.v2"
			return tok
		}, harnessChain(4242, harnessStart), "schema"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := testrepo.New(t)
			req := orderRequest(t, f, tc.chain)
			path := putToken(t, f, tc.token(req.WorktreeSHA256))
			verdict := spend(req)
			if verdict.Passed || !strings.Contains(verdict.Reason, tc.want) {
				t.Fatalf("verdict = %+v, want a refusal containing %q", verdict, tc.want)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("a refused token must stay in the pool: %v", err)
			}
		})
	}
}

func TestTerminalOrderBindsBranchAndWorktree(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	req := orderRequest(t, f, nil)
	putToken(t, f, terminalToken(tokenA, "feat/example", req.WorktreeSHA256))
	if verdict := spend(req); !verdict.Passed || verdict.Kind != "terminal" {
		t.Fatalf("verdict = %+v", verdict)
	}
}

func TestOwnerOrderSkipsATokenForAnotherSessionAndSpendsTheNext(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	other := promptToken(tokenA)
	other.HarnessPID = 7777
	putToken(t, f, other)
	putToken(t, f, promptToken(tokenB))
	verdict := spend(orderRequest(t, f, harnessChain(4242, harnessStart)))
	if !verdict.Passed || verdict.TokenID != tokenB {
		t.Fatalf("verdict = %+v, want token B spent", verdict)
	}
	dir, _ := Dir(f.Root)
	if _, err := os.Stat(filepath.Join(dir, tokenA+".json")); err != nil {
		t.Fatalf("another session's token must stay: %v", err)
	}
}

func TestOwnerOrderRefusesUnreadableTokens(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	dir, err := Dir(f.Root)
	if err != nil {
		t.Fatalf("Dir: %v", err)
	}
	good := promptToken(tokenA)
	raw, _ := json.Marshal(good)
	testrepo.WriteFile(t, filepath.Join(dir, tokenA+".json"), strings.Replace(string(raw), "{", `{"surprise":1,`, 1))
	testrepo.WriteFile(t, filepath.Join(dir, tokenB+".json"), `{"schema":"eshu.owner-order.v1","id":"`+strings.Repeat("c", 32)+`"}`)
	if err := os.Symlink(filepath.Join(dir, tokenA+".json"), filepath.Join(dir, strings.Repeat("d", 32)+".json")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	testrepo.WriteFile(t, filepath.Join(dir, ".hidden.json"), "{}")
	verdict := spend(orderRequest(t, f, harnessChain(4242, harnessStart)))
	if verdict.Passed {
		t.Fatalf("an unreadable token was spent: %+v", verdict)
	}
	for _, want := range []string{"unknown field", "does not match the file name", "not a regular file"} {
		if !strings.Contains(verdict.Reason, want) {
			t.Errorf("reason lacks %q: %s", want, verdict.Reason)
		}
	}
}

func TestOwnerOrderIgnoresACopyOfASpentToken(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	req := orderRequest(t, f, harnessChain(4242, harnessStart))
	putToken(t, f, promptToken(tokenA))
	if !spend(req).Passed {
		t.Fatal("first spend failed")
	}
	putToken(t, f, promptToken(tokenA)) // copied back after it was spent
	if verdict := spend(req); verdict.Passed || !strings.Contains(verdict.Reason, "already spent") {
		t.Fatalf("a copied-back token was spent again: %+v", verdict)
	}
}

// TestConcurrentPushesSpendOneTokenOnce is the -race proof: of N pushes racing
// for one token, exactly one wins.
func TestConcurrentPushesSpendOneTokenOnce(t *testing.T) {
	t.Parallel()
	f := testrepo.New(t)
	putToken(t, f, promptToken(tokenA))
	req := orderRequest(t, f, harnessChain(4242, harnessStart))
	const racers = 24
	var wg sync.WaitGroup
	start := make(chan struct{})
	passed := make(chan attestation.OwnerOrderVerdict, racers)
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			passed <- spend(req)
		}()
	}
	close(start)
	wg.Wait()
	close(passed)
	wins := 0
	for verdict := range passed {
		if verdict.Passed {
			wins++
		}
	}
	if wins != 1 {
		t.Fatalf("%d pushes spent the one token, want exactly 1", wins)
	}
}

func TestOwnerOrderTokenKeyOrderMatchesTheContract(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(Token{})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	want := `{"schema":"","id":"","kind":"","order_line":"","minted_at":"","expires_at":"","session_id":"","prompt_sha256":"","harness_pid":0,"harness_start":"","harness_comm":"","branch":"","worktree_sha256":"","note":""}`
	if string(raw) != want {
		t.Fatalf("token keys = %s\nwant       %s", raw, want)
	}
}

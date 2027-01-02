// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rolechain

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/reducer"
)

func TestCloudResourceUIDMatchesCoreVector(t *testing.T) {
	t.Parallel()
	// Vector: sha256 of the canonical JSON core hashes for this identity.
	const want = "5b877da67514c673f188369f02a50c918c5b232cdcdc6660cd61bec76dfc6cbd"
	if got := roleUID("ci"); got != want {
		t.Fatalf("uid = %s, want %s", got, want)
	}
}

func upserts(ps []pair) map[string]pair {
	out := map[string]pair{}
	for _, p := range ps {
		if p.Op == reducer.OpUpsert {
			out[p.From+">"+p.To] = p
		}
	}
	return out
}

func retracts(ps []pair) map[string]bool {
	out := map[string]bool{}
	for _, p := range ps {
		if p.Op == reducer.OpRetract {
			out[p.From+">"+p.To] = true
		}
	}
	return out
}

// chainFacts is alice(user) -> a -> b -> c: role a trusts alice, b trusts a,
// c trusts b.
func chainFacts() []reducer.Fact {
	return []reducer.Fact{
		user("alice"), role("a"), role("b"), role("c"),
		trust("a", "a", userARN("alice")),
		trust("b", "b", roleARN("a")),
		trust("c", "c", roleARN("b")),
	}
}

func TestReduceEmitsOnlyMultiHopChains(t *testing.T) {
	t.Parallel()
	got := upserts(reducePairs(t, testRequest(t, chainFacts()...)))
	want := map[string]pair{
		userUID("alice") + ">" + roleUID("b"): {Op: reducer.OpUpsert, From: userUID("alice"), To: roleUID("b"), Hops: 2, Via: []string{roleUID("a")}, Source: "user"},
		userUID("alice") + ">" + roleUID("c"): {Op: reducer.OpUpsert, From: userUID("alice"), To: roleUID("c"), Hops: 3, Via: []string{roleUID("a"), roleUID("b")}, Source: "user"},
		roleUID("a") + ">" + roleUID("c"):     {Op: reducer.OpUpsert, From: roleUID("a"), To: roleUID("c"), Hops: 2, Via: []string{roleUID("b")}, Source: "role"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("upserts =\n%v\nwant\n%v", got, want)
	}
}

func TestReduceKeepsShortestChain(t *testing.T) {
	t.Parallel()
	// c also trusts a directly, so a->c is one hop and belongs to the pack;
	// alice->c shortens to two hops.
	facts := append(chainFacts(), trust("c-direct", "c", roleARN("a")))
	got := upserts(reducePairs(t, testRequest(t, facts...)))
	if _, ok := got[roleUID("a")+">"+roleUID("c")]; ok {
		t.Fatal("a->c is a direct trust and must not be emitted as a chain")
	}
	if p := got[userUID("alice")+">"+roleUID("c")]; p.Hops != 2 {
		t.Fatalf("alice->c hops = %d, want 2", p.Hops)
	}
}

func TestReduceIsCycleSafeAndDropsSelfReach(t *testing.T) {
	t.Parallel()
	facts := []reducer.Fact{
		role("a"), role("b"), role("c"),
		trust("a", "a", roleARN("c")),
		trust("b", "b", roleARN("a")),
		trust("c", "c", roleARN("b")),
	}
	got := upserts(reducePairs(t, testRequest(t, facts...)))
	if len(got) != 3 {
		t.Fatalf("a 3-cycle has 3 two-hop pairs, got %d: %v", len(got), got)
	}
	for key, p := range got {
		if p.From == p.To {
			t.Fatalf("self reach %s emitted", key)
		}
		if p.Hops != 2 {
			t.Fatalf("%s hops = %d, want 2", key, p.Hops)
		}
	}
}

func hopChain(n int) []reducer.Fact {
	facts := []reducer.Fact{user("alice"), role("r0"), trust("r0", "r0", userARN("alice"))}
	for i := 1; i < n; i++ {
		name := fmt.Sprintf("r%d", i)
		facts = append(facts, role(name), trust(name, name, roleARN(fmt.Sprintf("r%d", i-1))))
	}
	return facts
}

func TestReduceFailsClosedPastTheHopBound(t *testing.T) {
	t.Parallel()
	// MaxHops roles: alice reaches the last in exactly MaxHops hops.
	got := upserts(reducePairs(t, testRequest(t, hopChain(MaxHops)...)))
	if p := got[userUID("alice")+">"+roleUID(fmt.Sprintf("r%d", MaxHops-1))]; p.Hops != MaxHops {
		t.Fatalf("alice->r%d hops = %d, want %d", MaxHops-1, p.Hops, MaxHops)
	}
	// One more role puts a pair past the bound: refuse, never truncate.
	if _, err := Reduce(context.Background(), testRequest(t, hopChain(MaxHops+1)...)); !errors.Is(err, ErrHopBoundExceeded) {
		t.Fatalf("err = %v, want ErrHopBoundExceeded", err)
	}
}

func TestReduceFailsClosedPastTheIntentQuota(t *testing.T) {
	t.Parallel()
	req := testRequest(t, chainFacts()...)
	req.Quotas.MaxIntentsPerClaim = 3 // the chain needs 3 upserts + 3 one-hop retracts
	if _, err := Reduce(context.Background(), req); !errors.Is(err, ErrIntentQuotaExceeded) {
		t.Fatalf("err = %v, want ErrIntentQuotaExceeded", err)
	}
	req.Quotas.MaxIntentsPerClaim = 6
	if _, err := Reduce(context.Background(), req); err != nil {
		t.Fatalf("at the quota: %v", err)
	}
}

func TestReduceRetractsAPairThatShrankToOneHop(t *testing.T) {
	t.Parallel()
	// alice->b was a two-hop chain; b now trusts alice directly, so the pack
	// owns it and the plugin must withdraw its own alice->b edge.
	facts := append(chainFacts(), trust("b-alice", "b", userARN("alice")))
	got := reducePairs(t, testRequest(t, facts...))
	key := userUID("alice") + ">" + roleUID("b")
	if _, up := upserts(got)[key]; up {
		t.Fatal("alice->b is one hop and must not be upserted")
	}
	if !retracts(got)[key] {
		t.Fatal("alice->b must be retracted so a stale chain edge cannot survive")
	}
}

func TestReduceIgnoresStatementsThatAreNotAllowTrust(t *testing.T) {
	t.Parallel()
	deny := trust("deny", "b", roleARN("a"))
	deny.Payload["effect"] = "Deny"
	inline := trust("inline", "b", roleARN("a"))
	inline.Payload["policy_source"] = "inline"
	wildcard := trust("wild", "b", "arn:aws:iam::"+testAccount+":role/*")
	service := trust("svc", "b", "ec2.amazonaws.com")
	unscanned := trust("ghost", "b", roleARN("ghost"))
	facts := []reducer.Fact{
		user("alice"), role("a"), role("b"), role("c"),
		trust("a", "a", userARN("alice")), trust("c", "c", roleARN("b")),
		deny, inline, wildcard, service, unscanned,
	}
	if got := upserts(reducePairs(t, testRequest(t, facts...))); len(got) != 0 {
		t.Fatalf("no statement links a to b, want zero chains, got %v", got)
	}
	// Positive control: an Allow trust links the chain.
	facts = append(facts, trust("b", "b", roleARN("a")))
	if got := upserts(reducePairs(t, testRequest(t, facts...))); len(got) != 3 {
		t.Fatalf("with the trust statement, want 3 chain pairs, got %v", got)
	}
}

func TestReduceAbstainsOnAmbiguousARN(t *testing.T) {
	t.Parallel()
	twin := role("a")
	twin.StableKey = "res:twin"
	twin.Payload = map[string]any{
		"account_id": "999999999999", "region": "aws-global", "resource_type": "aws_iam_role",
		"resource_id": "AROATWIN", "arn": roleARN("a"),
	}
	facts := append(chainFacts(), twin)
	got := upserts(reducePairs(t, testRequest(t, facts...)))
	for key := range got {
		if strings.Contains(key, roleUID("a")) {
			t.Fatalf("role a is ambiguous, yet %s names it", key)
		}
	}
	if _, ok := got[userUID("alice")+">"+roleUID("b")]; ok {
		t.Fatal("alice reaches b only through ambiguous role a")
	}
}

func TestReduceRetractsChainsTombstonesBreak(t *testing.T) {
	t.Parallel()
	facts := chainFacts()
	facts[5] = tombstone(facts[5]) // b no longer trusts a
	got := reducePairs(t, testRequest(t, facts...))
	if ups := upserts(got); len(ups) != 0 {
		t.Fatalf("no chain survives, got upserts %v", ups)
	}
	// Every pair the full fact set reaches, one hop included, is withdrawn.
	want := map[string]bool{
		userUID("alice") + ">" + roleUID("a"): true,
		userUID("alice") + ">" + roleUID("b"): true,
		userUID("alice") + ">" + roleUID("c"): true,
		roleUID("a") + ">" + roleUID("b"):     true,
		roleUID("a") + ">" + roleUID("c"):     true,
		roleUID("b") + ">" + roleUID("c"):     true,
	}
	if r := retracts(got); !reflect.DeepEqual(r, want) {
		t.Fatalf("retracts = %v, want %v", r, want)
	}
}

func TestReduceRetractsChainsWhenNodeIsTombstoned(t *testing.T) {
	t.Parallel()
	facts := chainFacts()
	facts[2] = tombstone(facts[2]) // role b deleted
	got := reducePairs(t, testRequest(t, facts...))
	if ups := upserts(got); len(ups) != 0 {
		t.Fatalf("every chain runs through b, got upserts %v", ups)
	}
	if r := retracts(got); len(r) != 6 || !r[userUID("alice")+">"+roleUID("c")] {
		t.Fatalf("retracts = %v, want every pair the full fact set reached", r)
	}
}

func TestReduceKeysAreStableAndUnique(t *testing.T) {
	t.Parallel()
	facts := chainFacts()
	facts[5] = tombstone(facts[5])
	facts = append(facts, role("d"), trust("d", "d", roleARN("c")), role("e"), trust("e", "e", roleARN("d")))
	first, err := Reduce(context.Background(), testRequest(t, facts...))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, in := range first {
		meta := in.Meta()
		if seen[meta.IdempotencyKey] {
			t.Fatalf("duplicate idempotency key %s", meta.IdempotencyKey)
		}
		seen[meta.IdempotencyKey] = true
		if err := in.Validate(); err != nil {
			t.Fatalf("intent %s: %v", meta.IdempotencyKey, err)
		}
	}
	if len(first) == 0 {
		t.Fatal("fixture should emit intents")
	}
}

func TestReduceRejectsCanceledContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Reduce(ctx, testRequest(t, chainFacts()...)); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestReduceRetractsWhenTombstonedRoleSharesLiveARN(t *testing.T) {
	t.Parallel()
	// Role b was deleted and recreated twice under the same ARN (two distinct
	// tombstoned resource_ids plus one live resource_id). Meanwhile b now
	// trusts alice directly (shrinking alice->b to one hop) and c's trust of b
	// is tombstoned (breaking chains to c). Every prior tombstoned UID and the
	// live UID must still resolve in ever so no retract is suppressed.
	oldestB := role("b")
	oldestB.StableKey = "res:role-b-oldest"
	oldestB.Payload = map[string]any{
		"account_id": testAccount, "region": "aws-global", "resource_type": "aws_iam_role",
		"resource_id": "AROABOLDEST", "arn": roleARN("b"),
	}
	oldestB = tombstone(oldestB)
	oldestBUID := cloudResourceUID(testAccount, "aws-global", "aws_iam_role", "AROABOLDEST")

	oldB := role("b")
	oldB.StableKey = "res:role-b-old"
	oldB.Payload = map[string]any{
		"account_id": testAccount, "region": "aws-global", "resource_type": "aws_iam_role",
		"resource_id": "AROABOLD", "arn": roleARN("b"),
	}
	oldB = tombstone(oldB)
	oldBUID := cloudResourceUID(testAccount, "aws-global", "aws_iam_role", "AROABOLD")

	newB := role("b")
	newB.StableKey = "res:role-b-new"
	newB.Payload = map[string]any{
		"account_id": testAccount, "region": "aws-global", "resource_type": "aws_iam_role",
		"resource_id": "AROABNEW", "arn": roleARN("b"),
	}
	newBUID := cloudResourceUID(testAccount, "aws-global", "aws_iam_role", "AROABNEW")

	facts := []reducer.Fact{
		user("alice"), role("a"), oldestB, oldB, newB, role("c"),
		trust("a", "a", userARN("alice")),
		trust("b", "b", roleARN("a")),
		trust("b-alice", "b", userARN("alice")),
		tombstone(trust("c", "c", roleARN("b"))),
	}
	got := reducePairs(t, testRequest(t, facts...))
	if ups := upserts(got); len(ups) != 0 {
		t.Fatalf("no multi-hop chain survives, got upserts %v", ups)
	}
	r := retracts(got)
	for _, wantKey := range []string{
		userUID("alice") + ">" + newBUID,
		userUID("alice") + ">" + oldBUID,
		userUID("alice") + ">" + oldestBUID,
		userUID("alice") + ">" + roleUID("c"),
		roleUID("a") + ">" + roleUID("c"),
		newBUID + ">" + roleUID("c"),
		oldBUID + ">" + roleUID("c"),
		oldestBUID + ">" + roleUID("c"),
	} {
		if !r[wantKey] {
			t.Fatalf("missing retract for %s; got retracts=%v", wantKey, r)
		}
	}
}

func TestReduceIgnoresTombstonedChainPastHopBound(t *testing.T) {
	t.Parallel()
	// Start from a (MaxHops+1)-hop chain, then tombstone the middle link so
	// the live graph fits within MaxHops. ever must not fail closed on a
	// tombstoned path longer than MaxHops that no valid prior run could emit.
	facts := hopChain(MaxHops + 1)
	midIdx := -1
	for i, f := range facts {
		if f.Kind == FactKindPermission && trimmed(f.Payload, "principal_arn") == roleARN("r4") {
			midIdx = i
			break
		}
	}
	if midIdx < 0 {
		t.Fatal("fixture missing trust for r4")
	}
	facts[midIdx] = tombstone(facts[midIdx])

	got := reducePairs(t, testRequest(t, facts...))
	ups := upserts(got)
	if _, ok := ups[userUID("alice")+">"+roleUID("r3")]; !ok {
		t.Fatalf("expected surviving live chain alice->r3, got upserts=%v", ups)
	}
	if _, ok := ups[roleUID("r4")+">"+roleUID("r8")]; !ok {
		t.Fatalf("expected surviving live chain r4->r8, got upserts=%v", ups)
	}
	r := retracts(got)
	if !r[userUID("alice")+">"+roleUID("r4")] || !r[userUID("alice")+">"+roleUID("r5")] {
		t.Fatalf("expected broken pairs up to MaxHops to be retracted, got retracts=%v", r)
	}
}

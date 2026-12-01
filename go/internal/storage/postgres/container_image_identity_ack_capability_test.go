// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/containerimage"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestReducerQueueAckBindsContainerImageIdentityClaimEpoch(t *testing.T) {
	t.Parallel()

	claimedAt := time.Date(2026, time.September, 14, 12, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{}
	queue := ReducerQueue{
		database:      db,
		LeaseOwner:    "reducer-5854",
		LeaseDuration: time.Minute,
	}
	if err := queue.Ack(
		context.Background(),
		reducercontract.Intent{
			IntentID:     "intent-5854-single",
			Domain:       reducer.DomainContainerImageIdentity,
			AttemptCount: 7,
			ClaimEpoch:   71,
			ClaimedAt:    &claimedAt,
		},
		reducercontract.Result{},
	); err != nil {
		t.Fatalf("Ack() error = %v", err)
	}
	if got, want := len(db.execs), 1; got != want {
		t.Fatalf("Ack() exec count = %d, want %d", got, want)
	}
	assertContainerImageIdentityAttemptBoundAckQuery(t, db.execs[0].query)
	if got, want := len(db.execs[0].args), 10; got != want {
		t.Fatalf("target ACK arg count = %d, want %d", got, want)
	}
	if got, want := db.execs[0].args[3], int64(71); got != want {
		t.Fatalf("target ACK claim epoch arg = %#v, want %#v", got, want)
	}
	if got, want := db.execs[0].args[4], claimedAt; got != want {
		t.Fatalf("target ACK claimed_at arg = %#v, want %#v", got, want)
	}
	// A zero Result carries no gate signal and fails open (#8284): the
	// unwired single ACK still emits rather than starving consumers.
	if got, want := db.execs[0].args[5], true; got != want {
		t.Fatalf("target ACK emit arg = %#v, want %#v", got, want)
	}
}

// TestReducerQueueAckGatesIdentityEmissionOnSupportChanged is the #8284
// regression: a succeeded identity ACK emits the cross-scope completion
// event only when its paired result reports a changed support set (or
// carries no gate signal at all and fails open). An unchanged replay still
// transitions to succeeded; it just contributes no completion event, so the
// fanout never reopens downstream consumers for byte-identical truth.
func TestReducerQueueAckGatesIdentityEmissionOnSupportChanged(t *testing.T) {
	t.Parallel()

	claimedAt := time.Date(2026, time.October, 19, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name   string
		result reducercontract.Result
		want   bool
	}{
		{
			name:   "missing signal fails open",
			result: reducercontract.Result{},
			want:   true,
		},
		{
			name:   "changed set emits",
			result: reducercontract.Result{SubSignals: map[string]float64{containerimage.SupportChangedSignal: 1}},
			want:   true,
		},
		{
			name:   "unchanged set suppresses",
			result: reducercontract.Result{CanonicalWrites: 2, SubSignals: map[string]float64{containerimage.SupportChangedSignal: 0}},
			want:   false,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			db := &fakeExecQueryer{}
			queue := ReducerQueue{
				database:      db,
				LeaseOwner:    "reducer-8284",
				LeaseDuration: time.Minute,
			}
			if err := queue.Ack(
				context.Background(),
				reducercontract.Intent{
					IntentID:     "intent-8284-single",
					Domain:       reducer.DomainContainerImageIdentity,
					AttemptCount: 7,
					ClaimEpoch:   71,
					ClaimedAt:    &claimedAt,
				},
				test.result,
			); err != nil {
				t.Fatalf("Ack() error = %v", err)
			}
			if got, want := len(db.execs), 1; got != want {
				t.Fatalf("Ack() exec count = %d, want %d", got, want)
			}
			args := db.execs[0].args
			if got, want := len(args), 10; got != want {
				t.Fatalf("target ACK arg count = %d, want %d (emit flag + changed keys appended)", got, want)
			}
			if got, want := args[5], test.want; got != want {
				t.Fatalf("target ACK emit arg = %#v, want %#v", got, want)
			}
		})
	}
}

// TestReducerQueueAckBatchGatesIdentityEmissionOnSupportChanged is the #8284
// batch regression: every target item still ACKs to succeeded, but only the
// emit-approved ids reach the completion-event INSERT. A batch of pure
// unchanged replays selects no event rows.
func TestReducerQueueAckBatchGatesIdentityEmissionOnSupportChanged(t *testing.T) {
	t.Parallel()

	claimedAt := time.Date(2026, time.October, 19, 12, 0, 0, 0, time.UTC)
	intents := []reducercontract.Intent{
		{IntentID: "intent-8284-changed", Domain: reducer.DomainContainerImageIdentity, AttemptCount: 3, ClaimEpoch: 31, ClaimedAt: &claimedAt},
		{IntentID: "intent-8284-unchanged", Domain: reducer.DomainContainerImageIdentity, AttemptCount: 3, ClaimEpoch: 31, ClaimedAt: &claimedAt},
		{IntentID: "intent-8284-unwired", Domain: reducer.DomainContainerImageIdentity, AttemptCount: 3, ClaimEpoch: 31, ClaimedAt: &claimedAt},
	}
	results := []reducercontract.Result{
		{IntentID: "intent-8284-changed", SubSignals: map[string]float64{containerimage.SupportChangedSignal: 1}},
		{IntentID: "intent-8284-unchanged", CanonicalWrites: 2, SubSignals: map[string]float64{containerimage.SupportChangedSignal: 0}},
	}
	db := &fakeExecQueryer{execResults: []sql.Result{rowsAffectedResult{rowsAffected: 3}}}
	queue := ReducerQueue{
		database:      db,
		LeaseOwner:    "reducer-8284",
		LeaseDuration: time.Minute,
	}
	if err := queue.AckBatch(context.Background(), intents, results); err != nil {
		t.Fatalf("AckBatch() error = %v", err)
	}
	if got, want := len(db.execs), 1; got != want {
		t.Fatalf("AckBatch() exec count = %d, want %d", got, want)
	}
	if !strings.Contains(db.execs[0].query, "acknowledged.work_item_id = ANY(") {
		t.Fatalf("target batch ACK does not filter emission on emit-approved ids:\n%s", db.execs[0].query)
	}
	args := db.execs[0].args
	emitIDs, ok := args[len(args)-5].([]string)
	if !ok {
		t.Fatalf("target batch ACK emit arg = %#v, want emit-approved []string", args[len(args)-5])
	}
	emit := map[string]bool{}
	for _, id := range emitIDs {
		emit[id] = true
	}
	for _, id := range []string{"intent-8284-changed", "intent-8284-unwired"} {
		if !emit[id] {
			t.Errorf("emitIDs = %v, want %s to emit", emitIDs, id)
		}
	}
	if emit["intent-8284-unchanged"] {
		t.Errorf("emitIDs = %v, unchanged replay must not emit", emitIDs)
	}
}

func TestReducerQueueAckLeavesUnrelatedAndEmptyDomainsOnLegacyQuery(t *testing.T) {
	t.Parallel()

	for _, domain := range []reducercontract.Domain{reducer.DomainOwnership, ""} {
		db := &fakeExecQueryer{}
		queue := ReducerQueue{
			database:      db,
			LeaseOwner:    "reducer-5854",
			LeaseDuration: time.Minute,
		}
		if err := queue.Ack(
			context.Background(),
			reducercontract.Intent{
				IntentID: "intent-5854-legacy-dispatch",
				Domain:   domain,
			},
			reducercontract.Result{},
		); err != nil {
			t.Fatalf("Ack(domain=%q) error = %v", domain, err)
		}
		// #10879 phase 1 reports the terminal match count through
		// QueryContext, so the base ack lands in queries.
		if got, want := len(db.queries), 1; got != want {
			t.Fatalf("Ack(domain=%q) query count = %d, want %d", domain, got, want)
		}
		assertContainerImageIdentityLegacyAckQuery(t, db.queries[0].query)
	}
}

func TestReducerQueueAckBatchBindsContainerImageIdentityClaimEpochs(t *testing.T) {
	t.Parallel()
	claimedAt := time.Date(2026, time.September, 14, 12, 0, 0, 0, time.UTC)

	for _, test := range []struct {
		name        string
		intents     []reducercontract.Intent
		wantCapable bool
		wantMixed   bool
	}{
		{
			name: "target only",
			intents: []reducercontract.Intent{
				{
					IntentID:     "intent-5854-batch-target-a",
					Domain:       reducer.DomainContainerImageIdentity,
					AttemptCount: 3,
					ClaimEpoch:   31,
				},
				{
					IntentID:     "intent-5854-batch-target-b",
					Domain:       reducer.DomainContainerImageIdentity,
					AttemptCount: 3,
					ClaimEpoch:   32,
				},
			},
			wantCapable: true,
		},
		{
			name: "mixed",
			intents: []reducercontract.Intent{
				{
					IntentID:     "intent-5854-batch-mixed-target",
					Domain:       reducer.DomainContainerImageIdentity,
					AttemptCount: 7,
					ClaimEpoch:   71,
				},
				{
					IntentID:     "intent-5854-batch-mixed-unrelated",
					Domain:       reducer.DomainOwnership,
					AttemptCount: 9,
					ClaimEpoch:   0,
				},
			},
			wantCapable: true,
			wantMixed:   true,
		},
		{
			name: "unrelated only",
			intents: []reducercontract.Intent{
				{
					IntentID: "intent-5854-batch-unrelated-a",
					Domain:   reducer.DomainOwnership,
				},
				{
					IntentID: "intent-5854-batch-unrelated-b",
					Domain:   reducer.DomainGovernance,
				},
			},
		},
		{
			name: "empty domains",
			intents: []reducercontract.Intent{
				{IntentID: "intent-5854-batch-empty-a"},
				{IntentID: "intent-5854-batch-empty-b"},
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			for index := range test.intents {
				test.intents[index].ClaimedAt = &claimedAt
			}
			split, splitErr := splitReducerAckBatchIntents(test.intents)
			target, cicd, unrelated := split.target, split.cicd, split.unrelated
			if splitErr != nil {
				t.Fatalf("split intents: %v", splitErr)
			}
			var results []sql.Result
			for _, count := range []int{len(target), len(cicd)} {
				if count > 0 {
					results = append(results, rowsAffectedResult{rowsAffected: int64(count)})
				}
			}
			// #10879 phase 1: the unrelated block reports its match count
			// through QueryContext, so it consumes a staged matched count
			// instead of an exec result. The shared fake default (matched=1)
			// would short the multi-intent unrelated batches, so every
			// non-empty unrelated block stages its exact count.
			var queryResponses []queueFakeRows
			if len(unrelated) > 0 {
				queryResponses = append(queryResponses, queueFakeRows{rows: [][]any{{int64(len(unrelated))}}})
			}
			db := &fakeExecQueryer{execResults: results, queryResponses: queryResponses}
			queue := ReducerQueue{
				database:      db,
				LeaseOwner:    "reducer-5854",
				LeaseDuration: time.Minute,
			}
			if err := queue.AckBatch(context.Background(), test.intents, nil); err != nil {
				t.Fatalf("AckBatch() error = %v", err)
			}
			wantExecs := 0
			if len(target)+len(cicd) > 0 {
				wantExecs = 1
			}
			if got := len(db.execs); got != wantExecs {
				t.Fatalf("AckBatch() exec count = %d, want %d", got, wantExecs)
			}
			// The unrelated block reports its match count through a
			// QueryContext terminal ("AS matched"). Other QueryContext
			// calls (e.g. the post-batch producer wake) are incidental
			// reads this contract does not pin, so find the terminal by
			// shape instead of counting every query.
			matchedIdx := -1
			for i := range db.queries {
				if strings.Contains(db.queries[i].query, "AS matched") {
					if matchedIdx >= 0 {
						t.Fatalf("AckBatch() issued two match-count terminals: %q and %q",
							db.queries[matchedIdx].query, db.queries[i].query)
					}
					matchedIdx = i
				}
			}
			if len(unrelated) == 0 && matchedIdx >= 0 {
				t.Fatalf("AckBatch() issued an unexpected match-count terminal: %q", db.queries[matchedIdx].query)
			}
			matchedQuery := ""
			matchedArgs := []any(nil)
			if len(unrelated) > 0 {
				if matchedIdx < 0 {
					t.Fatal("AckBatch() issued no match-count terminal for the unrelated block")
				}
				matchedQuery = db.queries[matchedIdx].query
				matchedArgs = db.queries[matchedIdx].args
			}
			if test.wantCapable {
				assertContainerImageIdentityAttemptBoundAckQuery(t, db.execs[0].query)
				if !strings.Contains(
					db.execs[0].query,
					"work_item_id = ANY(",
				) {
					t.Fatalf(
						"target batch ACK does not use grouped id arrays:\n%s",
						db.execs[0].query,
					)
				}
				lockSection, _, _ := strings.Cut(db.execs[0].query, "), emitted AS (")
				if strings.Contains(lockSection, "unnest(") {
					t.Fatalf(
						"target batch ACK retained slower pair unnest in lock section:\n%s",
						lockSection,
					)
				}
				// #8284/#11920 append emit-approved ids plus 4 changed-key args
				// after the grouped claim triples.
				if got := len(db.execs[0].args); got < 10 || (got-7)%3 != 0 {
					t.Fatalf("target batch ACK arg count = %d, want grouped claim triples plus emit/key tail", got)
				}
				gotPairs := make(map[string]int64, len(test.intents))
				for argIndex := 2; argIndex < len(db.execs[0].args)-5; argIndex += 3 {
					ids, ok := db.execs[0].args[argIndex].([]string)
					if !ok {
						t.Fatalf(
							"target batch ACK ids arg %d = %#v, want []string",
							argIndex,
							db.execs[0].args[argIndex],
						)
					}
					epoch, ok := db.execs[0].args[argIndex+1].(int64)
					if !ok {
						t.Fatalf(
							"target batch ACK epoch arg %d = %#v, want int64",
							argIndex+1,
							db.execs[0].args[argIndex+1],
						)
					}
					for _, id := range ids {
						gotPairs[id] = epoch
					}
					if got, want := db.execs[0].args[argIndex+2], claimedAt; got != want {
						t.Fatalf("target batch ACK claimed_at arg = %#v, want %#v", got, want)
					}
				}
				for _, intent := range test.intents {
					if intent.Domain != reducer.DomainContainerImageIdentity {
						continue
					}
					if gotPairs[intent.IntentID] != intent.ClaimEpoch {
						t.Fatalf(
							"target batch ACK epoch[%s] = %d, want %d",
							intent.IntentID,
							gotPairs[intent.IntentID],
							intent.ClaimEpoch,
						)
					}
				}
				if test.wantMixed {
					assertContainerImageIdentityLegacyAckQuery(t, matchedQuery)
					ids, ok := matchedArgs[2].([]string)
					if !ok || len(ids) != 1 || ids[0] != "intent-5854-batch-mixed-unrelated" {
						got := matchedArgs[2]
						t.Fatalf("mixed unrelated ACK ids = %#v, want one expected id", got)
					}
				}
				return
			}
			assertContainerImageIdentityLegacyAckQuery(t, matchedQuery)
			if !strings.Contains(matchedQuery, "unnest($3::text[], $4::timestamptz[])") {
				t.Fatalf(
					"generic batch ACK no longer binds exact claim pairs:\n%s",
					matchedQuery,
				)
			}
		})
	}
}

func assertContainerImageIdentityAttemptBoundAckQuery(t *testing.T, query string) {
	t.Helper()

	for _, want := range []string{
		"container_image_identity_v2_authorized_status",
		"THEN 'succeeded'",
		"container_image_identity_claim_epoch",
		"domain = 'container_image_identity'",
		"INSERT INTO cross_scope_completion_events",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("reducer ACK query missing %q:\n%s", want, query)
		}
	}
	for _, forbidden := range []string{
		"set_config(",
		"eshu_internal.container_image_identity_ack_v1",
		"WITH ack_capability",
	} {
		if strings.Contains(query, forbidden) {
			t.Fatalf("target ACK query retained %q:\n%s", forbidden, query)
		}
	}
}

func assertContainerImageIdentityLegacyAckQuery(t *testing.T, query string) {
	t.Helper()
	for _, forbidden := range []string{
		"set_config(",
		"eshu_internal.container_image_identity_ack_v1",
		"WITH ack_capability",
	} {
		if strings.Contains(query, forbidden) {
			t.Fatalf("legacy ACK query contains %q:\n%s", forbidden, query)
		}
	}
}

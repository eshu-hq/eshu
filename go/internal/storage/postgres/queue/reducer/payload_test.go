// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
)

func TestReducerQueuePreservesIntentPayloadMetadata(t *testing.T) {
	t.Parallel()
	db := &reducerRecordingDB{}
	queue := NewReducerQueue(db, "worker-1", time.Minute)
	now := time.Date(2026, time.June, 18, 2, 30, 0, 0, time.UTC)
	intent := runtime.ReducerIntent{
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       reducer.DomainCodeFunctionSummary,
		EntityKey:    "code_function_summary:scope-1",
		Reason:       "value-flow gate scanned; reconcile function summaries",
		FactID:       "marker-1",
		SourceSystem: "git",
		Payload: map[string]any{
			"repo_id":       "repo-1",
			"full_snapshot": true,
			"source_system": "malicious-overwrite",
		},
	}

	if _, err := queue.EnqueueReducerBatch(context.Background(), []runtime.ReducerIntent{intent}, now); err != nil {
		t.Fatalf("EnqueueReducerBatch error: %v", err)
	}
	payload, err := payloadstore.UnmarshalPayload(db.execs[0].args[7].([]byte))
	if err != nil {
		t.Fatalf("unmarshal enqueue payload: %v", err)
	}
	if payload["repo_id"] != "repo-1" || payload["full_snapshot"] != true {
		t.Fatalf("payload = %#v, want summary metadata", payload)
	}
	if payload["source_system"] != "git" {
		t.Fatalf("source_system = %#v, want reserved key to win", payload["source_system"])
	}

	rows := &queueFakeRows{rows: [][]any{{
		"work-1",
		"scope-1",
		"gen-1",
		string(reducer.DomainCodeFunctionSummary),
		1,
		int64(0),
		now,
		now,
		now,
		db.execs[0].args[7].([]byte),
	}}}
	claimed, err := ScanReducerIntent(rows)
	if err != nil {
		t.Fatalf("ScanReducerIntent error: %v", err)
	}
	if claimed.Payload["repo_id"] != "repo-1" || claimed.Payload["full_snapshot"] != true {
		t.Fatalf("claimed payload = %#v, want metadata preserved", claimed.Payload)
	}
	if intent.Payload["source_system"] != "malicious-overwrite" {
		t.Fatalf("caller intent.Payload was mutated: source_system = %#v", intent.Payload["source_system"])
	}
	if _, mutated := intent.Payload["entity_key"]; mutated {
		t.Fatalf("caller intent.Payload was mutated with reserved key: %#v", intent.Payload)
	}
}

func TestReducerQueueEnqueueNilPayloadInitializesReservedKeys(t *testing.T) {
	t.Parallel()
	db := &reducerRecordingDB{}
	queue := NewReducerQueue(db, "worker-1", time.Minute)
	now := time.Date(2026, time.June, 18, 2, 30, 0, 0, time.UTC)
	intent := runtime.ReducerIntent{
		ScopeID:      "scope-nil",
		GenerationID: "gen-nil",
		Domain:       reducer.DomainCodeFunctionSummary,
		EntityKey:    "entity-nil",
		Reason:       "nil-payload-reason",
		FactID:       "fact-nil",
		SourceSystem: "git",
	}

	if _, err := queue.EnqueueReducerBatch(context.Background(), []runtime.ReducerIntent{intent}, now); err != nil {
		t.Fatalf("EnqueueReducerBatch error: %v", err)
	}
	payload, err := payloadstore.UnmarshalPayload(db.execs[0].args[7].([]byte))
	if err != nil {
		t.Fatalf("unmarshal enqueue payload: %v", err)
	}
	if payload["entity_key"] != "entity-nil" ||
		payload["reason"] != "nil-payload-reason" ||
		payload["fact_id"] != "fact-nil" ||
		payload["source_system"] != "git" {
		t.Fatalf("payload = %#v, want reserved keys populated for nil intent.Payload", payload)
	}
}

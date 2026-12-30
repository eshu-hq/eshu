// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package webhookstore_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/webhook"
	"github.com/eshu-hq/eshu/go/internal/workflow/webhook"
)

func TestWebhookTriggerSchemaDefinesDurableDedupeKeys(t *testing.T) {
	t.Parallel()

	schema := webhookstore.WebhookTriggerSchemaSQL()
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS webhook_refresh_triggers",
		"delivery_key TEXT NOT NULL",
		"refresh_key TEXT NOT NULL",
		"pull_request_number TEXT NOT NULL DEFAULT ''",
		"pull_request_url TEXT NOT NULL DEFAULT ''",
		"pull_request_title TEXT NOT NULL DEFAULT ''",
		"PRIMARY KEY (trigger_id)",
		"failed_at TIMESTAMPTZ NULL",
		"webhook_refresh_triggers_pr_commit_idx",
		"CREATE UNIQUE INDEX IF NOT EXISTS webhook_refresh_triggers_refresh_key_idx",
		"CREATE INDEX IF NOT EXISTS webhook_refresh_triggers_status_received_idx",
		"ON webhook_refresh_triggers (status, received_at ASC, trigger_id ASC)",
	} {
		if !strings.Contains(schema, want) {
			t.Fatalf("webhookstore.WebhookTriggerSchemaSQL() missing %q:\n%s", want, schema)
		}
	}
}

func TestWebhookTriggerStoreStoreTriggerUpsertsAcceptedTrigger(t *testing.T) {
	t.Parallel()

	receivedAt := time.Date(2026, time.May, 12, 14, 0, 0, 0, time.UTC)
	trigger := webhook.Trigger{
		Provider:             webhook.ProviderGitHub,
		EventKind:            webhook.EventKindPush,
		Decision:             webhook.DecisionAccepted,
		DeliveryID:           "delivery-1",
		RepositoryExternalID: "42",
		RepositoryFullName:   "eshu-hq/eshu",
		DefaultBranch:        "main",
		Ref:                  "refs/heads/main",
		BeforeSHA:            "1111111111111111111111111111111111111111",
		TargetSHA:            "2222222222222222222222222222222222222222",
		PullRequestNumber:    "42",
		PullRequestURL:       "https://github.com/eshu-hq/eshu/pull/42",
		PullRequestTitle:     "INC-123 fix checkout deploy",
		Sender:               "linuxdynasty",
	}
	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{webhookTriggerRow(trigger, webhook.TriggerStatusQueued, receivedAt)},
	}
	store := webhookstore.NewWebhookTriggerStore(db)

	stored, err := store.StoreTrigger(context.Background(), trigger, receivedAt)
	if err != nil {
		t.Fatalf("StoreTrigger() error = %v, want nil", err)
	}
	if stored.Status != webhook.TriggerStatusQueued {
		t.Fatalf("Status = %q, want %q", stored.Status, webhook.TriggerStatusQueued)
	}
	if stored.TriggerID == "" || stored.DeliveryKey == "" || stored.RefreshKey == "" {
		t.Fatalf("stored trigger missing durable keys: %#v", stored)
	}
	if got, want := len(db.Queries), 1; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
	if !strings.Contains(db.Queries[0].Query, "INSERT INTO webhook_refresh_triggers") {
		t.Fatalf("query missing insert: %s", db.Queries[0].Query)
	}
	if !strings.Contains(db.Queries[0].Query, "ON CONFLICT (refresh_key) DO UPDATE") {
		t.Fatalf("query missing refresh-key upsert: %s", db.Queries[0].Query)
	}
	if !strings.Contains(db.Queries[0].Query, "status = CASE") {
		t.Fatalf("query missing ignored-to-queued status transition: %s", db.Queries[0].Query)
	}
	if !strings.Contains(db.Queries[0].Query, "RETURNING") {
		t.Fatalf("query missing persisted row return: %s", db.Queries[0].Query)
	}
	for _, want := range []string{
		"event_kind = CASE",
		"pull_request_number",
		"pull_request_url = COALESCE(NULLIF(EXCLUDED.pull_request_url, ''), webhook_refresh_triggers.pull_request_url)",
		"pull_request_url",
		"pull_request_title",
	} {
		if !strings.Contains(db.Queries[0].Query, want) {
			t.Fatalf("query missing %q: %s", want, db.Queries[0].Query)
		}
	}
	if stored.PullRequestURL != trigger.PullRequestURL {
		t.Fatalf("PullRequestURL = %q, want %q", stored.PullRequestURL, trigger.PullRequestURL)
	}
}

func TestWebhookTriggerStoreStoreTriggerPersistsIgnoredDecision(t *testing.T) {
	t.Parallel()

	receivedAt := time.Date(2026, time.May, 12, 14, 0, 0, 0, time.UTC)
	trigger := webhook.Trigger{
		Provider:             webhook.ProviderGitLab,
		EventKind:            webhook.EventKindPush,
		Decision:             webhook.DecisionIgnored,
		Reason:               webhook.ReasonTagRef,
		DeliveryID:           "delivery-2",
		RepositoryExternalID: "77",
		RepositoryFullName:   "eshu-hq/eshu",
		DefaultBranch:        "main",
		Ref:                  "refs/tags/v1.0.0",
		TargetSHA:            "3333333333333333333333333333333333333333",
	}
	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{webhookTriggerRow(trigger, webhook.TriggerStatusIgnored, receivedAt)},
	}
	store := webhookstore.NewWebhookTriggerStore(db)

	stored, err := store.StoreTrigger(context.Background(), trigger, receivedAt)
	if err != nil {
		t.Fatalf("StoreTrigger() error = %v, want nil", err)
	}
	if stored.Status != webhook.TriggerStatusIgnored {
		t.Fatalf("Status = %q, want %q", stored.Status, webhook.TriggerStatusIgnored)
	}
	if got := db.Queries[0].Args[19]; got != string(webhook.TriggerStatusIgnored) {
		t.Fatalf("status arg = %v, want ignored", got)
	}
}

func TestWebhookTriggerStoreStoreTriggerReturnsPersistedStatusOnDuplicate(t *testing.T) {
	t.Parallel()

	receivedAt := time.Date(2026, time.May, 12, 14, 0, 0, 0, time.UTC)
	trigger := webhook.Trigger{
		Provider:             webhook.ProviderGitHub,
		EventKind:            webhook.EventKindPush,
		Decision:             webhook.DecisionAccepted,
		DeliveryID:           "delivery-1",
		RepositoryExternalID: "42",
		RepositoryFullName:   "eshu-hq/eshu",
		DefaultBranch:        "main",
		Ref:                  "refs/heads/main",
		TargetSHA:            "2222222222222222222222222222222222222222",
	}
	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{webhookTriggerRow(trigger, webhook.TriggerStatusHandedOff, receivedAt)},
	}
	store := webhookstore.NewWebhookTriggerStore(db)

	stored, err := store.StoreTrigger(context.Background(), trigger, receivedAt)
	if err != nil {
		t.Fatalf("StoreTrigger() error = %v, want nil", err)
	}
	if stored.Status != webhook.TriggerStatusHandedOff {
		t.Fatalf("Status = %q, want persisted handed_off status", stored.Status)
	}
}

func TestWebhookTriggerStoreClaimQueuedTriggersUsesSkipLocked(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 12, 14, 0, 0, 0, time.UTC)
	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{
				"trigger-1", "delivery-key", "refresh-key",
				string(webhook.ProviderGitHub), string(webhook.EventKindPush),
				string(webhook.DecisionAccepted), "",
				"delivery-1", "42", "eshu-hq/eshu", "main", "refs/heads/main",
				"before", "after", "", "linuxdynasty",
				"", "", "",
				string(webhook.TriggerStatusClaimed), 0, now, now, int64(1),
			}}},
		},
	}
	store := webhookstore.NewWebhookTriggerStore(db)

	triggers, err := store.ClaimQueuedTriggers(context.Background(), "collector-git", now, 10)
	if err != nil {
		t.Fatalf("ClaimQueuedTriggers() error = %v, want nil", err)
	}
	if got, want := len(triggers), 1; got != want {
		t.Fatalf("len(triggers) = %d, want %d", got, want)
	}
	if triggers[0].Status != webhook.TriggerStatusClaimed {
		t.Fatalf("Status = %q, want %q", triggers[0].Status, webhook.TriggerStatusClaimed)
	}
	if triggers[0].ClaimFencingToken != 1 {
		t.Fatalf("ClaimFencingToken = %d, want 1", triggers[0].ClaimFencingToken)
	}
	if !strings.Contains(db.Queries[0].Query, "FOR UPDATE SKIP LOCKED") {
		t.Fatalf("claim query missing SKIP LOCKED: %s", db.Queries[0].Query)
	}
	if !strings.Contains(webhookstore.WebhookTriggerSchemaSQL(), "ON webhook_refresh_triggers (status, received_at ASC, trigger_id ASC)") {
		t.Fatalf("schema missing claim order index:\n%s", webhookstore.WebhookTriggerSchemaSQL())
	}
	if !strings.Contains(db.Queries[0].Query, "status = 'queued'") {
		t.Fatalf("claim query missing queued filter: %s", db.Queries[0].Query)
	}
}

// TestWebhookTriggerStoreHasQueuedAcceptedTriggersProbesWithoutClaiming
// pins the #8123 sweep-yield probe: one read-only EXISTS over queued
// accepted rows, never a claim (no FOR UPDATE, no status write).
func TestWebhookTriggerStoreHasQueuedAcceptedTriggersProbesWithoutClaiming(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{Data: [][]any{{true}}}},
	}
	store := webhookstore.NewWebhookTriggerStore(db)

	queued, err := store.HasQueuedAcceptedTriggers(context.Background())
	if err != nil {
		t.Fatalf("HasQueuedAcceptedTriggers() error = %v, want nil", err)
	}
	if !queued {
		t.Fatal("HasQueuedAcceptedTriggers() = false, want true")
	}
	if got, want := len(db.Queries), 1; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
	query := db.Queries[0].Query
	for _, want := range []string{"SELECT EXISTS", "status = 'queued'", "decision = 'accepted'"} {
		if !strings.Contains(query, want) {
			t.Fatalf("probe query missing %q: %s", want, query)
		}
	}
	if strings.Contains(query, "FOR UPDATE") || strings.Contains(query, "UPDATE ") {
		t.Fatalf("probe query must stay read-only, got: %s", query)
	}
	if len(db.Execs) != 0 {
		t.Fatalf("probe executed %d writes, want 0", len(db.Execs))
	}
}

func TestWebhookTriggerStoreMarkTriggersHandedOffRequiresIDs(t *testing.T) {
	t.Parallel()

	store := webhookstore.NewWebhookTriggerStore(&fake.ExecQueryer{})
	if err := store.MarkTriggersHandedOff(context.Background(), nil, time.Now()); err == nil {
		t.Fatal("MarkTriggersHandedOff() error = nil, want missing ids error")
	}
}

func TestWebhookTriggerStoreMarkTriggersHandedOffUsesIndividualIDParameters(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{}
	store := webhookstore.NewWebhookTriggerStore(db)
	now := time.Date(2026, time.May, 12, 14, 0, 0, 0, time.UTC)

	triggers := []webhook.StoredTrigger{
		{TriggerID: "trigger-2", ClaimFencingToken: 1},
		{TriggerID: "trigger-1", ClaimFencingToken: 2},
		{TriggerID: "trigger-2", ClaimFencingToken: 1},
	}
	err := store.MarkTriggersHandedOff(context.Background(), triggers, now)
	if err != nil {
		t.Fatalf("MarkTriggersHandedOff() error = %v, want nil", err)
	}
	if got, want := len(db.Execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if strings.Contains(db.Execs[0].Query, "ANY($1)") {
		t.Fatalf("query still uses array parameter: %s", db.Execs[0].Query)
	}
	if !strings.Contains(db.Execs[0].Query, "($1, $2::bigint), ($3, $4::bigint), ($5, $6::bigint)") {
		t.Fatalf("query missing individual fenced placeholders: %s", db.Execs[0].Query)
	}
	if !strings.Contains(db.Execs[0].Query, "trigger.claim_fencing_token = fenced.fencing_token") {
		t.Fatalf("query missing fencing predicate: %s", db.Execs[0].Query)
	}
	wantArgs := []any{"trigger-2", int64(1), "trigger-1", int64(2), "trigger-2", int64(1), now}
	if got := db.Execs[0].Args; len(got) != len(wantArgs) {
		t.Fatalf("arg count = %d, want %d", len(got), len(wantArgs))
	} else {
		for i, want := range wantArgs {
			if got[i] != want {
				t.Fatalf("arg %d = %v, want %v", i, got[i], want)
			}
		}
	}
}

func TestWebhookTriggerStoreMarkTriggersFailedPersistsFailureDetails(t *testing.T) {
	t.Parallel()

	db := &fake.ExecQueryer{}
	store := webhookstore.NewWebhookTriggerStore(db)
	now := time.Date(2026, time.May, 12, 14, 0, 0, 0, time.UTC)

	triggers := []webhook.StoredTrigger{{TriggerID: "trigger-1", ClaimFencingToken: 4}}
	err := store.MarkTriggersFailed(context.Background(), triggers, now, "sync_git_failed", "git unavailable")
	if err != nil {
		t.Fatalf("MarkTriggersFailed() error = %v, want nil", err)
	}
	if got, want := len(db.Execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if !strings.Contains(db.Execs[0].Query, "status = 'failed'") {
		t.Fatalf("query missing failed status: %s", db.Execs[0].Query)
	}
	if !strings.Contains(db.Execs[0].Query, "failed_at = $5") {
		t.Fatalf("query missing failed_at timestamp: %s", db.Execs[0].Query)
	}
	if strings.Contains(db.Execs[0].Query, "ANY($1)") {
		t.Fatalf("query still uses array parameter: %s", db.Execs[0].Query)
	}
	if !strings.Contains(db.Execs[0].Query, "($1, $2::bigint)") {
		t.Fatalf("query missing fenced placeholder pair: %s", db.Execs[0].Query)
	}
	if !strings.Contains(db.Execs[0].Query, "trigger.claim_fencing_token = fenced.fencing_token") {
		t.Fatalf("query missing fencing predicate: %s", db.Execs[0].Query)
	}
	wantArgs := []any{"trigger-1", int64(4), "sync_git_failed", "git unavailable", now}
	if got := db.Execs[0].Args; len(got) != len(wantArgs) {
		t.Fatalf("arg count = %d, want %d", len(got), len(wantArgs))
	} else {
		for i, want := range wantArgs {
			if got[i] != want {
				t.Fatalf("arg %d = %v, want %v", i, got[i], want)
			}
		}
	}
}

func webhookTriggerRow(trigger webhook.Trigger, status webhook.TriggerStatus, now time.Time) fake.Rows {
	return fake.Rows{Data: [][]any{{
		"trigger-1", "delivery-key", "refresh-key",
		string(trigger.Provider), string(trigger.EventKind),
		string(trigger.Decision), string(trigger.Reason),
		trigger.DeliveryID, trigger.RepositoryExternalID, trigger.RepositoryFullName,
		trigger.DefaultBranch, trigger.Ref, trigger.BeforeSHA, trigger.TargetSHA,
		trigger.Action, trigger.Sender, trigger.PullRequestNumber, trigger.PullRequestURL,
		trigger.PullRequestTitle, string(status), 0, now, now, int64(3),
	}}}
}

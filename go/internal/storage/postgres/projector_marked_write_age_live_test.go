// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #7471 stuck-write signal proof (the oldest set marker on a non-terminal generation with open projector work; terminal (superseded, completed, failed) and unmarked generations excluded; gauge rests at zero when empty), untagged and gated by the ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN env Skip; Postgres only; under 0.5s locally; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_AWS_DRIFT_ARN_PROOF_DISPOSABLE ESHU_AWS_DRIFT_ARN_PROOF_DSN ESHU_DEFERRED_PARTITION_PROOF_DISPOSABLE ESHU_DEFERRED_PARTITION_PROOF_DSN ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN ESHU_REDUCER_FAIRNESS_PROOF_DSN

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/observer"
)

// markedWriteOldestAgeSeed plants one marked generation per lifecycle state:
// gen-marked-live is the stuck write (active, marker 90s old, running work),
// gen-marked-retry is a marked write awaiting retry, gen-marked-retired is a
// completed generation whose monotonic marker must not alarm,
// gen-marked-failed is a failed generation with a 2-hour-old marker and a
// replayed pending row (the ReplayFailedWorkItems shape: the generation stays
// failed while the work returns to pending), and gen-unmarked is live work
// that never started its graph write.
const markedWriteOldestAgeSeed = `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
) VALUES ('scope-hb-live', 'repository', 'github', 'proof/hb-live', 'git',
          'proof/hb-live', now(), now(), 'active', 'gen-marked-live'),
         ('scope-hb-retry', 'repository', 'github', 'proof/hb-retry', 'git',
          'proof/hb-retry', now(), now(), 'active', 'gen-marked-retry'),
         ('scope-hb-unmarked', 'repository', 'github', 'proof/hb-unmarked', 'git',
          'proof/hb-unmarked', now(), now(), 'active', 'gen-unmarked');
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status,
    projection_write_started_at
) VALUES ('gen-marked-live', 'scope-hb-live', 'push', now() - interval '5 minutes',
          now() - interval '5 minutes', 'active', now() - interval '90 seconds'),
         ('gen-marked-retry', 'scope-hb-retry', 'push', now() - interval '4 minutes',
          now() - interval '4 minutes', 'active', now() - interval '30 seconds'),
         ('gen-marked-retired', 'scope-hb', 'push', now() - interval '2 hours',
          now() - interval '2 hours', 'completed', now() - interval '1 hour'),
         ('gen-marked-failed', 'scope-hb', 'push', now() - interval '3 hours',
          now() - interval '3 hours', 'failed', now() - interval '2 hours'),
         ('gen-unmarked', 'scope-hb-unmarked', 'push', now() - interval '3 minutes',
          now() - interval '3 minutes', 'active', NULL);
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, lease_owner, claim_until, visible_at, payload,
    created_at, updated_at
) VALUES ('projector_scope-hb_gen-marked-live', 'scope-hb-live', 'gen-marked-live',
          'projector', 'source_local', 'running', 1, 'proof-worker',
          now() + interval '1 hour', now(), '{}'::jsonb, now(), now()),
         ('projector_scope-hb_gen-marked-retry', 'scope-hb-retry', 'gen-marked-retry',
          'projector', 'source_local', 'retrying', 2, 'proof-worker',
          now() - interval '1 minute', now(), '{}'::jsonb, now(), now()),
         ('projector_scope-hb_gen-marked-failed', 'scope-hb', 'gen-marked-failed',
          'projector', 'source_local', 'pending', 0, NULL,
          NULL, now(), '{}'::jsonb, now(), now()),
         ('projector_scope-hb_gen-unmarked', 'scope-hb-unmarked', 'gen-unmarked',
          'projector', 'source_local', 'pending', 0, NULL,
          NULL, now(), '{}'::jsonb, now(), now());
`

// TestQueueObserverStoreProjectorMarkedWriteOldestAgeLive proves the #7471
// stuck-write signal: the age of the oldest set marker on a non-terminal
// generation with open projector work. The retired generation's hour-old
// marker, the failed generation's two-hour-old marker behind its replayed
// pending row, and the unmarked generation must not move the gauge.
func TestQueueObserverStoreProjectorMarkedWriteOldestAgeLive(t *testing.T) {
	database := heartbeatProofDB(t, markedWriteOldestAgeSeed)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	observer := observer.NewQueueObserverStore(SQLDB{DB: database})
	age, err := observer.ProjectorMarkedWriteOldestAge(ctx)
	if err != nil {
		t.Fatalf("ProjectorMarkedWriteOldestAge() error = %v", err)
	}
	if age < 80 || age > 150 {
		t.Fatalf("ProjectorMarkedWriteOldestAge() = %v, want the ~90s marked live write (terminal and unmarked generations excluded)", age)
	}
}

// TestQueueObserverStoreProjectorMarkedWriteOldestAgeEmptyLive proves the
// gauge rests at zero when no non-terminal generation with open projector
// work holds a marker.
func TestQueueObserverStoreProjectorMarkedWriteOldestAgeEmptyLive(t *testing.T) {
	database := heartbeatProofDB(t, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status,
    projection_write_started_at
) VALUES ('gen-old-retired', 'scope-hb', 'push', now() - interval '2 hours',
          now() - interval '2 hours', 'completed', now() - interval '1 hour');
`)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	observer := observer.NewQueueObserverStore(SQLDB{DB: database})
	age, err := observer.ProjectorMarkedWriteOldestAge(ctx)
	if err != nil {
		t.Fatalf("ProjectorMarkedWriteOldestAge() error = %v", err)
	}
	if age != 0 {
		t.Fatalf("ProjectorMarkedWriteOldestAge() = %v, want 0 with no marked live write", age)
	}
}

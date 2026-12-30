// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

type containerImageIdentityRetryableFailure struct{}

func (containerImageIdentityRetryableFailure) Error() string   { return "synthetic retryable failure" }
func (containerImageIdentityRetryableFailure) Retryable() bool { return true }

func TestContainerImageIdentityFailureStatusAuthorizationLive(t *testing.T) {
	db := openContainerImageIdentityAckDMLProofDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	// Live clock: the Fail fence requires claim_until > clock_timestamp().
	now := time.Now().UTC().Truncate(time.Microsecond)

	for _, test := range []struct {
		name        string
		suffix      string
		cause       error
		maxAttempts int
		wantStatus  string
		wantClass   string
	}{
		{
			name: "retry", suffix: "retry",
			cause:       containerImageIdentityRetryableFailure{},
			maxAttempts: 3, wantStatus: "retrying",
			wantClass: "reducer_retryable",
		},
		{
			name: "dead letter", suffix: "dead-letter",
			cause:       errors.New("synthetic terminal failure"),
			maxAttempts: 1, wantStatus: "dead_letter",
			wantClass: "projection_bug",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			scopeID := "repository:5854-failure-" + test.suffix
			generationID := "generation:5854-failure-" + test.suffix
			workItemID := "work-5854-failure-" + test.suffix
			owner := "reducer-5854-failure-" + test.suffix
			seedContainerImageIdentityAckScope(t, ctx, db, scopeID)
			seedContainerImageIdentityAckGeneration(
				t, ctx, db, scopeID, generationID,
			)
			seedContainerImageIdentityAckWorkItem(
				t, ctx, db, workItemID, scopeID, generationID,
				owner, now.Add(time.Minute), now,
			)
			insertContainerImageIdentityCutoverMarker(
				t, ctx, db, scopeID, generationID,
			)
			queue := reducerqueue.NewReducerQueue(SQLDB{DB: db}, owner, time.Minute)
			queue.RetryDelay = time.Second
			queue.MaxAttempts = test.maxAttempts
			queue.JitterFraction = 0
			queue.Now = func() time.Time { return now }
			// Stamp the seeded row the way a real claim would (#7691): the
			// Fail fence matches last_attempt_at, a live claim_until, and
			// the claim epoch, so a hand-built intent is legitimately
			// rejected. The stamp advances the epoch 1 to 2.
			claimedAt, claimEpoch := stampContainerImageIdentityAckClaim(t, ctx, db, workItemID)
			intent := reducercontract.Intent{
				IntentID:     workItemID,
				Domain:       reducer.DomainContainerImageIdentity,
				AttemptCount: 1,
				ClaimEpoch:   claimEpoch,
				ClaimedAt:    &claimedAt,
			}
			if err := queue.Fail(ctx, intent, test.cause); err != nil {
				t.Fatalf("Fail() error = %v", err)
			}
			assertContainerImageIdentityFailureOutcome(
				t, ctx, db, workItemID, test.wantStatus,
				test.wantClass, 2, test.wantStatus,
			)
		})
	}

	t.Run("stale epoch rejects terminal mutation", func(t *testing.T) {
		const (
			scopeID      = "repository:5854-failure-stale"
			generationID = "generation:5854-failure-stale"
			workItemID   = "work-5854-failure-stale"
			owner        = "reducer-5854-failure-stale"
		)
		seedContainerImageIdentityAckScope(t, ctx, db, scopeID)
		seedContainerImageIdentityAckGeneration(t, ctx, db, scopeID, generationID)
		seedContainerImageIdentityAckWorkItem(
			t, ctx, db, workItemID, scopeID, generationID,
			owner, now.Add(time.Minute), now,
		)
		insertContainerImageIdentityCutoverMarker(t, ctx, db, scopeID, generationID)
		// Stamp first so the lease and attempt binding are live: the
		// rejection below must come from the stale epoch alone.
		staleClaimedAt, staleEpoch := stampContainerImageIdentityAckClaim(t, ctx, db, workItemID)
		if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET container_image_identity_claim_epoch = $2
WHERE work_item_id = $1
`, workItemID, staleEpoch+1); err != nil {
			t.Fatalf("advance stale failure epoch: %v", err)
		}
		queue := reducerqueue.NewReducerQueue(SQLDB{DB: db}, owner, time.Minute)
		queue.MaxAttempts = 1
		queue.Now = func() time.Time { return now }
		err := queue.Fail(
			ctx,
			reducercontract.Intent{
				IntentID:     workItemID,
				Domain:       reducer.DomainContainerImageIdentity,
				AttemptCount: 1,
				ClaimEpoch:   staleEpoch,
				ClaimedAt:    &staleClaimedAt,
			},
			errors.New("synthetic stale terminal failure"),
		)
		if !errors.Is(err, reducerqueue.ErrReducerClaimRejected) {
			t.Fatalf("stale Fail() error = %v, want claim rejection", err)
		}
		assertContainerImageIdentityFailureOutcome(
			t, ctx, db, workItemID, "running", "", staleEpoch+1, "running",
		)
	})
}

func assertContainerImageIdentityFailureOutcome(
	t *testing.T,
	ctx context.Context,
	db interface {
		QueryRowContext(context.Context, string, ...any) *sql.Row
	},
	workItemID string,
	wantStatus string,
	wantClass string,
	wantClaimEpoch int64,
	wantAuthorizedStatus string,
) {
	t.Helper()
	var (
		status           string
		failureClass     string
		claimEpoch       int64
		authorizedStatus string
	)
	if err := db.QueryRowContext(ctx, `
SELECT
    status,
    COALESCE(failure_class, ''),
    container_image_identity_claim_epoch,
    container_image_identity_v2_authorized_status
FROM fact_work_items
WHERE work_item_id = $1
`, workItemID).Scan(
		&status,
		&failureClass,
		&claimEpoch,
		&authorizedStatus,
	); err != nil {
		t.Fatalf("read failure outcome %s: %v", workItemID, err)
	}
	if status != wantStatus ||
		failureClass != wantClass ||
		claimEpoch != wantClaimEpoch ||
		authorizedStatus != wantAuthorizedStatus {
		t.Fatalf(
			"failure outcome %s = status %q class %q claim %d authorized %q, want %q/%q/%d/%q",
			workItemID,
			status,
			failureClass,
			claimEpoch,
			authorizedStatus,
			wantStatus,
			wantClass,
			wantClaimEpoch,
			wantAuthorizedStatus,
		)
	}
}

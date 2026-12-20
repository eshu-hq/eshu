-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11184: reset the replay baseline alongside the attempt count in the 093
-- cross-scope ACK trigger (converged by 365). When a succeeded ACK carries
-- replay debt, the trigger returns the row to pending for one rerun with
-- attempt_count back at 0; without this the replay_attempt_baseline keeps the
-- pre-reopen value, and ReducerQueue.Fail would subtract a stale baseline
-- from a zeroed count (clamped at 0, so the row would burn no budget yet
-- still read a dirty baseline). Pure function DDL: CREATE OR REPLACE FUNCTION
-- takes no lock on fact_work_items (#7961).
CREATE OR REPLACE FUNCTION enforce_cross_scope_required_replay()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
	IF NEW.status <> 'succeeded' THEN
		NEW.cross_scope_replay_required := FALSE;
		RETURN NEW;
	END IF;
    NEW.status := 'pending';
    NEW.attempt_count := 0;
    NEW.replay_attempt_baseline := 0;
    NEW.container_image_identity_v2_authorized_status := CASE
        WHEN NEW.container_image_identity_v2_required THEN 'pending'
        ELSE ''
    END;
    NEW.container_image_identity_v3_authorized_status := CASE
        WHEN NEW.container_image_identity_v3_required THEN 'pending'
        ELSE ''
    END;
    NEW.lease_owner := NULL;
    NEW.claim_until := NULL;
    NEW.visible_at := clock_timestamp();
    NEW.next_attempt_at := NULL;
    NEW.updated_at := clock_timestamp();
    NEW.reopened_at := NEW.updated_at;
    NEW.last_requeue_reason := 'cross_scope_replay';
    NEW.cross_scope_replay_required := FALSE;
    NEW.failure_class := NULL;
    NEW.failure_message := NULL;
    NEW.failure_details := NULL;
    RETURN NEW;
END;
$$;

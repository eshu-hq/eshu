-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11159: preserve the replay flag on flagged dead letters. The 093 trigger
-- (converged by 365, 541) fires on every claimed/running reducer row whose
-- flag is on when it moves to succeeded, retrying, dead_letter, or failed.
-- Its non-succeeded arm used to clear cross_scope_replay_required
-- unconditionally, which silently dropped the owed rerun when a flagged row
-- dead-lettered in an unsafe failure class (#11159 Option C keeps the flag
-- on that arm so a later force-replay still owes the full pass). The new
-- leading arm returns dead_letter rows untouched, so the UPDATE's own SET
-- list owns the flag there; every other arm stays byte-identical to 541
-- (including NEW.replay_attempt_baseline := 0). Pure function DDL:
-- CREATE OR REPLACE FUNCTION takes no lock on fact_work_items (#7961).
CREATE OR REPLACE FUNCTION enforce_cross_scope_required_replay()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
	IF NEW.status = 'dead_letter' THEN
		RETURN NEW;
	END IF;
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

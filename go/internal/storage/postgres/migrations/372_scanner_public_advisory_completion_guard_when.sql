-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #11800: scope the 260 public advisory completion guard with a WHEN clause.
-- The guard function is SECURITY INVOKER and its first IF returns NEW unread
-- when any of three column tests is TRUE: NEW.status<>'completed',
-- OLD.status='completed', or OLD.collector_kind<>'vulnerability_intelligence'.
-- Before this file the trigger fired on every status update, and a generic
-- plan of that IF keeps its scanner_advisory_public_registrations subquery,
-- so the executor checked SELECT on that protected table for a retire or any
-- other non-completion update. Whether a least-privilege writer then failed
-- with 42501 depended on the plan cache (after ANALYZE, or under
-- plan_cache_mode = force_generic_plan).
--
-- The WHEN clause is "(the three tests) IS NOT TRUE", the exact three-valued
-- complement: an update the function would return NEW for without reading
-- never enters it, and every update it acts on, including a NULL NEW.status
-- (BEFORE triggers run ahead of the NOT NULL check), still does. The function
-- body is not touched, so a vulnerability_intelligence completion is guarded
-- exactly as before.
--
-- Lock: CREATE OR REPLACE TRIGGER takes SHARE ROW EXCLUSIVE on
-- workflow_work_items for the catalog write only. It waits for open writers,
-- bounded by the migrator's lock_timeout and retry, and changes no data.
--
-- Re-apply: the local supervisor re-runs every file on start, so 260 restores
-- the unscoped trigger and this file scopes it again. Between the two the
-- guard fires more often, never less, so the statement is unconditional.
-- Shipped file 260 is never edited.
CREATE OR REPLACE TRIGGER scanner_public_advisory_completion_guard
BEFORE UPDATE OF status ON public.workflow_work_items
FOR EACH ROW
WHEN ((NEW.status <> 'completed'
       OR OLD.status = 'completed'
       OR OLD.collector_kind <> 'vulnerability_intelligence') IS NOT TRUE)
EXECUTE FUNCTION eshu_security.guard_public_advisory_completion_v1();

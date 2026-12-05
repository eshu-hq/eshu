-- 425_container_image_identity_scope_state_last_set_idx.sql:
-- partial btree on container_image_identity_scope_state(last_set_id, scope_id)
-- serving unreferenced container-image support-set GC anti-joins without seq
-- scans (issue #12152). Built CONCURRENTLY as the sole statement in this file.
CREATE INDEX CONCURRENTLY IF NOT EXISTS container_image_identity_scope_state_last_set_idx
    ON container_image_identity_scope_state (last_set_id, scope_id)
    WHERE last_set_id IS NOT NULL;

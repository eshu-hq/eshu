-- 423_relationship_reference_candidate_keys_unconditional_markers_idx.sql:
-- partial covering btree serving Query A's keyed unconditional-marker arm
-- over version-2 rows (issue #12019). Built CONCURRENTLY as the sole statement
-- in this file.
CREATE INDEX CONCURRENTLY IF NOT EXISTS relationship_reference_candidate_keys_unconditional_markers_idx
    ON relationship_reference_candidate_keys (scope_id, generation_id, fact_id)
    WHERE keys_version >= 2
      AND (
        um_kind_application
        OR um_artifact_argocd
        OR um_argocd_applications
        OR um_argocd_applicationsets
        OR um_flux_git_repositories
      );

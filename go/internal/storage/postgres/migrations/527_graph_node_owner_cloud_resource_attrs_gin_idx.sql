-- #12976: concurrent partial jsonb_path_ops GIN index over allowlisted
-- non-secret cloud resource attributes persisted onto
-- graph_node_owner.winning_row->'attributes'. Serves structured attributes
-- containment predicates (owner.winning_row->'attributes' @> $1::jsonb) across
-- list_cloud_resources and count_cloud_resources without blocking writers.
CREATE INDEX CONCURRENTLY IF NOT EXISTS graph_node_owner_cloud_resource_attrs_gin_idx
    ON graph_node_owner USING gin ((winning_row->'attributes') jsonb_path_ops)
    WHERE winning_row->>'resource_type' IS NOT NULL
      AND winning_row ? 'attributes';

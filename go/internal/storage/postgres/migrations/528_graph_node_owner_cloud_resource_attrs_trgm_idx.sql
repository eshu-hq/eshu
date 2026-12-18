-- #12976: concurrent partial pg_trgm GIN index over lowercased allowlisted
-- cloud resource attributes JSON text on graph_node_owner.winning_row.
-- Serves attribute_prefix filters and q substring matches over allowlisted
-- attributes without falling back to a sequential scan.
CREATE INDEX CONCURRENTLY IF NOT EXISTS graph_node_owner_cloud_resource_attrs_trgm_idx
    ON graph_node_owner USING gin (lower(winning_row->>'attributes') gin_trgm_ops)
    WHERE winning_row->>'resource_type' IS NOT NULL
      AND winning_row ? 'attributes';

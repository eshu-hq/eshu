CREATE TABLE ingestion_scopes (
  scope_id text PRIMARY KEY,
  scope_kind text,
  active_generation_id text,
  payload jsonb
);
CREATE TABLE scope_generations (
  generation_id text PRIMARY KEY,
  status text
);
CREATE FUNCTION fact_domain_family(kind text) RETURNS text
LANGUAGE sql IMMUTABLE STRICT AS $$
  SELECT CASE kind
    WHEN 'documentation_section' THEN 'documentation'
    ELSE 'other'
  END;
$$;
CREATE TABLE fact_records (
  fact_id text NOT NULL,
  scope_id text,
  generation_id text,
  fact_kind text,
  domain_family text NOT NULL,
  stable_fact_key text,
  schema_version text,
  collector_kind text,
  fencing_token bigint,
  source_confidence text,
  source_system text,
  source_fact_key text,
  observed_at timestamptz,
  ingested_at timestamptz,
  is_tombstone boolean,
  payload jsonb,
  PRIMARY KEY (domain_family, fact_id)
) PARTITION BY LIST (domain_family);
CREATE TABLE fact_records_documentation PARTITION OF fact_records
  FOR VALUES IN ('documentation');
INSERT INTO scope_generations VALUES ('generation-one', 'active');
INSERT INTO ingestion_scopes VALUES (
  'scope-one', 'repository', 'generation-one', '{"name":"orders-api"}'
);

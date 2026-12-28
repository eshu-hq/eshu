-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- Side table indexing active CrossplaneComposition target keys
-- (composite_group, composite_kind) per scope so the cross-scope XRD redrive
-- sweep discovers Composition scopes when their target XRD lands, moves,
-- changes UID, or becomes ambiguous in another scope.
--
-- Pure DDL only: zero DML, zero triggers, zero fact_records locks.
CREATE TABLE IF NOT EXISTS crossplane_composition_targets (
    scope_id          TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    generation_id     TEXT NOT NULL,
    composite_group   TEXT NOT NULL,
    composite_kind    TEXT NOT NULL,
    confirmed_xrd_uid TEXT NOT NULL DEFAULT '',
    updated_at        TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (composite_group, composite_kind, scope_id)
);

CREATE INDEX IF NOT EXISTS crossplane_composition_targets_scope_idx
    ON crossplane_composition_targets (scope_id, generation_id);

-- SPDX-License-Identifier: MIT
-- Copyright (c) 2025-2026 eshu-hq

-- #12160: partial btree backing the subject_digest hidden-by-grant completeness
-- probe on supply_chain_impact_finding_supports so digest-keyed Kubernetes
-- namespace environment map rows check ungranted active static findings on
-- shared digests without a sequential or covering-index scan. Keep this the
-- sole statement in the file so CONCURRENTLY runs outside a transaction block.
CREATE INDEX CONCURRENTLY IF NOT EXISTS supply_chain_impact_finding_supports_subject_digest_idx
    ON supply_chain_impact_finding_supports (subject_digest)
    WHERE subject_digest <> '';

#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Pre-step hosted-service tuning for scheduled PostgreSQL proofs."""

# #13159: the scheduled-freshness-scale leg hit the 45m job timeout under a
# hosted-runner WAL checkpoint / autovacuum stall. Tune the service Postgres
# before the TestRetentionTimingP8 template build: stretch checkpoints apart,
# let them complete lazily, and stop autovacuum from competing with the
# ~10.7 GB fixture load. max_wal_size stays at 4GB (not 8GB) to protect
# runner disk headroom. fsync, synchronous_commit, and full_page_writes keep
# their default on so the pg_stat_wal / FPI / wall-time evidence stays honest.
# checkpoint_timeout reads back as 30min: SHOW formats 1800s that way on the
# pinned ci-postgres-alpine image (verified against the exact digest).
FRESHNESS_LINKS_SCALE_TUNING = (
    "          docker exec \"${{ job.services.postgres.id }}\" psql -v ON_ERROR_STOP=1 "
    "-U eshu -d postgres -c \"ALTER SYSTEM SET max_wal_size = '4GB';\"",
    "          docker exec \"${{ job.services.postgres.id }}\" psql -v ON_ERROR_STOP=1 "
    "-U eshu -d postgres -c \"ALTER SYSTEM SET min_wal_size = '1GB';\"",
    "          docker exec \"${{ job.services.postgres.id }}\" psql -v ON_ERROR_STOP=1 "
    "-U eshu -d postgres -c \"ALTER SYSTEM SET checkpoint_timeout = '1800s';\"",
    "          docker exec \"${{ job.services.postgres.id }}\" psql -v ON_ERROR_STOP=1 "
    "-U eshu -d postgres -c \"ALTER SYSTEM SET checkpoint_completion_target = '0.9';\"",
    "          docker exec \"${{ job.services.postgres.id }}\" psql -v ON_ERROR_STOP=1 "
    "-U eshu -d postgres -c \"ALTER SYSTEM SET autovacuum = 'off';\"",
    "          docker exec \"${{ job.services.postgres.id }}\" psql -v ON_ERROR_STOP=1 "
    "-U eshu -d postgres -c 'SELECT pg_reload_conf();'",
    "          test \"$(docker exec \"${{ job.services.postgres.id }}\" psql -v ON_ERROR_STOP=1 "
    "-At -U eshu -d postgres -c 'SHOW max_wal_size')\" = '4GB'",
    "          test \"$(docker exec \"${{ job.services.postgres.id }}\" psql -v ON_ERROR_STOP=1 "
    "-At -U eshu -d postgres -c 'SHOW min_wal_size')\" = '1GB'",
    "          test \"$(docker exec \"${{ job.services.postgres.id }}\" psql -v ON_ERROR_STOP=1 "
    "-At -U eshu -d postgres -c 'SHOW checkpoint_timeout')\" = '30min'",
    "          test \"$(docker exec \"${{ job.services.postgres.id }}\" psql -v ON_ERROR_STOP=1 "
    "-At -U eshu -d postgres -c 'SHOW checkpoint_completion_target')\" = '0.9'",
    "          test \"$(docker exec \"${{ job.services.postgres.id }}\" psql -v ON_ERROR_STOP=1 "
    "-At -U eshu -d postgres -c 'SHOW autovacuum')\" = 'off'",
)

# Commands a group's proof step runs before its go test. #12583 (RE:12583-arb4):
# the aws_cloud scaled-latency proof asks for a 2 MiB client receive buffer and
# fails under -race when the kernel caps it.
GROUP_PREAMBLES = {
    "aws_cloud": ("          sudo sysctl -w net.core.rmem_max=4194304",),
    "freshness_links_scale": FRESHNESS_LINKS_SCALE_TUNING,
}

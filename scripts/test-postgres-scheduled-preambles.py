#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Focused contract checks for scripts/lib/postgres_scheduled_preambles.py."""

from __future__ import annotations

import pathlib
import sys
import unittest

ROOT = pathlib.Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "scripts" / "lib"))

import postgres_scheduled_preambles as PREAMBLES  # noqa: E402


EXPECTED_FRESHNESS_SCALE_GUCS = (
    ("max_wal_size", "4GB", "4GB"),
    ("min_wal_size", "1GB", "1GB"),
    ("checkpoint_timeout", "1800s", "30min"),
    ("checkpoint_completion_target", "0.9", "0.9"),
    ("autovacuum", "off", "off"),
)

FORBIDDEN_DURABILITY_GUCS = (
    "fsync",
    "synchronous_commit",
    "full_page_writes",
)


class PostgresScheduledPreamblesTests(unittest.TestCase):
    """Pin Arbiter Decision 3 (#13159) tuning independently of production."""

    def test_freshness_scale_tuning_pins_exact_gucs_and_show_checks(self) -> None:
        lines = PREAMBLES.FRESHNESS_LINKS_SCALE_TUNING
        self.assertIs(
            PREAMBLES.GROUP_PREAMBLES["freshness_links_scale"],
            lines,
        )
        self.assertEqual(len(lines), 11)
        joined = "\n".join(lines)
        reload_cmd = "SELECT pg_reload_conf();"
        self.assertIn(reload_cmd, joined)
        reload_idx = next(i for i, line in enumerate(lines) if reload_cmd in line)
        for name, set_val, show_val in EXPECTED_FRESHNESS_SCALE_GUCS:
            set_frag = f"ALTER SYSTEM SET {name} = '{set_val}';"
            show_frag = f"SHOW {name}')\" = '{show_val}'"
            set_matches = [i for i, line in enumerate(lines) if set_frag in line]
            show_matches = [i for i, line in enumerate(lines) if show_frag in line]
            self.assertEqual(len(set_matches), 1, f"missing or duplicate {set_frag}")
            self.assertEqual(len(show_matches), 1, f"missing or duplicate {show_frag}")
            self.assertLess(set_matches[0], reload_idx)
            self.assertGreater(show_matches[0], reload_idx)

    def test_freshness_scale_tuning_keeps_durability_flags_untouched(self) -> None:
        joined = "\n".join(PREAMBLES.FRESHNESS_LINKS_SCALE_TUNING)
        for forbidden in FORBIDDEN_DURABILITY_GUCS:
            self.assertNotIn(forbidden, joined)
        self.assertNotIn("'8GB'", joined)

    def test_aws_cloud_preamble_is_preserved(self) -> None:
        self.assertEqual(
            PREAMBLES.GROUP_PREAMBLES["aws_cloud"],
            ("          sudo sysctl -w net.core.rmem_max=4194304",),
        )


if __name__ == "__main__":
    unittest.main()

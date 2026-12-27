#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Focused unit checks for scripts/lib/replay_tier_routes.py."""

from __future__ import annotations

from pathlib import Path
import re
import sys
import unittest

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "scripts/lib"))

import replay_tier_routes as ROUTES  # noqa: E402

GOLDEN_WORKFLOW = ".github/workflows/golden-corpus-gate.yml"


class ReplayTierRoutesTests(unittest.TestCase):
    """Pin B-7 golden-corpus workflow routing in replay_tier_routes."""

    def test_golden_corpus_workflow_is_routed_and_selected(self) -> None:
        self.assertIn(GOLDEN_WORKFLOW, ROUTES.ROUTED_PATHS)
        self.assertIsNotNone(re.compile(ROUTES.PREPR_SELECTOR).match(GOLDEN_WORKFLOW))
        live_sel = ROUTES._prepr_selector((ROOT / "scripts/dev/pre-pr.sh").read_text())
        self.assertIsNotNone(live_sel.match(GOLDEN_WORKFLOW))
        self.assertNotIn("storage/nornicdb", ROUTES.PREPR_SELECTOR)


if __name__ == "__main__":
    unittest.main()

# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Unit tests for agents_audit.exceptions path handling.

Run by scripts/tests/test-audit-agents-invariants.py (move_cases) so the
registered suite stays the single entry point.
"""

from __future__ import annotations

import unittest

from agents_audit import exceptions


class SamePackageDirTest(unittest.TestCase):
    """_same_package_dir accepts exactly the go/ -> go/tools/ move."""

    def test_equal_dirs(self) -> None:
        self.assertTrue(exceptions._same_package_dir("go/cmd/ifa", "go/cmd/ifa"))

    def test_pre_move_evidence(self) -> None:
        self.assertTrue(exceptions._same_package_dir("go/cmd/ifa", "go/tools/cmd/ifa"))

    def test_post_move_evidence(self) -> None:
        self.assertTrue(exceptions._same_package_dir("go/tools/cmd/ifa", "go/cmd/ifa"))

    def test_unrelated_directory_rejected(self) -> None:
        self.assertFalse(exceptions._same_package_dir("go/cmd/other", "go/tools/cmd/ifa"))

    def test_suffix_lookalike_rejected(self) -> None:
        self.assertFalse(exceptions._same_package_dir("go/tools/cmd/ifa", "go/tools/cmd/ifaa"))


if __name__ == "__main__":
    unittest.main()

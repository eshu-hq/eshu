#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Focused tests for scripts/lib/postgres_scheduled_contract_paths.py."""

import pathlib
import sys
import unittest

REPO_ROOT = pathlib.Path(__file__).resolve().parents[2]
sys.path.insert(0, str(REPO_ROOT / "scripts" / "lib"))

import postgres_scheduled_contract as contract  # noqa: E402
import postgres_scheduled_contract_paths as contract_paths  # noqa: E402


class PostgresScheduledContractPathsTest(unittest.TestCase):
    def test_pr_paths_reexported_from_contract_module(self) -> None:
        self.assertIs(contract.PR_PATHS, contract_paths.PR_PATHS)

    def test_pr_paths_includes_both_contract_modules(self) -> None:
        self.assertIn("scripts/lib/postgres_scheduled_contract.py", contract_paths.PR_PATHS)
        self.assertIn("scripts/lib/postgres_scheduled_contract_paths.py", contract_paths.PR_PATHS)

    def test_pr_paths_contains_only_nonempty_repo_relative_entries(self) -> None:
        self.assertGreater(len(contract_paths.PR_PATHS), 0)
        for entry in contract_paths.PR_PATHS:
            self.assertIsInstance(entry, str)
            self.assertTrue(entry.strip() == entry and entry != "", f"invalid path entry: {entry!r}")
            self.assertFalse(entry.startswith("/"), f"path must be repo-relative: {entry!r}")

    def test_pr_paths_tracks_relocated_liveness_and_recovery_package_trees(self) -> None:
        for expected in (
            "go/internal/storage/postgres/liveness/*.go",
            "go/internal/storage/postgres/recovery/*.go",
        ):
            self.assertIn(expected, contract_paths.PR_PATHS)

    def test_pr_paths_tracks_relocated_ingestion_package_tree(self) -> None:
        for expected in (
            "go/internal/storage/postgres/ingestion/*.go",
            "go/internal/storage/postgres/ingestion/activation/*.go",
            "go/internal/storage/postgres/ingestion/advisory/*.go",
            "go/internal/storage/postgres/ingestion/reopen/*.go",
        ):
            self.assertIn(expected, contract_paths.PR_PATHS)

    def test_pr_paths_tracks_relocated_relationship_package_tree(self) -> None:
        for expected in (
            "go/internal/storage/postgres/relationship/backstop_lease_spy_test.go",
            "go/internal/storage/postgres/relationship/backstop_store.go",
            "go/internal/storage/postgres/relationship/completion_wake.go",
        ):
            self.assertIn(expected, contract_paths.PR_PATHS)
        self.assertFalse(
            any(
                entry.startswith("go/internal/storage/postgres/relationship_")
                and not entry.startswith("go/internal/storage/postgres/relationship_family_")
                for entry in contract_paths.PR_PATHS
            )
        )


if __name__ == "__main__":
    unittest.main()

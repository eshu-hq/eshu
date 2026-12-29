#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Companion contract test for scripts/lib/ifa_family_registry/rows/*.sh."""

from pathlib import Path
import re
import unittest


ROWS_DIR = Path(__file__).resolve().parent
REPO_ROOT = ROWS_DIR.parents[3]
SECRETS_IAM_WIRING = "go/internal/app/reducer/handlers/secrets_iam_graph_wiring.go"
RETIRED_SECRETS_IAM_WIRING = "go/cmd/reducer/secrets_iam_graph_wiring.go"
IFA_FAULT_WIRING = "go/internal/app/reducer/ifa/fault_wiring.go"
SECRETS_IAM_ROWS = (
    "21_authenticates_vault_role.sh",
    "22_uses_vault_policy.sh",
    "23_grants_secret_read.sh",
    "31_assumes_iam_role.sh",
    "33_uses_service_account.sh",
)
HANDLER_FILE_RE = re.compile(r'^IFA_FAMILY_HANDLER_GO_FILE\[[^\]]+\]="([^"]+)"$', re.MULTILINE)


class IfaFamilyRegistryRowsWiringRefsTest(unittest.TestCase):
    """Verify row wiring references point at live go/internal/app/reducer paths."""

    def test_reducer_wiring_targets_exist(self) -> None:
        self.assertTrue((REPO_ROOT / SECRETS_IAM_WIRING).is_file())
        self.assertTrue((REPO_ROOT / IFA_FAULT_WIRING).is_file())

    def test_secrets_iam_rows_reference_moved_wiring_path(self) -> None:
        for name in SECRETS_IAM_ROWS:
            text = (ROWS_DIR / name).read_text(encoding="utf-8")
            with self.subTest(row=name):
                self.assertIn(SECRETS_IAM_WIRING, text)
                self.assertNotIn(RETIRED_SECRETS_IAM_WIRING, text)

    def test_declared_handler_go_files_exist(self) -> None:
        row_files = sorted(ROWS_DIR.glob("*.sh"))
        self.assertGreater(len(row_files), 0)
        for row_file in row_files:
            text = row_file.read_text(encoding="utf-8")
            for rel_path in HANDLER_FILE_RE.findall(text):
                with self.subTest(row=row_file.name, handler=rel_path):
                    self.assertTrue(
                        (REPO_ROOT / rel_path).is_file(),
                        f"{row_file.name} references missing handler file {rel_path}",
                    )


if __name__ == "__main__":
    unittest.main()

#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Focused contract test for Python modules and scripts whose embedded script
# paths moved into verb subdirectories under scripts/.
from __future__ import annotations

import pathlib
import subprocess
import sys
import tempfile
import unittest

REPO_ROOT = pathlib.Path(__file__).resolve().parents[2]
LIB_DIR = REPO_ROOT / "scripts" / "lib"
sys.path.insert(0, str(LIB_DIR))

import ci_image_compose_signature  # noqa: E402
import live_postgres_readiness_balance_cases  # noqa: E402
import live_postgres_readiness_row_clock_cases  # noqa: E402
import live_postgres_readiness_weights_refresh  # noqa: E402
import tla_trace_convert  # noqa: E402


class ScriptsVerbsPythonPathContractTest(unittest.TestCase):
    def test_ci_image_compose_signature_hashes_common_helper(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = pathlib.Path(tmp)
            common = root / "scripts" / "lib" / "common"
            common.mkdir(parents=True)
            (common / "ci-image-compose.sh").write_text("# v1\n", encoding="utf-8")
            (root / "scripts" / "lib" / "ci_image_compose.py").write_text("", encoding="utf-8")
            (root / "scripts" / "lib" / "ci_image_compose_signature.py").write_text("", encoding="utf-8")
            sig_a = ci_image_compose_signature.signature(root, root, ())
            (common / "ci-image-compose.sh").write_text("# v2\n", encoding="utf-8")
            sig_b = ci_image_compose_signature.signature(root, root, ())
            self.assertNotEqual(sig_a, sig_b)

    def test_readiness_cases_reference_relocated_runner(self) -> None:
        self.assertEqual(
            live_postgres_readiness_balance_cases.RefreshTest.RUN_STEP,
            "bash scripts/run/live-postgres-readiness-tests.sh",
        )
        self.assertEqual(
            live_postgres_readiness_row_clock_cases.RUNNER.resolve(),
            (REPO_ROOT / "scripts" / "run" / "live-postgres-readiness-tests.sh").resolve(),
        )
        self.assertTrue(live_postgres_readiness_row_clock_cases.RUNNER.is_file())
        self.assertIn(
            "scripts/run/live-postgres-readiness-tests.sh",
            live_postgres_readiness_weights_refresh.__doc__ or "",
        )

    def test_tla_trace_convert_imports_and_exposes_converter(self) -> None:
        self.assertTrue(callable(getattr(tla_trace_convert, "parse_tlc_states", None)) or hasattr(tla_trace_convert, "main"))

    def test_role_shim_bindings_usage_fails_closed(self) -> None:
        completed = subprocess.run(
            [sys.executable, str(REPO_ROOT / "scripts" / "verify" / "role-shim-bindings.py")],
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertNotEqual(completed.returncode, 0)
        self.assertIn("usage:", completed.stderr + completed.stdout)


if __name__ == "__main__":
    unittest.main()

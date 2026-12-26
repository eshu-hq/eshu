#!/usr/bin/env python3
"""Focused unit tests for scripts/lib/nornic_cli_activation_guard.py."""

import importlib.util
from pathlib import Path
import tempfile
import unittest


ROOT = Path(__file__).resolve().parent.parent
LIB = ROOT / "scripts" / "lib"
GUARD_PATH = LIB / "nornic_cli_activation_guard.py"
EVENTS_PATH = LIB / "nornic_conformance_events.py"

SPEC = importlib.util.spec_from_file_location("nornic_cli_activation_guard", GUARD_PATH)
assert SPEC and SPEC.loader
GUARD = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(GUARD)


class NornicCLIActivationGuardTest(unittest.TestCase):
    """Verify the Nornic CLI guard binds the neo4j-default runner prefix."""

    def test_current_conformance_events_source_passes_guard(self) -> None:
        GUARD.verify_nornic_cli_activation(EVENTS_PATH)

    def test_tampered_runner_prefix_is_rejected(self) -> None:
        source = EVENTS_PATH.read_text(encoding="utf-8")
        tampered = source.replace(
            'GRAPH_BACKEND="${ESHU_GRAPH_BACKEND:-neo4j}"',
            'GRAPH_BACKEND="${ESHU_GRAPH_BACKEND:-nornicdb}"',
            1,
        )
        self.assertNotEqual(source, tampered)
        with tempfile.TemporaryDirectory() as directory:
            candidate = Path(directory) / EVENTS_PATH.name
            candidate.write_text(tampered, encoding="utf-8")
            with self.assertRaises(ValueError):
                GUARD.verify_nornic_cli_activation(candidate)


if __name__ == "__main__":
    unittest.main()

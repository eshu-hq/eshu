#!/usr/bin/env python3
"""Exercise the live-test manifest boundary with independent small fixtures."""

import pathlib
import sys
import tempfile
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[2] / "lib"))

from live_tests_registry import load_ledger_text, load_non_dsn_proofs  # noqa: E402


HEADER = """version: live-tests/v1
updated_at: 2026-10-10
issue: 6784
parent_issue: 6788
owners:
  - graph
legacy_scheduled_exemptions:
  baseline_main: 0000000000000000000000000000000000000000
  steward: fixture-owner
  tracking_issue: 7533
  count: 0
  sha256: e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855
purpose: fixture
design: fixture
"""
ROW = """  - file: go/one_live_test.go
    tag: ~
    class: postgres_ci
    reason: owned fixture
    runner: live-postgres-readiness
"""
PROOFS = """non_dsn_proofs:
  # Comments and blank lines may separate entries.
  - file: go/a/one_proof_test.go
    reason: hermetic fixture

  - file: go/b/two_proof_test.go
    reason:
"""


class LiveTestsRegistryTest(unittest.TestCase):
    """Check flat compatibility and strict, ordered fragment enrollment."""

    def setUp(self) -> None:
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.root = pathlib.Path(self.temporary.name)
        (self.root / "ci" / "live-tests.d").mkdir(parents=True)
        self.manifest = self.root / "live-tests.v1.yaml"

    def write(self, manifest: str, fragment: str = "tests:\n" + ROW) -> None:
        """Write a root manifest and one declared local fragment."""
        self.manifest.write_text(HEADER + manifest, encoding="utf-8")
        (self.root / "ci" / "live-tests.d" / "one.yaml").write_text(
            fragment, encoding="utf-8"
        )

    def test_flat_compatibility_and_fragment_order(self) -> None:
        second = ROW.replace("one_live_test.go", "two_live_test.go")
        self.write("tests:\n" + ROW + second)
        expected = load_ledger_text(self.manifest)
        self.write(
            "fragments:\n  - ci/live-tests.d/one.yaml\n"
            "  - ci/live-tests.d/two.yaml\n"
        )
        (self.root / "ci" / "live-tests.d" / "two.yaml").write_text(
            "tests:\n" + second, encoding="utf-8"
        )
        self.assertEqual(load_ledger_text(self.manifest), expected)

    def test_bad_fragment_declarations_fail(self) -> None:
        seeds = {
            "missing declaration": "",
            "empty list": "fragments:\n",
            "duplicate": "fragments:\n  - ci/live-tests.d/one.yaml\n"
            "  - ci/live-tests.d/one.yaml\n",
            "missing file": "fragments:\n  - ci/live-tests.d/missing.yaml\n",
            "absolute": "fragments:\n  - /tmp/escape.yaml\n",
            "traversal": "fragments:\n  - ../escape.yaml\n",
            "mixed": "fragments:\n  - ci/live-tests.d/one.yaml\n"
            + "tests:\n"
            + ROW,
        }
        for name, body in seeds.items():
            with self.subTest(name=name):
                self.write(body)
                with self.assertRaises(ValueError):
                    load_ledger_text(self.manifest)

    def test_malformed_fragments_and_duplicate_rows_fail(self) -> None:
        self.write("fragments:\n  - ci/live-tests.d/one.yaml\n")
        bad_fragments = {
            "unknown row field": "tests:\n" + ROW + "    unknown: true\n",
            "duplicate field": "tests:\n" + ROW + "    class: ci\n",
            "duplicate row": "tests:\n" + ROW + ROW,
            "unknown shard key": "entries:\n" + ROW,
            "malformed shard": "tests:\n  - file go/one_live_test.go\n",
        }
        for name, fragment in bad_fragments.items():
            with self.subTest(name=name):
                self.write("fragments:\n  - ci/live-tests.d/one.yaml\n", fragment)
                with self.assertRaises(ValueError):
                    load_ledger_text(self.manifest)

    def test_root_unknown_duplicate_key_and_symlink_escape_fail(self) -> None:
        self.write("fragments:\n  - ci/live-tests.d/one.yaml\n")
        for name, header in {
            "unknown": HEADER + "unknown: value\n",
            "duplicate": HEADER + "issue: 9999\n",
            "version": HEADER.replace("live-tests/v1", "live-tests/v2"),
        }.items():
            with self.subTest(name=name):
                self.manifest.write_text(
                    header + "fragments:\n  - ci/live-tests.d/one.yaml\n",
                    encoding="utf-8",
                )
                with self.assertRaises(ValueError):
                    load_ledger_text(self.manifest)
        external = tempfile.TemporaryDirectory()
        self.addCleanup(external.cleanup)
        outside = pathlib.Path(external.name) / "outside.yaml"
        outside.write_text("tests:\n" + ROW, encoding="utf-8")
        (self.root / "ci" / "live-tests.d" / "one.yaml").unlink()
        (self.root / "ci" / "live-tests.d" / "one.yaml").symlink_to(outside)
        self.manifest.write_text(
            HEADER + "fragments:\n  - ci/live-tests.d/one.yaml\n",
            encoding="utf-8",
        )
        with self.assertRaises(ValueError):
            load_ledger_text(self.manifest)

    def test_non_dsn_proofs_block_flattens_and_parses(self) -> None:
        """The optional block survives flattening and yields ordered entries (#12585)."""
        self.write(PROOFS + "fragments:\n  - ci/live-tests.d/one.yaml\n")
        text = load_ledger_text(self.manifest)
        self.assertIn(PROOFS, text)
        self.assertEqual(load_non_dsn_proofs(text), [
            ("go/a/one_proof_test.go", "hermetic fixture"),
            ("go/b/two_proof_test.go", ""),
        ])
        self.write("fragments:\n  - ci/live-tests.d/one.yaml\n")
        self.assertEqual(load_non_dsn_proofs(load_ledger_text(self.manifest)), [])

    def test_malformed_non_dsn_proofs_fail(self) -> None:
        """Only file-then-reason entries, as a block before the rows, load."""
        entry = "  - file: go/a/one_proof_test.go\n    reason: fixture\n"
        seeds = {
            "inline value": "non_dsn_proofs: []\n",
            "reason first": "non_dsn_proofs:\n    reason: fixture\n",
            "missing reason": "non_dsn_proofs:\n  - file: go/a/one_proof_test.go\n",
            "unknown field": "non_dsn_proofs:\n" + entry + "    tag: ~\n",
            "row fields": "non_dsn_proofs:\n" + ROW,
            "duplicate block": "non_dsn_proofs:\n" + entry + "non_dsn_proofs:\n" + entry,
        }
        for name, block in seeds.items():
            with self.subTest(name=name):
                self.write(block + "fragments:\n  - ci/live-tests.d/one.yaml\n")
                with self.assertRaises(ValueError):
                    load_ledger_text(self.manifest)
        self.write("fragments:\n  - ci/live-tests.d/one.yaml\n" + "non_dsn_proofs:\n" + entry)
        with self.assertRaises(ValueError):
            load_ledger_text(self.manifest)


if __name__ == "__main__":
    unittest.main()

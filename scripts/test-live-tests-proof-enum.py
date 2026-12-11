#!/usr/bin/env python3
"""Mirror the *_proof_test.go enumeration through the real ledger verifier.

Arbiter ruling RE:12585-arb-design (#12585): every tracked *_proof_test.go is
in exactly one of a ledger row or a non_dsn_proofs entry. Each RED case edits a
copy of the flattened real ledger, sometimes beside a proof file planted under
go/, runs scripts/verify-live-tests-ledger.sh, and needs a non-zero exit with
its own message. GREEN checks the real tree's partition. Credential-free,
Docker-free, network-free; run by scripts/test-verify-live-tests-ledger.sh.
"""

import os
import pathlib
import re
import shutil
import subprocess
import sys
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[1]
SCRIPT = ROOT / "scripts" / "verify-live-tests-ledger.sh"
sys.path.insert(0, str(ROOT / "scripts" / "lib"))

from live_tests_proof_enum import LS_FILES_ARGS, is_proof_path  # noqa: E402
from live_tests_registry import load_ledger_text, load_non_dsn_proofs  # noqa: E402

HERMETIC = 'package enum\n\nimport "testing"\n\nfunc TestEnumHermetic(t *testing.T) {}\n'
GATED = (
    'package enum\n\nimport (\n\t"os"\n\t"testing"\n)\n\n'
    "func TestEnumGated(t *testing.T) {\n"
    '\tif os.Getenv("ESHU_ENUM_PROOF_DSN") == "" {\n'
    '\t\tt.Skip("no database configured")\n\t}\n}\n'
)
ROW = re.compile(r"^  - file: (\S+)\n    tag: .*\n    class: (\S+)$", re.M)


def entry(path: str, reason: str = "planted hermetic fixture") -> str:
    """Return one non_dsn_proofs entry."""
    return f"  - file: {path}\n    reason: {reason}\n"


def row(path: str, cls: str = "postgres_ci") -> str:
    """Return one ledger row that passes every check except the one under test."""
    runner = "    runner: live-postgres-readiness\n" if cls == "postgres_ci" else ""
    return f"  - file: {path}\n    tag: ~\n    class: {cls}\n    reason: planted fixture row\n{runner}"


class ProofEnumerationTest(unittest.TestCase):
    """RED cases i-xii and the GREEN real-tree partition."""

    @classmethod
    def setUpClass(cls) -> None:
        cls.text = load_ledger_text(ROOT / "specs" / "live-tests.v1.yaml")
        cls.entries = load_non_dsn_proofs(cls.text)
        cls.first = cls.entries[0][0]

    def setUp(self) -> None:
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.scratch = pathlib.Path(scratch.name)
        plant = pathlib.Path(tempfile.mkdtemp(prefix="ledger-enum-", dir=ROOT / "go"))
        self.addCleanup(shutil.rmtree, plant, True)
        self.plant_dir = plant
        self.rel = plant.relative_to(ROOT).as_posix()

    def plant(self, name: str, body: str = HERMETIC) -> str:
        """Write a Go file into the planted directory and return its path."""
        (self.plant_dir / name).write_text(body, encoding="utf-8")
        return f"{self.rel}/{name}"

    def declare(self, text: str, block: str) -> str:
        """Insert entries at the top of the non_dsn_proofs block."""
        head = "\nnon_dsn_proofs:\n"
        self.assertEqual(text.count(head), 1)
        return text.replace(head, head + block, 1)

    def undeclare(self, text: str, path: str) -> str:
        """Remove the entry naming path."""
        found = re.findall(rf"(?m)^  - file: {re.escape(path)}\n    reason:.*\n", text)
        self.assertEqual(len(found), 1)
        return text.replace(found[0], "", 1)

    def verify(self, text: str) -> tuple[int, str]:
        """Run the real verifier on a ledger text against the real tree."""
        ledger = self.scratch / "ledger.yaml"
        ledger.write_text(text, encoding="utf-8")
        env = dict(os.environ, REPO_ROOT=str(ROOT), LEDGER_PATH=str(ledger))
        done = subprocess.run(["bash", str(SCRIPT)], env=env, capture_output=True, text=True, check=False)
        return done.returncode, done.stdout + done.stderr

    def assert_red(self, text: str, message: str) -> None:
        """The verifier must fail with message."""
        code, output = self.verify(text)
        self.assertNotEqual(code, 0, output)
        self.assertIn(message, output)

    def test_i_unclassified_proof_fails(self) -> None:
        self.assert_red(self.undeclare(self.text, self.first), "1 unclassified proof test(s)")

    def test_ii_row_and_entry_both_fail(self) -> None:
        path = self.plant("enum_both_proof_test.go")
        text = self.declare(self.text, entry(path)) + row(path)
        self.assert_red(text, f"proof test has both a ledger row and a non_dsn_proofs entry: {path}")

    def test_iii_entry_naming_missing_file_fails(self) -> None:
        path = f"{self.rel}/gone_proof_test.go"
        self.assert_red(self.declare(self.text, entry(path)), f"non_dsn_proofs entry names missing file: {path}")

    def test_iv_blank_reason_fails(self) -> None:
        text = self.undeclare(self.text, self.first)
        self.assert_red(self.declare(text, f"  - file: {self.first}\n    reason:\n"),
                        f"blank non_dsn_proofs reason for {self.first}")

    def test_iv_quoted_empty_reason_fails(self) -> None:
        text = self.undeclare(self.text, self.first)
        for quoted in ('""', "''", '"  "'):
            with self.subTest(reason=quoted):
                self.assert_red(self.declare(text, entry(self.first, quoted)),
                                f"blank non_dsn_proofs reason for {self.first}")

    def test_iv_unquoted_hash_in_reason_fails(self) -> None:
        text = self.undeclare(self.text, self.first)
        self.assert_red(self.declare(text, entry(self.first, "hermetic # note")),
                        f"unquoted '#' in non_dsn_proofs reason for {self.first}")

    def test_iii_entry_naming_ignored_file_fails(self) -> None:
        # go/_g* is gitignored, so the verifier never lists this file even
        # though it exists on disk; an entry for it must not pass.
        ignored = pathlib.Path(tempfile.mkdtemp(prefix="_genum-", dir=ROOT / "go"))
        self.addCleanup(shutil.rmtree, ignored, True)
        (ignored / "enum_ignored_proof_test.go").write_text(HERMETIC, encoding="utf-8")
        path = f"{ignored.relative_to(ROOT).as_posix()}/enum_ignored_proof_test.go"
        ignored_check = subprocess.run(["git", "-C", str(ROOT), "check-ignore", "-q", path], check=False)
        self.assertEqual(ignored_check.returncode, 0, f"fixture must be gitignored: {path}")
        self.assert_red(self.declare(self.text, entry(path)), f"non_dsn_proofs entry names missing file: {path}")

    def test_v_entry_without_proof_suffix_fails(self) -> None:
        path = self.plant("enum_helper_test.go")
        self.assert_red(self.declare(self.text, entry(path)),
                        f"non_dsn_proofs entry is not a *_proof_test.go file: {path}")

    def test_vi_duplicate_entry_fails(self) -> None:
        reason = dict(self.entries)[self.first]
        self.assert_red(self.declare(self.text, entry(self.first, reason)),
                        f"duplicate non_dsn_proofs entry: {self.first}")

    def test_vii_retired_row_naming_proof_fails(self) -> None:
        path = self.plant("enum_retired_proof_test.go")
        self.assert_red(self.text + row(path, "retired"),
                        f"retired row names a *_proof_test.go file; a hermetic repair moves it to non_dsn_proofs: {path}")

    def test_viii_declared_entry_gated_on_dsn_fails(self) -> None:
        path = self.plant("enum_gated_proof_test.go", GATED)
        self.assert_red(self.declare(self.text, entry(path)), "declared non-DSN but gated on a DSN")

    def test_ix_proof_outside_go_fails(self) -> None:
        # The verifier lists the whole repo, so a DSN-gated proof under sdk/go
        # must fail as unclassified even though no Go test gate runs there.
        outside = pathlib.Path(tempfile.mkdtemp(prefix="ledger-enum-", dir=ROOT / "sdk" / "go"))
        self.addCleanup(shutil.rmtree, outside, True)
        (outside / "enum_outside_proof_test.go").write_text(GATED, encoding="utf-8")
        path = f"{outside.relative_to(ROOT).as_posix()}/enum_outside_proof_test.go"
        self.assert_red(self.text, "1 unclassified proof test(s)")
        self.assert_red(self.text, path)

    def test_x_mixed_case_suffix_is_enumerated(self) -> None:
        # Go still compiles zz_Proof_test.go, so the suffix match is case-blind.
        path = self.plant("enum_Case_Proof_test.go")
        self.assert_red(self.text, "1 unclassified proof test(s)")
        code, output = self.verify(self.declare(self.text, entry(path)))
        self.assertEqual(code, 0, output)

    def test_xi_testdata_proof_needs_no_classification(self) -> None:
        # Go never builds testdata, so a proof file there needs no row or entry.
        (self.plant_dir / "testdata").mkdir()
        self.plant("testdata/enum_fixture_proof_test.go", GATED)
        code, output = self.verify(self.text)
        self.assertEqual(code, 0, output)

    def test_xii_entry_naming_testdata_proof_fails(self) -> None:
        (self.plant_dir / "testdata").mkdir()
        path = self.plant("testdata/enum_fixture_proof_test.go")
        self.assert_red(self.declare(self.text, entry(path)),
                        f"non_dsn_proofs entry is not a *_proof_test.go file: {path}")

    def test_green_planted_hermetic_entry_passes(self) -> None:
        path = self.plant("enum_ok_proof_test.go")
        code, output = self.verify(self.declare(self.text, entry(path)))
        self.assertEqual(code, 0, output)

    def test_green_real_tree_partition(self) -> None:
        code, output = self.verify(self.text)
        self.assertEqual(code, 0, output)
        listed = subprocess.run(
            ["git", "-C", str(ROOT), "ls-files", *LS_FILES_ARGS],
            capture_output=True, text=True, check=True).stdout.split()
        proofs = {p for p in listed if is_proof_path(p)}
        rows = {p for p, _ in ROW.findall(self.text) if p.endswith("_proof_test.go")}
        declared = {p for p, _ in self.entries}
        self.assertEqual(len(declared), len(self.entries))
        self.assertFalse(rows & declared)
        self.assertEqual(proofs, rows | declared)
        print(f"proof files: {len(proofs)} = {len(rows)} rows + {len(declared)} non_dsn_proofs entries",
              file=sys.stderr)


if __name__ == "__main__":
    unittest.main()

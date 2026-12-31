#!/usr/bin/env python3
"""Mirror the *_proof_test.go enumeration (#12585) without touching the checkout.

Arbiter ruling RE:12585-arb-design: every tracked *_proof_test.go is in
exactly one of a ledger row or a non_dsn_proofs entry. The RED and GREEN cases
plant files in a throwaway git repository under the system temp directory and
call the checks in-process, so they are fast and never write into this
checkout (a concurrent ledger run would see a planted file as unclassified).
Two cases run the real verifier CLI against the real tree with a ledger copy
in a temp directory. Credential-free, Docker-free, network-free; run by
scripts/tests/suites/test-verify-live-tests-ledger.sh.
"""

import os
import pathlib
import re
import shutil
import subprocess
import sys
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[3]
SCRIPT = ROOT / "scripts" / "verify" / "live-tests-ledger.sh"
sys.path.insert(0, str(ROOT / "scripts" / "lib"))

from live_tests_proof_dsn import dsn_gated_proofs  # noqa: E402
from live_tests_proof_enum import (  # noqa: E402
    check_proof_enumeration, is_proof_path, list_repo_files)
from live_tests_registry import load_ledger_text, load_non_dsn_proofs  # noqa: E402

GIT_ENV = dict(os.environ, GIT_TRACE2_EVENT="0", GIT_TRACE2_PERF="0")
HERMETIC = 'package enum\n\nimport "testing"\n\nfunc TestEnumHermetic(t *testing.T) {}\n'
GATED = (
    'package enum\n\nimport (\n\t"os"\n\t"testing"\n)\n\n'
    "func TestEnumGated(t *testing.T) {\n"
    '\tif os.Getenv("ESHU_ENUM_PROOF_DSN") == "" {\n'
    '\t\tt.Skip("no database configured")\n\t}\n}\n'
)
ROW = re.compile(r"^  - file: (\S+)\n    tag: .*\n    class: (\S+)$", re.M)
# The DSN cross-check fixture set, planted under go/calm. "%s" is the import
# path of go/calm/calmproof. CALM_GATED are the files the detector must flag.
CALM = {
    'calm_skip_proof_test.go': 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nfunc TestCalmProof(t *testing.T) {\n\tif os.Getenv("ESHU_CALM_PROOF_DSN") == "" {\n\t\tt.Skip("set ESHU_CALM_PROOF_DSN to run the calm proof")\n\t}\n}\n',
    'calm_const_proof_test.go': 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nconst calmConstProofDSNEnv = "ESHU_CALM_CONST_PROOF_DSN"\n\nfunc TestCalmConstProof(t *testing.T) {\n\t_ = os.Getenv(calmConstProofDSNEnv)\n}\n',
    'calm_hermetic_proof_test.go': 'package calm\n\nimport "testing"\n\nfunc TestCalmHermeticProof(t *testing.T) {}\n',
    'calm_helper_proof_test.go': 'package calm\n\nimport "testing"\n\nfunc TestCalmHelperProof(t *testing.T) {\n\t_ = calmOpenSchema(t)\n}\n',
    'calm_schema_test.go': 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nfunc calmOpenSchema(t *testing.T) string {\n\tt.Helper()\n\treturn calmSchemaDSN()\n}\n\nfunc calmSchemaDSN() string { return os.Getenv("ESHU_CALM_SCHEMA_PROOF_DSN") }\n',
    'calm_config.go': 'package calm\n\nfunc reducerDomainFairnessDSN() string { return "" }\n',
    'calm_quiet_skip_proof_test.go': 'package calm\n\nimport "testing"\n\nfunc TestCalmQuietSkipProof(t *testing.T) {\n\tdsn := reducerDomainFairnessDSN()\n\tif dsn == "" {\n\t\tt.Skip("no database configured")\n\t}\n}\n',
    'calm_comment_proof_test.go': 'package calm\n\nimport "testing"\n\n// No ESHU_CALM_PROOF_DSN is read here.\nfunc TestCalmCommentProof(t *testing.T) {\n\tt.Skip("short mode")\n}\n',
    'calm_setup_proof_test.go': 'package calm\n\nimport "testing"\n\nfunc calmProofSetup(t *testing.T) string { return calmOpenSchema(t) }\n',
    'calmproof/calmproof.go': 'package calmproof\n\nimport (\n\t"os"\n\t"testing"\n)\n\nconst EnvName = "ESHU_CALM_XCONST_PROOF_DSN"\n\nfunc Label() string { return "calm" }\n\nfunc Open(t testing.TB) string { return lookup(t) }\n\nfunc lookup(t testing.TB) string {\n\tv := os.Getenv("ESHU_CALM_XPKG_PROOF_DSN")\n\tif v == "" {\n\t\tt.Skip("no database configured")\n\t}\n\treturn v\n}\n',
    'calm_xpkg_proof_test.go': 'package calm\n\nimport (\n\t"testing"\n\n\t"%s"\n)\n\nfunc TestCalmXpkgProof(t *testing.T) {\n\t_ = calmproof.Open(t)\n}\n',
    'calm_xconst_proof_test.go': 'package calm\n\nimport (\n\t"os"\n\t"testing"\n\n\t"%s"\n)\n\nfunc TestCalmXconstProof(t *testing.T) {\n\t_ = os.Getenv(calmproof.EnvName)\n}\n',
    'calm_xpkg_label_proof_test.go': 'package calm\n\nimport (\n\t"testing"\n\n\t"%s"\n)\n\nfunc TestCalmXpkgLabelProof(t *testing.T) {\n\t_ = calmproof.Label()\n}\n',
    'calm_db.go': 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nconst calmValueEnv = "ESHU_CALM_VALUE_PROOF_DSN"\n\nfunc calmConnect(t *testing.T) string {\n\tv := os.Getenv("ESHU_CALM_NONTEST_PROOF_DSN")\n\tif v == "" {\n\t\tt.Skip("no database configured")\n\t}\n\treturn v\n}\n',
    'calm_nontest_proof_test.go': 'package calm\n\nimport "testing"\n\nfunc TestCalmNontestProof(t *testing.T) {\n\t_ = calmConnect(t)\n}\n',
    'calm_value_proof_test.go': 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nfunc TestCalmValueProof(t *testing.T) {\n\t_ = os.Getenv(calmValueEnv)\n}\n',
    'calm_multiline_proof_test.go': 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nfunc TestCalmMultilineProof(\n\tt *testing.T,\n) {\n\tif os.Getenv("ESHU_CALM_MULTILINE_PROOF_DSN") == "" {\n\t\tt.Skip("no database configured")\n\t}\n}\n',
    'calm_nested_proof_test.go': 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nfunc calmEnvPrefix() string { return "ESHU_CALM_NESTED_PROOF" }\n\nfunc TestCalmNestedProof(t *testing.T) {\n\t_ = os.Getenv(calmEnvPrefix() + "_DSN")\n}\n',
    'calm_chain_proof_test.go': 'package calm\n\nimport "testing"\n\nfunc TestCalmChainProof(t *testing.T) {\n\tcalmChainA(t)\n}\n',
    'calm_chain_test.go': 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nfunc calmChainA(t *testing.T) { calmChainB(t) }\n\nfunc calmChainB(t *testing.T) { _ = calmChainC() }\n\nfunc calmChainC() string { return os.Getenv("ESHU_CALM_CHAIN_PROOF_DSN") }\n',
    'calm_concat_proof_test.go': 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nconst calmConcatEnv = "ESHU_CALM_CONCAT_PROOF_" + "DSN"\n\nfunc TestCalmConcatProof(t *testing.T) {\n\t_ = os.Getenv(calmConcatEnv)\n}\n',
    'calm_split_proof_test.go': 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nconst calmSplitEnv = ("ESHU_CALM_SPLIT_PROOF_D" +\n\t"SN")\n\nfunc TestCalmSplitProof(t *testing.T) {\n\t_ = os.Getenv(calmSplitEnv)\n}\n',
    'calm_ident_proof_test.go': 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nconst (\n\tcalmIdentSuffix = "PROOF_DSN"\n\tcalmIdentEnv    = "ESHU_CALM_IDENT_" + calmIdentSuffix\n)\n\nfunc TestCalmIdentProof(t *testing.T) {\n\t_ = os.Getenv(calmIdentEnv)\n}\n',
    'calm_concat_url_proof_test.go': 'package calm\n\nimport (\n\t"os"\n\t"testing"\n)\n\nconst calmURLEnv = "ESHU_CALM_URL_" + "PROOF_URL"\n\nfunc TestCalmConcatURLProof(t *testing.T) {\n\t_ = os.Getenv(calmURLEnv)\n}\n',
    'calm_decoy_proof_test.go': 'package calm\n\nimport "testing"\n\nfunc TestCalmDecoyProof(t *testing.T) {\n\t_ = calmDecoyOpen()\n}\n',
    'calm_decoy_helper.go': 'package calm\n\nimport "os"\n\nfunc calmDecoyOpen() string {\n\tconst fixture = `\nfunc calmDecoyFixture() {}\n`\n\t_ = fixture\n\treturn os.Getenv("ESHU_CALM_DECOY_PROOF_DSN")\n}\n',
}
CALM_GATED = [
    "calm_chain_proof_test.go", "calm_concat_proof_test.go", "calm_const_proof_test.go",
    "calm_decoy_proof_test.go", "calm_helper_proof_test.go", "calm_ident_proof_test.go",
    "calm_multiline_proof_test.go", "calm_nested_proof_test.go", "calm_nontest_proof_test.go",
    "calm_quiet_skip_proof_test.go", "calm_skip_proof_test.go", "calm_split_proof_test.go",
    "calm_value_proof_test.go", "calm_xconst_proof_test.go", "calm_xpkg_proof_test.go",
]


def entry(path: str, reason: str = "planted hermetic fixture") -> str:
    """Return one non_dsn_proofs entry."""
    return f"  - file: {path}\n    reason: {reason}\n"


def ledger(*entries: str) -> str:
    """Return flat ledger text holding only a non_dsn_proofs block."""
    return "non_dsn_proofs:\n" + "".join(entries) + "rows:\n"


class TinyRepo:
    """A throwaway git repository with the real ignore rule for go/_g*."""

    def __init__(self, case: unittest.TestCase) -> None:
        scratch = tempfile.TemporaryDirectory(prefix="ledger-enum-")
        case.addCleanup(scratch.cleanup)
        self.root = scratch.name
        subprocess.run(["git", "init", "-q", self.root], env=GIT_ENV, check=True)
        self.write(".gitignore", "go/_g*\n")
        self.write("go/go.mod", "module github.com/eshu-hq/eshu/go\n\ngo 1.26\n")

    def write(self, rel: str, body: str = HERMETIC) -> str:
        """Write a file under the repo and return its relative path."""
        full = pathlib.Path(self.root, rel)
        full.parent.mkdir(parents=True, exist_ok=True)
        full.write_text(body, encoding="utf-8")
        return rel

    def files(self) -> list[str]:
        """Return the verifier's listing of this repo."""
        return list_repo_files(self.root)

    def check(self, text: str, classes: dict[str, str] | None = None) -> set[str]:
        """Run the full enumeration check on this repo."""
        return check_proof_enumeration(text, self.root, self.files(), classes or {})


class ProofEnumerationTest(unittest.TestCase):
    """RED cases i-xiv and GREEN cases, in-process on a throwaway repo."""

    def setUp(self) -> None:
        self.repo = TinyRepo(self)

    def assert_red(self, text: str, message: str, classes: dict[str, str] | None = None) -> None:
        """The enumeration must fail with message."""
        with self.assertRaises(ValueError) as caught:
            self.repo.check(text, classes)
        self.assertIn(message, str(caught.exception))

    def test_i_unclassified_proof_fails(self) -> None:
        self.repo.write("go/a/enum_proof_test.go")
        self.assert_red(ledger(), "1 unclassified proof test(s)")

    def test_ii_row_and_entry_both_fail(self) -> None:
        path = self.repo.write("go/a/enum_both_proof_test.go")
        self.assert_red(ledger(entry(path)),
                        f"proof test has both a ledger row and a non_dsn_proofs entry: {path}",
                        {path: "postgres_ci"})

    def test_iii_entry_naming_missing_file_fails(self) -> None:
        path = "go/a/gone_proof_test.go"
        self.assert_red(ledger(entry(path)), f"non_dsn_proofs entry names missing file: {path}")

    def test_iii_entry_naming_ignored_file_fails(self) -> None:
        # go/_g* is gitignored, so the listing never holds this file even
        # though it exists on disk; an entry for it must not pass.
        path = self.repo.write("go/_genum/enum_ignored_proof_test.go")
        ignored = subprocess.run(["git", "-C", self.repo.root, "check-ignore", "-q", path],
                                 env=GIT_ENV, check=False)
        self.assertEqual(ignored.returncode, 0, f"fixture must be gitignored: {path}")
        self.assert_red(ledger(entry(path)), f"non_dsn_proofs entry names missing file: {path}")

    def test_iv_blank_or_null_reason_fails(self) -> None:
        path = self.repo.write("go/a/enum_proof_test.go")
        for reason in ("", '""', "''", '"  "', '"" # note', "'' # note", "'  '  # note",
                       "~", "null", "Null", "NULL"):
            with self.subTest(reason=reason):
                block = f"  - file: {path}\n    reason:{' ' + reason if reason else ''}\n"
                self.assert_red(ledger(block), f"blank non_dsn_proofs reason for {path}")

    def test_iv_malformed_quoted_reason_fails(self) -> None:
        path = self.repo.write("go/a/enum_proof_test.go")
        for reason in ('"unclosed', "'unclosed", '"closed" trailing', "'a' 'b'", '"a"# glued'):
            with self.subTest(reason=reason):
                self.assert_red(ledger(entry(path, reason)),
                                f"malformed quoted non_dsn_proofs reason for {path}")

    def test_iv_unquoted_hash_in_reason_fails(self) -> None:
        path = self.repo.write("go/a/enum_proof_test.go")
        for reason in ("hermetic # note", "# only a comment"):
            with self.subTest(reason=reason):
                self.assert_red(ledger(entry(path, reason)),
                                f"unquoted '#' in non_dsn_proofs reason for {path}")

    def test_iv_quoted_reason_forms_pass(self) -> None:
        path = self.repo.write("go/a/enum_proof_test.go")
        for reason in ('"hermetic # inside"', '"hermetic" # note', "'it''s hermetic'  # note",
                       '"escaped \\" quote"', "nullable fixture", "plain reason"):
            with self.subTest(reason=reason):
                self.assertEqual(self.repo.check(ledger(entry(path, reason))), set())

    def test_v_entry_without_proof_suffix_fails(self) -> None:
        path = self.repo.write("go/a/enum_helper_test.go")
        self.assert_red(ledger(entry(path)), f"non_dsn_proofs entry is not a *_proof_test.go file: {path}")

    def test_vi_duplicate_entry_fails(self) -> None:
        path = self.repo.write("go/a/enum_proof_test.go")
        self.assert_red(ledger(entry(path), entry(path)), f"duplicate non_dsn_proofs entry: {path}")

    def test_vii_retired_row_naming_proof_fails(self) -> None:
        path = self.repo.write("go/a/enum_retired_proof_test.go")
        self.assert_red(ledger(), "retired row names a *_proof_test.go file; a hermetic repair "
                        f"moves it to non_dsn_proofs: {path}", {path: "retired"})

    def test_viii_declared_entry_gated_on_dsn_fails(self) -> None:
        path = self.repo.write("go/a/enum_gated_proof_test.go", GATED)
        self.assert_red(ledger(entry(path)), "declared non-DSN but gated on a DSN")

    def test_ix_proof_outside_go_fails(self) -> None:
        # The listing is repo-wide, so a proof under sdk/go needs a class too.
        path = self.repo.write("sdk/go/enum/enum_outside_proof_test.go", GATED)
        self.assert_red(ledger(), "1 unclassified proof test(s)")
        self.assert_red(ledger(), path)

    def test_x_mixed_case_suffix_is_enumerated(self) -> None:
        # Go still compiles zz_Proof_test.go, so the suffix match is case-blind.
        path = self.repo.write("go/a/enum_Case_Proof_test.go")
        self.assert_red(ledger(), "1 unclassified proof test(s)")
        self.assertEqual(self.repo.check(ledger(entry(path))), set())

    def test_xi_testdata_proof_needs_no_classification(self) -> None:
        # Go never builds testdata, so a proof file there needs no row or entry.
        self.repo.write("go/a/testdata/enum_fixture_proof_test.go", GATED)
        self.assertEqual(self.repo.check(ledger()), set())

    def test_xii_entry_naming_testdata_proof_fails(self) -> None:
        path = self.repo.write("go/a/testdata/enum_fixture_proof_test.go")
        self.assert_red(ledger(entry(path)), f"non_dsn_proofs entry is not a *_proof_test.go file: {path}")

    def test_xiii_non_ascii_path_is_enumerated_and_declarable(self) -> None:
        # Without -z git quotes this path, so the old listing never matched it.
        gated = self.repo.write("sdk/go/café/zz_proof_test.go", GATED)
        plain = self.repo.write("go/naïve/zz_proof_test.go")
        self.assertIn(gated, self.repo.files())
        self.assert_red(ledger(entry(plain)), f"1 unclassified proof test(s): add a ledger row or a "
                        f"non_dsn_proofs entry, first: [{gated!r}]")
        self.assertEqual(self.repo.check(ledger(entry(plain)), {gated: "scheduled"}), {gated})

    def test_xiv_space_path_is_enumerated_whole(self) -> None:
        # Split on whitespace, the tail of this path equals a declared entry.
        declared = self.repo.write("go/tools/internal/devcmd/ci-gates/transfer_proof_test.go")
        spaced = self.repo.write("sdk/go/evil go/tools/internal/devcmd/ci-gates/transfer_proof_test.go", GATED)
        self.assertIn(spaced, self.repo.files())
        self.assert_red(ledger(entry(declared)), f"first: [{spaced!r}]")
        # No row or entry can name it, so the file can only be renamed.
        with self.assertRaises(ValueError):
            load_non_dsn_proofs(ledger(entry(declared), entry(spaced)))

    def test_green_planted_hermetic_entry_passes(self) -> None:
        path = self.repo.write("go/a/enum_ok_proof_test.go")
        rowed = self.repo.write("go/b/enum_row_proof_test.go", GATED)
        self.assertEqual(self.repo.check(ledger(entry(path)), {rowed: "postgres_ci"}), {rowed})

    def test_dsn_fixture_set(self) -> None:
        # The detector flags exactly the DSN-gated fixtures, so declaring the
        # others hermetic passes its cross-check.
        calm_import = "github.com/eshu-hq/eshu/go/calm/calmproof"
        for name, body in CALM.items():
            self.repo.write(f"go/calm/{name}", body.replace("%s", calm_import))
        gofmt = shutil.which("gofmt")
        if gofmt:
            unformatted = subprocess.run([gofmt, "-l", f"{self.repo.root}/go/calm"],
                                         capture_output=True, text=True, check=True).stdout
            self.assertEqual(unformatted, "", "proof fixtures are not gofmt-clean")
        found = [p.rsplit("/", 1)[1] for p in dsn_gated_proofs(self.repo.root, self.repo.files())]
        self.assertEqual(found, CALM_GATED)
        self.assert_red(ledger(), "20 unclassified proof test(s)")
        plain = sorted(n for n in CALM if n.endswith("_proof_test.go") and n not in CALM_GATED)
        text = ledger(*(entry(f"go/calm/{name}", "fixture hermetic proof") for name in plain))
        rows = {f"go/calm/{name}": "scheduled" for name in CALM_GATED}
        self.assertEqual(self.repo.check(text, rows), set(rows))


class RealTreeTest(unittest.TestCase):
    """The real verifier CLI on the real tree; the ledger copy lives in a temp dir."""

    @classmethod
    def setUpClass(cls) -> None:
        cls.text = load_ledger_text(ROOT / "specs" / "live-tests.v1.yaml")
        cls.entries = load_non_dsn_proofs(cls.text)

    def verify(self, text: str) -> tuple[int, str]:
        """Run the real verifier on a ledger text against the real tree."""
        with tempfile.TemporaryDirectory() as scratch:
            path = pathlib.Path(scratch, "ledger.yaml")
            path.write_text(text, encoding="utf-8")
            env = dict(GIT_ENV, REPO_ROOT=str(ROOT), LEDGER_PATH=str(path))
            done = subprocess.run(["bash", str(SCRIPT)], env=env, capture_output=True, text=True, check=False)
        return done.returncode, done.stdout + done.stderr

    def test_unclassified_real_proof_fails(self) -> None:
        first = self.entries[0][0]
        found = re.findall(rf"(?m)^  - file: {re.escape(first)}\n    reason:.*\n", self.text)
        self.assertEqual(len(found), 1)
        code, output = self.verify(self.text.replace(found[0], "", 1))
        self.assertNotEqual(code, 0, output)
        self.assertIn("1 unclassified proof test(s)", output)

    def test_green_real_tree_partition(self) -> None:
        code, output = self.verify(self.text)
        self.assertEqual(code, 0, output)
        proofs = {p for p in list_repo_files(str(ROOT)) if is_proof_path(p)}
        rows = {p for p, _ in ROW.findall(self.text) if is_proof_path(p)}
        declared = {p for p, _ in self.entries}
        self.assertEqual(len(declared), len(self.entries))
        self.assertFalse(rows & declared)
        self.assertEqual(proofs, rows | declared)
        print(f"proof files: {len(proofs)} = {len(rows)} rows + {len(declared)} non_dsn_proofs entries",
              file=sys.stderr)


if __name__ == "__main__":
    unittest.main()

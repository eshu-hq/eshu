#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""RED/GREEN proof of the runtime half of the non_dsn_proofs ledger list (#12600).

Each case plants a throwaway Go module (standard library only) plus a ledger in
a temp directory and runs the real checker with the real Go toolchain, so a
false non_dsn_proofs declaration is proven to fail. No network, Docker or
database. Cases over the real tree are read-only.
"""

import json
import os
import pathlib
import subprocess
import sys
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[1]
CHECKER = ROOT / "scripts" / "lib" / "non_dsn_proof_events.py"
sys.path.insert(0, str(ROOT / "scripts" / "lib"))

from live_tests_registry import load_ledger_text, load_non_dsn_proofs  # noqa: E402
import non_dsn_proof_events as proofs  # noqa: E402

GO_ENV = dict(os.environ, GOPROXY="off", GOTOOLCHAIN="local", GOFLAGS="", GOWORK="off")
HEADER = 'package p\n\nimport "testing"\n\n'
PASSING = HEADER + "func TestPlantedPass(t *testing.T) {}\n"
SKIPPING = (
    'package p\n\nimport (\n\t"os"\n\t"testing"\n)\n\n'
    "func TestPlantedSkip(t *testing.T) {\n"
    '\tif os.Getenv("ESHU_PLANTED_PROOF") == "" {\n'
    '\t\tt.Skip("env not set")\n\t}\n}\n'
)
SUBTEST_SKIP = (
    HEADER + "func TestPlantedParent(t *testing.T) {\n"
    '\tt.Run("child", func(t *testing.T) { t.Skip("hidden") })\n}\n'
)
TESTMAIN_EXIT = (
    'package p\n\nimport (\n\t"os"\n\t"testing"\n)\n\n'
    "func TestMain(m *testing.M) { os.Exit(0) }\n"
)
OCR_FILE = "go/internal/collector/document/ocr/tesseract/sandbox_proof_test.go"


class Planted:
    """A throwaway repository with one Go module and a ledger."""

    def __init__(self, case: unittest.TestCase, files: dict[str, str]) -> None:
        scratch = tempfile.TemporaryDirectory(prefix="non-dsn-proofs-")
        case.addCleanup(scratch.cleanup)
        self.root = pathlib.Path(scratch.name)
        self.write("go/go.mod", "module example.com/planted\n\ngo 1.22\n")
        for rel, body in files.items():
            self.write(rel, body)

    def write(self, rel: str, body: str) -> pathlib.Path:
        """Write one file under the repo and return its path."""
        path = self.root / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(body, encoding="utf-8")
        return path

    def ledger(self, *declared: str) -> pathlib.Path:
        """Write a flat ledger declaring the given files."""
        entries = "".join(f"  - file: {p}\n    reason: planted\n" for p in declared)
        return self.write(
            "specs/live-tests.v1.yaml",
            "version: live-tests/v1\nupdated_at: 2026-01-01\nissue: 1\n"
            "parent_issue: 1\nowners:\n  - graph\nlegacy_scheduled_exemptions:\n"
            "  baseline_main: a\n  steward: a\n  tracking_issue: 1\n  count: 1\n"
            "  sha256: a\npurpose: >\n  p\ndesign: >\n  d\n"
            f"non_dsn_proofs:\n{entries}tests:\n"
            "  - file: go/x_live_test.go\n    tag: none\n    class: ci\n    reason: r\n",
        )


def run_checker(*args: str, env: dict[str, str] | None = None) -> subprocess.CompletedProcess:
    """Run the checker CLI."""
    return subprocess.run(
        [sys.executable, str(CHECKER), *args], env=env or GO_ENV,
        capture_output=True, text=True, check=False)


class UnitLaneTest(unittest.TestCase):
    """The unit runner must fail every false declaration."""

    def run_unit(self, files: dict[str, str], *declared: str,
                 env: dict[str, str] | None = None) -> subprocess.CompletedProcess:
        repo = Planted(self, files)
        repo.ledger(*(declared or files))
        return run_checker("run", "--repo-root", str(repo.root), env=env)

    def assert_red(self, proc: subprocess.CompletedProcess, *needles: str) -> None:
        self.assertNotEqual(proc.returncode, 0, proc.stdout + proc.stderr)
        for needle in needles:
            self.assertIn(needle, proc.stderr)

    def test_passing_declaration_is_green(self) -> None:
        proc = self.run_unit({"go/p/a_proof_test.go": PASSING})
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
        self.assertIn("files=1 tests=1", proc.stdout)

    def test_planted_skip_is_red(self) -> None:
        proc = self.run_unit({"go/p/a_proof_test.go": SKIPPING})
        self.assert_red(proc, "go/p/a_proof_test.go", "TestPlantedSkip skipped")

    def test_ambient_eshu_env_cannot_hide_a_skip(self) -> None:
        proc = self.run_unit({"go/p/a_proof_test.go": SKIPPING},
                             env=dict(GO_ENV, ESHU_PLANTED_PROOF="1"))
        self.assert_red(proc, "TestPlantedSkip skipped")

    def test_skipped_subtest_under_a_passing_parent_is_red(self) -> None:
        proc = self.run_unit({"go/p/a_proof_test.go": SUBTEST_SKIP})
        self.assert_red(proc, "TestPlantedParent/child skipped")

    def test_testmain_exit_leaves_no_pass_event(self) -> None:
        proc = self.run_unit({"go/p/a_proof_test.go": PASSING,
                              "go/p/main_test.go": TESTMAIN_EXIT},
                             "go/p/a_proof_test.go")
        self.assert_red(proc, "TestPlantedPass has no pass event")

    def test_build_excluded_file_has_no_pass_event(self) -> None:
        proc = self.run_unit({"go/p/a_proof_test.go": "//go:build planted\n\n" + PASSING,
                              "go/p/doc.go": "package p\n"},
                             "go/p/a_proof_test.go")
        self.assert_red(proc, "TestPlantedPass has no pass event")

    def test_failing_test_is_red(self) -> None:
        body = HEADER + 'func TestPlantedFail(t *testing.T) { t.Fatal("no") }\n'
        self.assert_red(self.run_unit({"go/p/a_proof_test.go": body}), "TestPlantedFail failed")

    def test_each_package_is_judged_by_its_own_events(self) -> None:
        proc = self.run_unit({
            "go/p/a_proof_test.go": PASSING,
            "go/q/b_proof_test.go": PASSING.replace("package p", "package q").replace(
                "{}", '{ t.Skip("q") }'),
        })
        self.assert_red(proc, "go/q/b_proof_test.go")
        self.assertNotIn("go/p/a_proof_test.go", proc.stderr)

    def test_nested_module_entry_runs_in_its_module(self) -> None:
        proc = self.run_unit({
            "go/nested/go.mod": "module example.com/nested\n\ngo 1.22\n",
            "go/nested/a_proof_test.go": SKIPPING,
        }, "go/nested/a_proof_test.go")
        self.assert_red(proc, "TestPlantedSkip skipped")

    def test_helper_only_file_needs_no_event(self) -> None:
        proc = self.run_unit({"go/p/a_proof_test.go": "package p\n\nfunc helper() {}\n",
                              "go/p/b_proof_test.go": PASSING})
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)

    def test_missing_declared_file_is_red(self) -> None:
        repo = Planted(self, {})
        repo.ledger("go/p/gone_proof_test.go")
        self.assert_red(run_checker("run", "--repo-root", str(repo.root)),
                        "gone_proof_test.go")


class DeclaredTestsTest(unittest.TestCase):
    """The declared-test scan must not miss or invent tests."""

    def test_scan(self) -> None:
        repo = Planted(self, {"go/p/a_proof_test.go": (
            "package p\n\n"
            "/*\nfunc TestInComment(t *testing.T) {}\n*/\n"
            "const src = `\nfunc TestInRawString(t *testing.T) {}\n`\n"
            "func TestMain(m *testing.M) {}\n"
            "func Testify() {}\n"
            "func TestWrapped(\n\tt *testing.T,\n) {}\n"
            "func FuzzSeeded(f *testing.F) {}\n"
            "func Test(t *testing.T) {}\n")})
        self.assertEqual(
            proofs.declared_tests(repo.root / "go/p/a_proof_test.go"),
            ["FuzzSeeded", "Test", "TestWrapped"])


class EventTest(unittest.TestCase):
    """Judging a raw event stream."""

    expected = {("m/p", "TestA"): "go/p/a_proof_test.go"}

    def judge(self, *events: dict[str, str]) -> list[str]:
        return proofs.judge(self.expected, [json.dumps(e) for e in events])

    def test_pass_only(self) -> None:
        self.assertEqual(self.judge({"Action": "pass", "Package": "m/p", "Test": "TestA"}), [])

    def test_missing_event(self) -> None:
        self.assertIn("no pass event", self.judge()[0])

    def test_pass_from_another_package_does_not_count(self) -> None:
        self.assertIn("no pass event", self.judge(
            {"Action": "pass", "Package": "m/q", "Test": "TestA"})[0])

    def test_skip_beats_pass(self) -> None:
        self.assertIn("skipped", self.judge(
            {"Action": "skip", "Package": "m/p", "Test": "TestA"},
            {"Action": "pass", "Package": "m/p", "Test": "TestA"})[0])


class OcrRunnerTest(unittest.TestCase):
    """The env-gated runner is checked from its test binary's own output."""

    BODY = (
        'package tesseract\n\nimport (\n\t"os"\n\t"testing"\n)\n\n'
        "func TestSandboxRealTesseract(t *testing.T) {\n"
        '\tif os.Getenv("ESHU_OCR_SANDBOX_PROOF") != "1" {\n\t\tt.Skip("sandbox only")\n\t}\n}\n'
    )

    def check_binary(self, env_value: str) -> subprocess.CompletedProcess:
        repo = Planted(self, {OCR_FILE: self.BODY})
        repo.ledger(OCR_FILE)
        binary = repo.root / "ocr.test"
        subprocess.run(["go", "test", "-c", "-o", str(binary),
                        "./internal/collector/document/ocr/tesseract"],
                       cwd=repo.root / "go", env=GO_ENV, check=True)
        out = subprocess.run(
            [str(binary), "-test.v=test2json", "-test.count=1"],
            env=dict(GO_ENV, ESHU_OCR_SANDBOX_PROOF=env_value),
            capture_output=True, check=True).stdout
        (repo.root / "out.txt").write_bytes(out)
        return run_checker("check", "--runner", "ocr-sandbox", "--repo-root", str(repo.root),
                           "--test-output", str(repo.root / "out.txt"))

    def test_sandbox_pass_is_green(self) -> None:
        proc = self.check_binary("1")
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)

    def test_sandbox_skip_is_red(self) -> None:
        proc = self.check_binary("0")
        self.assertNotEqual(proc.returncode, 0)
        self.assertIn("TestSandboxRealTesseract skipped", proc.stderr)

    def test_unit_runner_leaves_the_sandbox_file_to_its_runner(self) -> None:
        repo = Planted(self, {OCR_FILE: self.BODY, "go/p/a_proof_test.go": PASSING})
        repo.ledger(OCR_FILE, "go/p/a_proof_test.go")
        proc = run_checker("run", "--repo-root", str(repo.root))
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
        self.assertIn("files=1 tests=1", proc.stdout)

    def test_runner_with_no_declared_file_is_red(self) -> None:
        repo = Planted(self, {"go/p/a_proof_test.go": PASSING})
        repo.ledger("go/p/a_proof_test.go")
        (repo.root / "out.txt").write_text("", encoding="utf-8")
        proc = run_checker("check", "--runner", "ocr-sandbox", "--repo-root", str(repo.root),
                           "--test-output", str(repo.root / "out.txt"))
        self.assertNotEqual(proc.returncode, 0)


class RealTreeWiringTest(unittest.TestCase):
    """The checked-in ledger, runner table and CI wiring agree."""

    def read(self, rel: str) -> str:
        return (ROOT / rel).read_text(encoding="utf-8")

    def test_every_env_gated_file_is_a_declared_entry(self) -> None:
        entries = load_non_dsn_proofs(load_ledger_text(ROOT / "specs/live-tests.v1.yaml"))
        self.assertLessEqual(set(proofs.ENV_GATED_RUNNERS), {path for path, _ in entries})

    def test_unit_lane_runs_the_checker(self) -> None:
        self.assertIn("bash scripts/verify-non-dsn-proofs.sh",
                      self.read(".github/actions/ci-go-core/action.yml"))

    def test_ocr_runner_checks_its_events(self) -> None:
        script = self.read("scripts/prove-ocr-sandbox.sh")
        self.assertIn("-test.v=test2json", script)
        self.assertIn("check --runner ocr-sandbox", script)
        self.assertIn("scripts/lib/non_dsn_proof_events.py",
                      self.read(".github/workflows/ocr-sandbox-proof.yml"))


if __name__ == "__main__":
    unittest.main()

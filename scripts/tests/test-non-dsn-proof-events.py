#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""RED/GREEN proof of the runtime half of the non_dsn_proofs ledger list (#12600).

Each case plants a throwaway Go module (standard library only) plus a ledger in
a temp directory and runs the real checker with the real Go toolchain, so a
false non_dsn_proofs declaration is proven to fail. No network, Docker or
database. Cases over the real tree are read-only.
"""

import contextlib
import io
import json
import os
import pathlib
import re
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

ROOT = pathlib.Path(__file__).resolve().parents[2]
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
SEEDED_FUZZ = (
    HEADER + "func FuzzPlanted(f *testing.F) {\n"
    '\tf.Add("seed")\n\tf.Fuzz(func(t *testing.T, s string) {})\n}\n'
)
SEEDLESS_FUZZ = SEEDED_FUZZ.replace('\tf.Add("seed")\n', "")
ENV_FILE = "go/p/env_proof_test.go"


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

    def test_run_pattern_is_scoped_to_its_own_package(self) -> None:
        other = PASSING.replace("package p", "package q").replace("PlantedPass", "PlantedOther")
        proc = self.run_unit({
            "go/p/a_proof_test.go": PASSING,
            "go/q/b_proof_test.go": other,
            "go/q/unlisted_test.go": PASSING.replace("package p", "package q").replace(
                "{}", '{ t.Fatal("not a proof test") }'),
        }, "go/p/a_proof_test.go", "go/q/b_proof_test.go")
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
        self.assertIn("tests=2", proc.stdout)

    def test_same_test_declared_in_two_listed_files_is_red(self) -> None:
        proc = self.run_unit({"go/p/a_proof_test.go": PASSING,
                              "go/p/b_proof_test.go": "//go:build planted\n\n" + PASSING})
        self.assert_red(proc, "TestPlantedPass is declared by both",
                        "go/p/a_proof_test.go", "go/p/b_proof_test.go")

    def test_seeded_fuzz_is_green(self) -> None:
        proc = self.run_unit({"go/p/a_proof_test.go": SEEDED_FUZZ})
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)

    def test_seedless_fuzz_is_red(self) -> None:
        proc = self.run_unit({"go/p/a_proof_test.go": SEEDLESS_FUZZ})
        self.assert_red(proc, "FuzzPlanted ran no seed input")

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


class FuzzEventTest(unittest.TestCase):
    """A Fuzz target proves nothing unless one of its seed inputs passed."""

    expected = {("m/p", "FuzzA"): "go/p/a_proof_test.go"}

    def judge(self, *tests: str) -> list[str]:
        return proofs.judge(self.expected, [
            json.dumps({"Action": "pass", "Package": "m/p", "Test": t}) for t in tests])

    def test_seed_pass_is_green(self) -> None:
        self.assertEqual(self.judge("FuzzA/seed#0", "FuzzA"), [])

    def test_parent_pass_alone_is_red(self) -> None:
        self.assertIn("ran no seed input", self.judge("FuzzA")[0])


class EventOutputTest(unittest.TestCase):
    """Replaying the log of a failed run must survive any line."""

    def test_non_object_json_lines_are_kept_as_text(self) -> None:
        lines = ["123", "null", '["x"]', '"x"', "not json",
                 json.dumps({"Action": "output", "Output": "boom\n"})]
        self.assertEqual(proofs._event_output(lines, {}),
                         ["123", "null", '["x"]', '"x"', "not json", "boom"])


class UnknownRunnerTest(unittest.TestCase):
    """A runner name nothing registers must not exempt a file from the unit lane."""

    def check_typo(self, *argv: str) -> str:
        repo = Planted(self, {ENV_FILE: SKIPPING, "go/p/a_proof_test.go": PASSING})
        repo.ledger(ENV_FILE, "go/p/a_proof_test.go")
        stderr = io.StringIO()
        with mock.patch.dict(proofs.ENV_GATED_RUNNERS, {ENV_FILE: "planted-env-typo"}), \
                mock.patch.dict(os.environ, GO_ENV), \
                contextlib.redirect_stderr(stderr), \
                contextlib.redirect_stdout(io.StringIO()):
            try:
                status = proofs.main([*argv, "--repo-root", str(repo.root)])
            except SystemExit as error:
                status = error.code
        self.assertNotEqual(status, 0, stderr.getvalue())
        return stderr.getvalue()

    def test_typo_fails_the_unit_runner_closed(self) -> None:
        self.assertIn("unknown runner 'planted-env-typo'", self.check_typo("run"))

    def test_typo_is_not_an_accepted_runner_choice(self) -> None:
        stderr = self.check_typo("check", "--runner", "planted-env-typo", "--test-output", "x")
        self.assertIn("invalid choice", stderr)


class GateScriptTest(unittest.TestCase):
    """The gate script names the fix on failure and keeps the checker's status."""

    def gate(self, body: str) -> subprocess.CompletedProcess:
        repo = Planted(self, {"go/p/a_proof_test.go": body})
        repo.ledger("go/p/a_proof_test.go")
        return subprocess.run(
            ["bash", str(ROOT / "scripts" / "verify" / "non-dsn-proofs.sh")],
            env=dict(GO_ENV, REPO_ROOT=str(repo.root)),
            capture_output=True, text=True, check=False)

    def test_failure_prints_fix(self) -> None:
        proc = self.gate(SKIPPING)
        self.assertEqual(proc.returncode, 1, proc.stdout + proc.stderr)
        self.assertIn("\nFIX: ", proc.stderr)

    def test_success_prints_no_fix(self) -> None:
        proc = self.gate(PASSING)
        self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
        self.assertNotIn("FIX:", proc.stderr)


class EnvGatedRunnerTest(unittest.TestCase):
    """An env-gated runner is checked from its test binary's own output.

    No runner is registered in the real tree today, so the case registers a
    planted one in-process: the same registry the CLI reads, with a proof
    that only passes where its environment is set up.
    """

    RUNNER = "planted-env"

    def run_main(self, root: pathlib.Path, *argv: str) -> tuple[int, str, str]:
        stdout, stderr = io.StringIO(), io.StringIO()
        runners = {self.RUNNER: proofs.Runner("scripts/planted.sh", ".github/workflows/planted.yml")}
        with mock.patch.dict(proofs.RUNNERS, runners), \
                mock.patch.dict(proofs.ENV_GATED_RUNNERS, {ENV_FILE: self.RUNNER}), \
                mock.patch.dict(os.environ, GO_ENV), \
                contextlib.redirect_stderr(stderr), \
                contextlib.redirect_stdout(stdout):
            try:
                status = proofs.main([*argv, "--repo-root", str(root)])
            except SystemExit as error:
                status = error.code if isinstance(error.code, int) else 1
        return status, stdout.getvalue(), stderr.getvalue()

    def check_binary(self, env_value: str) -> tuple[int, str, str]:
        repo = Planted(self, {ENV_FILE: SKIPPING})
        repo.ledger(ENV_FILE)
        binary = repo.root / "env.test"
        subprocess.run(["go", "test", "-c", "-o", str(binary), "./p"],
                       cwd=repo.root / "go", env=GO_ENV, check=True)
        out = subprocess.run(
            [str(binary), "-test.v=test2json", "-test.count=1"],
            env=dict(GO_ENV, ESHU_PLANTED_PROOF=env_value),
            capture_output=True, check=True).stdout
        (repo.root / "out.txt").write_bytes(out)
        return self.run_main(repo.root, "check", "--runner", self.RUNNER,
                             "--test-output", str(repo.root / "out.txt"))

    def test_env_pass_is_green(self) -> None:
        status, stdout, stderr = self.check_binary("1")
        self.assertEqual(status, 0, stdout + stderr)

    def test_env_skip_is_red(self) -> None:
        status, _, stderr = self.check_binary("")
        self.assertNotEqual(status, 0)
        self.assertIn("TestPlantedSkip skipped", stderr)

    def test_unit_runner_leaves_the_env_file_to_its_runner(self) -> None:
        repo = Planted(self, {ENV_FILE: SKIPPING, "go/p/a_proof_test.go": PASSING})
        repo.ledger(ENV_FILE, "go/p/a_proof_test.go")
        status, stdout, stderr = self.run_main(repo.root, "run")
        self.assertEqual(status, 0, stdout + stderr)
        self.assertIn("files=1 tests=1", stdout)

    def test_runner_with_no_declared_file_is_red(self) -> None:
        repo = Planted(self, {"go/p/a_proof_test.go": PASSING})
        repo.ledger("go/p/a_proof_test.go")
        (repo.root / "out.txt").write_text("", encoding="utf-8")
        status, _, _ = self.run_main(repo.root, "check", "--runner", self.RUNNER,
                                     "--test-output", str(repo.root / "out.txt"))
        self.assertNotEqual(status, 0)


class RealTreeWiringTest(unittest.TestCase):
    """The checked-in ledger, runner table and CI wiring agree."""

    def read(self, rel: str) -> str:
        return (ROOT / rel).read_text(encoding="utf-8")

    def test_every_env_gated_file_is_a_declared_entry(self) -> None:
        entries = load_non_dsn_proofs(load_ledger_text(ROOT / "specs/live-tests.v1.yaml"))
        self.assertLessEqual(set(proofs.ENV_GATED_RUNNERS), {path for path, _ in entries})

    def test_unit_lane_runs_the_checker(self) -> None:
        self.assertIn("bash scripts/verify/non-dsn-proofs.sh",
                      self.read(".github/actions/ci-go-core/action.yml"))

    def code(self, rel: str) -> str:
        """Return a script or workflow without its comment lines."""
        return "\n".join(line for line in self.read(rel).splitlines()
                         if not line.lstrip().startswith("#"))

    def test_every_runner_value_is_registered(self) -> None:
        self.assertLessEqual(set(proofs.ENV_GATED_RUNNERS.values()), set(proofs.RUNNERS))

    def test_every_runner_has_a_check_call_site(self) -> None:
        for name in sorted(set(proofs.ENV_GATED_RUNNERS.values())):
            with self.subTest(runner=name):
                runner = proofs.RUNNERS[name]
                script = self.code(runner.script)
                self.assertRegex(script, rf"check --runner {re.escape(name)}(?![\w-])")
                self.assertIn(f"bash {runner.script}", self.code(runner.workflow))

    def test_every_runner_reads_test2json_events(self) -> None:
        for name, runner in sorted(proofs.RUNNERS.items()):
            with self.subTest(runner=name):
                self.assertIn("-test.v=test2json", self.code(runner.script))

    def test_every_runner_workflow_triggers_cover_what_its_check_reads(self) -> None:
        checker = "scripts/lib/non_dsn_proof_events.py"
        helpers = re.findall(r"^from (live_tests_\w+) import", self.read(checker), re.M)
        self.assertTrue(helpers)
        needed = ["specs/live-tests.v1.yaml", checker,
                  *(f"scripts/lib/{module}.py" for module in helpers)]
        for name, runner in sorted(proofs.RUNNERS.items()):
            workflow = self.code(runner.workflow)
            for rel in needed:
                with self.subTest(runner=name, path=rel):
                    self.assertIn(f'- "{rel}"', workflow)

if __name__ == "__main__":
    unittest.main()

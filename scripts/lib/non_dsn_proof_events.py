#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
"""Check that every non_dsn_proofs entry really runs and passes (#12600).

specs/live-tests.v1.yaml declares each *_proof_test.go without a ledger row as
needing no backend (#12585). The static gates cannot prove that, so this module
judges Go JSON test events: every Test and Fuzz function declared in a listed
file must report `pass`, and neither it nor any of its subtests may report
`skip` or `fail`. No event at all fails.

Every entry belongs to one runner. The "unit" runner is the default and runs
`go test -json` itself, with every ESHU_* variable removed so ambient
configuration cannot hide a skip. An env-gated entry is listed in
ENV_GATED_RUNNERS and is judged from the output of the job that sets its
environment up. Both reject a declared test that has no pass event, so moving a
file to a runner that does not run it fails that runner.

Usage:
  non_dsn_proof_events.py run [--repo-root DIR]
  non_dsn_proof_events.py check --runner NAME --test-output FILE [--repo-root DIR]
"""

import argparse
import json
import os
from pathlib import Path
import re
import subprocess
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent))
from live_tests_proof_dsn import _blank_raw, _strip_comments  # noqa: E402
from live_tests_registry import load_ledger_text, load_non_dsn_proofs  # noqa: E402

UNIT_RUNNER = "unit"
# Entries whose tests only run where a job builds their environment. Adding a
# file here moves it out of the unit lane, so its runner must run its tests and
# call `check`. Keep the runner's workflow paths covering the file.
ENV_GATED_RUNNERS = {
    # scripts/prove-ocr-sandbox.sh in .github/workflows/ocr-sandbox-proof.yml.
    "go/internal/collector/document/ocr/tesseract/sandbox_proof_test.go": "ocr-sandbox",
}
# Go treats every top-level TestX or FuzzX (X not lowercase) as a test.
TEST_DECL = re.compile(r"^func[ \t]+((?:Test|Fuzz)(?![a-z])\w*)[ \t]*\(", re.M)
MODULE_DECL = re.compile(r"^module[ \t]+(\S+)", re.M)

# (import path, test name) -> declaring file
Expected = dict[tuple[str, str], str]


def declared_tests(path: Path) -> list[str]:
    """Return the sorted Test and Fuzz names a Go test file declares."""
    source = _blank_raw(_strip_comments(path.read_text(encoding="utf-8")))
    return sorted({name for name in TEST_DECL.findall(source) if name != "TestMain"})


def package_of(root: Path, rel: str) -> tuple[Path, str, str]:
    """Return (module directory, import path, ./relative package) for a file.

    Raises:
      ValueError: The file is missing or sits in no Go module.
    """
    path = root / rel
    if not path.is_file():
        raise ValueError(f"non_dsn_proofs entry names missing file: {rel}")
    for module in path.parents:
        manifest = module / "go.mod"
        if manifest.is_file():
            declared = MODULE_DECL.search(manifest.read_text(encoding="utf-8"))
            if not declared:
                raise ValueError(f"{manifest}: no module line")
            sub = path.parent.relative_to(module).as_posix()
            if sub == ".":
                return module, declared.group(1), "."
            return module, f"{declared.group(1)}/{sub}", f"./{sub}"
        if module == root:
            break
    raise ValueError(f"non_dsn_proofs entry is in no Go module, so nothing runs it: {rel}")


def files_for_runner(root: Path, runner: str) -> list[str]:
    """Return the declared non_dsn_proofs files that belong to runner."""
    text = load_ledger_text(root / "specs/live-tests.v1.yaml")
    return [path for path, _ in load_non_dsn_proofs(text)
            if ENV_GATED_RUNNERS.get(path, UNIT_RUNNER) == runner]


def expected_tests(root: Path, files: list[str]) -> Expected:
    """Map every declared test of files to the file that declares it."""
    expected: Expected = {}
    for rel in files:
        _, package, _ = package_of(root, rel)
        for name in declared_tests(root / rel):
            expected[(package, name)] = rel
    return expected


def judge(expected: Expected, lines: list[str]) -> list[str]:
    """Return one error per expected test the events do not prove passed.

    Args:
      expected: Tests that must pass.
      lines: Raw `go test -json` or `go tool test2json` output lines. Lines
        that are not JSON events are ignored; they cannot prove a pass.

    Returns:
      Errors, empty when every expected test passed and none of them, nor any
      of their subtests, skipped or failed.
    """
    passed: set[tuple[str, str]] = set()
    flagged: set[tuple[str, str]] = set()
    errors: list[str] = []
    for line in lines:
        try:
            event = json.loads(line)
        except ValueError:
            continue
        if not isinstance(event, dict):
            continue
        action = event.get("Action")
        package, test = event.get("Package", ""), event.get("Test", "")
        key = (package, test.split("/", 1)[0])
        if key not in expected:
            continue
        if action == "pass" and test == key[1]:
            passed.add(key)
        elif action in ("skip", "fail"):
            verb = "skipped" if action == "skip" else "failed"
            flagged.add(key)
            errors.append(f"{expected[key]}: {test} {verb} in {package}")
    for key, rel in sorted(expected.items()):
        if key not in passed | flagged:
            errors.append(f"{rel}: {key[1]} has no pass event in {key[0]}")
    return errors


def _event_output(lines: list[str], expected: Expected) -> list[str]:
    """Return the log text of expected tests and packages, for a failed run."""
    names = {name for _, name in expected}
    text = []
    for line in lines:
        try:
            event = json.loads(line)
        except ValueError:
            text.append(line)
            continue
        test = event.get("Test", "")
        if "Output" in event and (not test or test.split("/", 1)[0] in names):
            text.append(event["Output"].rstrip("\n"))
    return text


def _report(runner: str, files: list[str], expected: Expected,
            errors: list[str], lines: list[str]) -> int:
    """Print the verdict and return the exit status."""
    if errors:
        print("\n".join(_event_output(lines, expected)), file=sys.stderr)
        for error in errors:
            print(f"non-dsn-proofs: FAIL: {error}", file=sys.stderr)
        print("non-dsn-proofs: a non_dsn_proofs entry must run and pass where its "
              "runner runs it; if it needs a backend, give it a ledger row instead "
              "(specs/live-tests.v1.yaml)", file=sys.stderr)
        return 1
    print(f"non-dsn-proofs: PASS runner={runner} files={len(files)} tests={len(expected)}")
    return 0


def run_unit(root: Path) -> int:
    """Run the unit runner's declared tests with `go test -json` and judge them."""
    files = files_for_runner(root, UNIT_RUNNER)
    expected = expected_tests(root, files)
    modules: dict[Path, tuple[set[str], set[str]]] = {}
    for rel in files:
        module, package, relative = package_of(root, rel)
        packages, names = modules.setdefault(module, (set(), set()))
        tests = {name for pkg, name in expected if pkg == package}
        if tests:
            packages.add(relative)
            names.update(tests)
    env = {key: value for key, value in os.environ.items() if not key.startswith("ESHU_")}
    lines: list[str] = []
    status = 0
    for module, (packages, names) in sorted(modules.items()):
        if not packages:
            continue
        pattern = "^(" + "|".join(sorted(names)) + ")$"
        print(f"non-dsn-proofs: go test in {module.relative_to(root)}: "
              f"{len(packages)} package(s), {len(names)} test name(s)", flush=True)
        proc = subprocess.run(
            ["go", "test", "-json", "-count=1", "-run", pattern, *sorted(packages)],
            cwd=module, env=env, stdout=subprocess.PIPE, check=False,
            encoding="utf-8", errors="replace")
        lines.extend(proc.stdout.splitlines())
        status = status or proc.returncode
    errors = judge(expected, lines)
    if status and not errors:
        errors = [f"go test exited {status}"]
    return _report(UNIT_RUNNER, files, expected, errors, lines)


def check_output(root: Path, runner: str, output: Path) -> int:
    """Judge an env-gated runner from its test binary's -test.v=test2json output."""
    files = files_for_runner(root, runner)
    expected = expected_tests(root, files)
    packages = {package for package, _ in expected}
    if len(packages) != 1:
        raise ValueError(
            f"runner {runner} must cover declared tests of exactly one package, "
            f"found {len(packages)}")
    proc = subprocess.run(
        ["go", "tool", "test2json", "-p", packages.pop()],
        input=output.read_bytes(), stdout=subprocess.PIPE, check=True)
    lines = proc.stdout.decode("utf-8", "replace").splitlines()
    return _report(runner, files, expected, judge(expected, lines), lines)


def main(argv: list[str]) -> int:
    """Parse arguments and run one runner's check."""
    default_root = Path(__file__).resolve().parents[2]
    parser = argparse.ArgumentParser(description=__doc__.split("\n", 1)[0])
    commands = parser.add_subparsers(dest="command", required=True)
    run = commands.add_parser("run")
    check = commands.add_parser("check")
    check.add_argument("--runner", required=True,
                       choices=sorted(set(ENV_GATED_RUNNERS.values())))
    check.add_argument("--test-output", required=True, type=Path)
    for command in (run, check):
        command.add_argument("--repo-root", type=Path, default=default_root)
    args = parser.parse_args(argv)
    root = args.repo_root.resolve()
    try:
        if args.command == "run":
            return run_unit(root)
        return check_output(root, args.runner, args.test_output)
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        print(f"non-dsn-proofs: FAIL: {error}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))

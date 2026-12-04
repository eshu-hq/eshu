#!/usr/bin/env python3
"""Fail-closed test2json accounting for the live runner's package lanes.

Two lanes share the accounting: ``coreserve`` (the go/coreserve live
consumer tests) and ``admin-mutation`` (core's admin mutation
least-privilege proofs). The expected set of a lane is every
``func Test...Live(`` declared in its package's top-level ``*_test.go``
files, so a new DSN-gated live test joins the gate by its name alone. The
scan is recursive and fails closed on a Live test in a subdirectory, because
the runner only executes the top-level package. A run passes only when each
expected test has exactly one pass event, no test or subtest anywhere in the
package skipped or failed, and the package itself passed. When a run fails,
``failure-output`` replays the failed and unfinished tests' own output (and
the package's), never the passing tests'.
"""

import json
import pathlib
import re
import sys
import typing

MODULE_PACKAGE = "github.com/eshu-hq/eshu/go/coreserve"


class Lane(typing.NamedTuple):
    """One package the runner executes and accounts.

    Attributes:
        package: The Go import path whose package terminal must pass.
        failure: The stderr prefix of a failed accounting.
    """

    package: str
    failure: str


LANES = {
    "coreserve": Lane(MODULE_PACKAGE, "coreserve live consumer failed"),
    "admin-mutation": Lane(
        "github.com/eshu-hq/eshu/go/internal/core/admin/mutation",
        "admin mutation live proofs failed",
    ),
}
_LIVE_TEST = re.compile(r"^func (Test\w*Live)\(", re.M)
_TERMINAL = frozenset({"pass", "fail", "skip"})


def expected_live_tests(package_dir: pathlib.Path) -> list[str]:
    """Returns the sorted Test*Live names declared in package_dir.

    The scan is recursive so no Live test hides in a subdirectory, but the
    runner only executes the top-level package. A Live test anywhere else
    would never run, so it is refused instead of counted.

    Args:
        package_dir: The lane's package directory.

    Returns:
        The sorted, de-duplicated live test names.

    Raises:
        OSError: A test source cannot be read.
        ValueError: A Test*Live function is declared outside package_dir
            itself, where the runner never executes it.
    """
    names: set[str] = set()
    unreachable: list[str] = []
    for path in sorted(package_dir.rglob("*_test.go")):
        found = _LIVE_TEST.findall(path.read_text(encoding="utf-8"))
        if path.parent == package_dir:
            names.update(found)
        else:
            unreachable.extend(f"{path.relative_to(package_dir)}: {name}" for name in found)
    if unreachable:
        raise ValueError(
            "Test*Live declared outside the top-level package, where the runner "
            "(top-level package only) never executes it: " + "; ".join(unreachable)
        )
    return sorted(names)


def _lane_inventory(package_dir: pathlib.Path, lane: str) -> list[str] | None:
    """Returns the lane's non-empty expected set, or None after reporting why."""
    try:
        names = expected_live_tests(package_dir)
    except (OSError, ValueError) as error:
        print(f"{lane} live inventory invalid: {error}", file=sys.stderr)
        return None
    if not names:
        print(f"{lane} live inventory is empty: no func Test*Live in the package", file=sys.stderr)
        return None
    return names


def verify_events(events_path: pathlib.Path, package_dir: pathlib.Path, lane: str = "coreserve") -> int:
    """Checks one ``go test -json`` stream against the expected live set.

    Args:
        events_path: The test2json event stream of the package run.
        package_dir: The lane's package directory.
        lane: A key of LANES naming the package the stream must come from.

    Returns:
        0 when every live test passed exactly once with no skip or fail
        anywhere in the run, 1 otherwise.
    """
    package = LANES[lane].package
    expected = _lane_inventory(package_dir, lane)
    if expected is None:
        return 1
    passes = {name: 0 for name in expected}
    skipped: list[str] = []
    failed: list[str] = []
    packages: list[str] = []
    number = 0
    try:
        with events_path.open(encoding="utf-8") as stream:
            for number, line in enumerate(stream, start=1):
                event = json.loads(line)
                if not isinstance(event, dict):
                    raise ValueError("event is not a JSON object")
                action = event.get("Action")
                test = event.get("Test")
                if action not in _TERMINAL:
                    continue
                if not test:
                    packages.append(f"{event.get('Package')}:{action}")
                elif action == "skip":
                    skipped.append(test)
                elif action == "fail":
                    failed.append(test)
                elif test in passes:
                    passes[test] += 1
    except (OSError, ValueError) as error:
        print(f"{lane} live events invalid at line {number}: {error}", file=sys.stderr)
        return 1
    bad = [f"{name}: pass events={count}, want 1" for name, count in passes.items() if count != 1]
    bad.extend(f"{name}: skipped" for name in skipped)
    bad.extend(f"{name}: failed" for name in failed)
    if packages != [f"{package}:pass"]:
        bad.append(f"package terminals={packages}, want [{package}:pass]")
    if bad:
        print(f"{LANES[lane].failure}: " + "; ".join(bad), file=sys.stderr)
        return 1
    print(f"{len(expected)}/{len(expected)}")
    return 0


# Bounds on the failure replay, so one chatty failing test cannot flood the
# CI log: the first lines are kept, each cut to the width.
_FAILURE_LINE_LIMIT = 400
_FAILURE_LINE_WIDTH = 500


def failure_output(events_path: pathlib.Path) -> int:
    """Prints the output of every failed or unfinished test in a stream.

    A failed test is one with a ``fail`` event, subtests included; an
    unfinished test started and never reached a terminal event (a panic or
    the test timeout). The package's own output follows, since a build
    failure or a panic lands there. Passing tests' output is never printed.
    Malformed lines are counted and skipped so a broken stream still shows
    what it can.

    Args:
        events_path: The test2json event stream of the package run.

    Returns:
        0 after printing, 1 when the stream cannot be read.
    """
    outputs: dict[str, list[str]] = {}
    started: list[str] = []
    finished: set[str] = set()
    failed: list[str] = []
    malformed = 0
    try:
        with events_path.open(encoding="utf-8") as stream:
            for line in stream:
                try:
                    event = json.loads(line)
                except ValueError:
                    malformed += 1
                    continue
                if not isinstance(event, dict):
                    malformed += 1
                    continue
                action = event.get("Action")
                test = event.get("Test") or ""
                if action == "run" and test and test not in started:
                    started.append(test)
                elif action == "output":
                    outputs.setdefault(test, []).append(str(event.get("Output", "")))
                elif action in _TERMINAL and test:
                    finished.add(test)
                    if action == "fail" and test not in failed:
                        failed.append(test)
    except OSError as error:
        print(f"live events unreadable: {error}", file=sys.stderr)
        return 1
    sections = [(f"failed test {name}", name) for name in failed]
    sections.extend((f"unfinished test {name}", name) for name in started if name not in finished)
    sections.append(("package output", ""))
    lines: list[str] = []
    for title, name in sections:
        body = "".join(outputs.get(name, [])).splitlines()
        if body:
            lines.append(f"=== {title}")
            lines.extend(text[:_FAILURE_LINE_WIDTH] for text in body)
    if malformed:
        lines.append(f"=== {malformed} malformed event lines skipped")
    for text in lines[:_FAILURE_LINE_LIMIT]:
        print(text)
    if len(lines) > _FAILURE_LINE_LIMIT:
        print(f"=== {len(lines) - _FAILURE_LINE_LIMIT} more lines withheld; the full stream is the go test -json events")
    return 0


def main() -> int:
    """Exposes the inventory and event checks to the shell runner."""
    args = sys.argv[1:]
    if args[:1] == ["expected"] and len(args) in (2, 3) and (len(args) == 2 or args[2] in LANES):
        names = _lane_inventory(pathlib.Path(args[1]), args[2] if len(args) == 3 else "coreserve")
        if names is None:
            return 1
        print("\n".join(names))
        return 0
    if args[:1] == ["verify-events"] and len(args) in (3, 4) and (len(args) == 3 or args[3] in LANES):
        lane = args[3] if len(args) == 4 else "coreserve"
        return verify_events(pathlib.Path(args[1]), pathlib.Path(args[2]), lane)
    if args[:1] == ["failure-output"] and len(args) == 2:
        return failure_output(pathlib.Path(args[1]))
    print(
        "usage: coreserve_live_consumer.py expected PACKAGE_DIR [LANE] "
        "| verify-events JSONL PACKAGE_DIR [LANE] | failure-output JSONL; "
        "LANE is one of " + ", ".join(sorted(LANES)),
        file=sys.stderr,
    )
    return 2


if __name__ == "__main__":
    sys.exit(main())

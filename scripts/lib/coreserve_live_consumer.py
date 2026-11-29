#!/usr/bin/env python3
"""Fail-closed test2json accounting for the go/coreserve live consumer lane.

The expected set is every ``func Test...Live(`` declared in the package's
top-level ``*_test.go`` files, so a new DSN-gated live test joins the gate by
its name alone. A run passes only when each expected test has exactly one
pass event, no test or subtest anywhere in the package skipped or failed, and
the package itself passed.
"""

import json
import pathlib
import re
import sys

MODULE_PACKAGE = "github.com/eshu-hq/eshu/go/coreserve"
_LIVE_TEST = re.compile(r"^func (Test\w*Live)\(", re.M)
_TERMINAL = frozenset({"pass", "fail", "skip"})


def expected_live_tests(package_dir: pathlib.Path) -> list[str]:
    """Returns the sorted Test*Live names declared in package_dir.

    Args:
        package_dir: The go/coreserve package directory.

    Returns:
        The sorted, de-duplicated live test names.

    Raises:
        OSError: A test source cannot be read.
    """
    names: set[str] = set()
    for path in sorted(package_dir.glob("*_test.go")):
        names.update(_LIVE_TEST.findall(path.read_text(encoding="utf-8")))
    return sorted(names)


def verify_events(events_path: pathlib.Path, package_dir: pathlib.Path) -> int:
    """Checks one ``go test -json`` stream against the expected live set.

    Args:
        events_path: The test2json event stream of the package run.
        package_dir: The go/coreserve package directory.

    Returns:
        0 when every live test passed exactly once with no skip or fail
        anywhere in the run, 1 otherwise.
    """
    try:
        expected = expected_live_tests(package_dir)
    except OSError as error:
        print(f"coreserve live inventory unreadable: {error}", file=sys.stderr)
        return 1
    if not expected:
        print("coreserve live inventory is empty: no func Test*Live in the package", file=sys.stderr)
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
        print(f"coreserve live events invalid at line {number}: {error}", file=sys.stderr)
        return 1
    bad = [f"{name}: pass events={count}, want 1" for name, count in passes.items() if count != 1]
    bad.extend(f"{name}: skipped" for name in skipped)
    bad.extend(f"{name}: failed" for name in failed)
    if packages != [f"{MODULE_PACKAGE}:pass"]:
        bad.append(f"package terminals={packages}, want [{MODULE_PACKAGE}:pass]")
    if bad:
        print("coreserve live consumer failed: " + "; ".join(bad), file=sys.stderr)
        return 1
    print(f"{len(expected)}/{len(expected)}")
    return 0


def main() -> int:
    """Exposes the inventory and event checks to the shell runner."""
    if len(sys.argv) == 3 and sys.argv[1] == "expected":
        try:
            names = expected_live_tests(pathlib.Path(sys.argv[2]))
        except OSError as error:
            print(f"coreserve live inventory unreadable: {error}", file=sys.stderr)
            return 1
        if not names:
            print("coreserve live inventory is empty: no func Test*Live in the package", file=sys.stderr)
            return 1
        print("\n".join(names))
        return 0
    if len(sys.argv) == 4 and sys.argv[1] == "verify-events":
        return verify_events(pathlib.Path(sys.argv[2]), pathlib.Path(sys.argv[3]))
    print(
        "usage: coreserve_live_consumer.py expected PACKAGE_DIR "
        "| verify-events JSONL PACKAGE_DIR",
        file=sys.stderr,
    )
    return 2


if __name__ == "__main__":
    sys.exit(main())

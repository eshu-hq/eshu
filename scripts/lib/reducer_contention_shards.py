#!/usr/bin/env python3
"""Partition the storage/postgres contention suite into balanced CI shards.

#11696: the reducer contention gate runs the storage/postgres live proofs as
parallel jobs, one `go test -run` per job. Two jobs could not absorb the 1.7x
runner-speed spread (the same tests took 690 s on a fast runner and 1158.6 s on
a slow one against a 1200 s step cap), and #11867/#11868 added the uniform-hot
drain acceptance proofs, so the suite is four shards.

The single source of truth is `reducer_contention_shards.json`. It lists every
`-run` alternative with its measured seconds (the slowest observed per test,
summed over the tests the alternative selects) and the shard that runs it. The
workflow filters are that file rendered: `--write` regenerates them, and
`reducer_contention_events.py` refuses any drift, any shard whose seconds pass
the budget share of its step timeout, and any step timeout that differs from
the file's. The partition rule is deterministic:

1. Alternatives that select a common enrolled test form one group, because
   splitting them would run that test in two shards.
2. Groups sort by seconds descending (ties by pattern text) and each goes to
   the shard with the least seconds so far (ties by shard index):
   longest-processing-time-first, a 4/3-optimal greedy bin packing.
3. Inside a shard, alternatives sort by pattern text.

The result is a pure function of the set of (pattern, seconds) rows, so a
second `--rebalance` changes no byte.

`--rebalance` applies the rule to the file's alternatives and `--write`
renders the workflow. Adding a proof means appending an alternative with its
seconds, then running both. Run from the repository root:

    python3 scripts/lib/reducer_contention_shards.py --rebalance --write
    python3 scripts/lib/reducer_contention_shards.py --write   # render only
"""

import argparse
import json
from pathlib import Path
import re
import sys

SHARD_FILE = Path(__file__).with_name("reducer_contention_shards.json")
WORKFLOW = Path(".github/workflows/reducer-contention-gate.yml")
INVENTORY = Path(__file__).with_name("reducer_contention_inventory.json")
PACKAGE = "github.com/eshu-hq/eshu/go/internal/storage/postgres"
RUN_FLAG = re.compile(r"(?<=-run ')[^']+(?=')")
SELECT_FLAG = re.compile(r"(?<=--select ')[^']+(?=')")
TIMEOUT_FLAG = re.compile(r"(?<=-timeout )[0-9]+(?=s )")


def split_alternatives(expression: str) -> list[str]:
    """Split a `^(a|b|c)` filter into its top-level alternatives."""
    if not (expression.startswith("^(") and expression.endswith(")")):
        raise ValueError(f"filter is not of the form ^(...): {expression[:40]}")
    depth = 0
    current = ""
    alternatives: list[str] = []
    for char in expression[2:-1]:
        depth += char == "("
        depth -= char == ")"
        if depth < 0:
            raise ValueError("unbalanced group in filter")
        if char == "|" and depth == 0:
            alternatives.append(current)
            current = ""
        else:
            current += char
    if depth != 0:
        raise ValueError("unbalanced group in filter")
    alternatives.append(current)
    return alternatives


def render_filter(patterns: list[str]) -> str:
    """Return the `-run` and `--select` expression for one shard."""
    return "^(" + "|".join(patterns) + ")"


def load_shards(path: Path = SHARD_FILE) -> dict:
    """Read the reviewed shard file."""
    data = json.loads(path.read_text(encoding="utf-8"))
    if not isinstance(data.get("shards"), list) or not data["shards"]:
        raise ValueError("shard file needs a nonempty shards list")
    return data


def dump_shards(data: dict) -> str:
    """Serialize the shard file with one alternative per line, deterministically."""
    head = {key: value for key, value in data.items() if key != "shards"}
    lines = ["{"]
    for key, value in head.items():
        lines.append(f"  {json.dumps(key)}: {json.dumps(value)},")
    lines.append('  "shards": [')
    for number, shard in enumerate(data["shards"]):
        lines.append("    {")
        for key, value in shard.items():
            if key != "alternatives":
                lines.append(f"      {json.dumps(key)}: {json.dumps(value)},")
        lines.append('      "alternatives": [')
        alts = [f"        {json.dumps(alt)}" for alt in shard["alternatives"]]
        lines.append(",\n".join(alts))
        lines.append("      ]")
        lines.append("    }" + ("," if number + 1 < len(data["shards"]) else ""))
    lines += ["  ]", "}", ""]
    return "\n".join(lines)


def shard_seconds(shard: dict) -> float:
    """Return the measured seconds a shard's alternatives sum to."""
    return round(sum(alt["seconds"] for alt in shard["alternatives"]), 1)


def overlap_groups(patterns: list[str], test_names: list[str]) -> list[list[int]]:
    """Group alternative indexes that select a common test name."""
    parent = list(range(len(patterns)))

    def find(index: int) -> int:
        while parent[index] != index:
            parent[index] = parent[parent[index]]
            index = parent[index]
        return index

    compiled = [re.compile("^(?:" + pattern + ")") for pattern in patterns]
    for name in test_names:
        hits = [i for i, rx in enumerate(compiled) if rx.search(name)]
        for other in hits[1:]:
            parent[find(other)] = find(hits[0])
    groups: dict[int, list[int]] = {}
    for index in range(len(patterns)):
        groups.setdefault(find(index), []).append(index)
    return sorted(groups.values(), key=min)


def partition(seconds: list[float], groups: list[list[int]], count: int) -> list[list[int]]:
    """Assign alternative groups to `count` shards, longest first onto the lightest."""
    weight = lambda group: sum(seconds[i] for i in group)  # noqa: E731
    shards: list[list[int]] = [[] for _ in range(count)]
    totals = [0.0] * count
    for group in sorted(groups, key=lambda g: (-weight(g), min(g))):
        target = min(range(count), key=lambda s: (totals[s], s))
        shards[target].extend(group)
        totals[target] += weight(group)
    return [sorted(shard) for shard in shards]


def rebalance(data: dict, test_names: list[str]) -> dict:
    """Return the shard file with its alternatives repartitioned by the rule."""
    alts = sorted(
        (alt for shard in data["shards"] for alt in shard["alternatives"]),
        key=lambda alt: alt["pattern"],
    )
    patterns = [alt["pattern"] for alt in alts]
    if len(set(patterns)) != len(patterns):
        raise ValueError("duplicate shard alternative")
    groups = overlap_groups(patterns, test_names)
    placed = partition([alt["seconds"] for alt in alts], groups, len(data["shards"]))
    result = json.loads(json.dumps(data))
    for shard, indexes in zip(result["shards"], placed):
        shard["alternatives"] = [alts[i] for i in indexes]
    return result


def step_block(workflow: str, step: str) -> re.Match[str]:
    """Locate one named workflow step's text."""
    pattern = re.compile(
        rf"(?ms)^      - name: {re.escape(step)}\n.*?(?=^      - name: |^  [A-Za-z][\w-]*:\n|\Z)"
    )
    matches = list(pattern.finditer(workflow))
    if len(matches) != 1:
        raise ValueError(f"expected one workflow step named {step}, found {len(matches)}")
    return matches[0]


def rewrite_workflow(workflow: str, data: dict) -> str:
    """Render every shard's filter and timeout into its workflow step."""
    for shard in data["shards"]:
        match = step_block(workflow, shard["step"])
        block = match.group(0)
        filter_text = render_filter([alt["pattern"] for alt in shard["alternatives"]])
        for flag in (RUN_FLAG, SELECT_FLAG):
            if len(flag.findall(block)) != 1:
                raise ValueError(f"step {shard['step']} needs one {flag.pattern} filter")
            block = flag.sub(lambda _: filter_text, block, count=1)
        block = TIMEOUT_FLAG.sub(lambda _: str(data["timeout_seconds"]), block, count=1)
        workflow = workflow[: match.start()] + block + workflow[match.end():]
    return workflow


def inventory_tests(root: Path) -> list[str]:
    """Return every enrolled storage/postgres test name."""
    inventory = json.loads((root / "scripts/lib" / INVENTORY.name).read_text())
    return sorted(
        name
        for row in inventory.values()
        if row["package"] == PACKAGE
        for name in row["tests"]
    )


def main() -> int:
    """Rebalance the shard file and or render it into the workflow."""
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--repo-root", type=Path, default=Path(__file__).resolve().parents[2])
    parser.add_argument("--rebalance", action="store_true", help="repartition the shard file")
    parser.add_argument("--write", action="store_true", help="render the workflow filters")
    args = parser.parse_args()
    if not (args.rebalance or args.write):
        parser.error("pass --rebalance, --write, or both")
    data = load_shards()
    if args.rebalance:
        data = rebalance(data, inventory_tests(args.repo_root))
        SHARD_FILE.write_text(dump_shards(data), encoding="utf-8")
    if args.write:
        path = args.repo_root / WORKFLOW
        path.write_text(rewrite_workflow(path.read_text(encoding="utf-8"), data), encoding="utf-8")
    for shard in data["shards"]:
        print(f"{shard['step']}: {len(shard['alternatives'])} alternatives, {shard_seconds(shard)} s")
    return 0


if __name__ == "__main__":
    sys.exit(main())

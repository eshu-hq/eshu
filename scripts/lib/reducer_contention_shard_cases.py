"""Cases for the four-shard partition of the reducer contention gate (#11696, #11867)."""

import copy
import json
from pathlib import Path
import unittest


def build(events, shards):
    """Return the TestCase bound to the loaded events and shards modules."""

    repo = Path(__file__).resolve().parents[2]

    class ShardPartitionTest(unittest.TestCase):
        """The storage/postgres suite is partitioned by measured seconds, not by hand."""

        def test_split_alternatives_respects_nested_groups(self) -> None:
            """A `|` inside a group does not split; only top-level alternatives do."""
            self.assertEqual(
                shards.split_alternatives("^(TestA|TestB(One|Two)[A-Za-z]*Live|TestC)"),
                ["TestA", "TestB(One|Two)[A-Za-z]*Live", "TestC"],
            )
            with self.assertRaises(ValueError):
                shards.split_alternatives("TestA|TestB")

        def test_partition_is_deterministic_and_balanced(self) -> None:
            """LPT over measured seconds: same bytes twice, and the heaviest shard is tight."""
            seconds = [90.0, 80.0, 70.0, 60.0, 50.0, 40.0, 30.0, 20.0, 10.0]
            first = shards.partition(seconds, [[i] for i in range(9)], 3)
            self.assertEqual(first, shards.partition(seconds, [[i] for i in range(9)], 3))
            totals = [sum(seconds[i] for i in shard) for shard in first]
            self.assertEqual(sorted(i for shard in first for i in shard), list(range(9)))
            # LPT is within 4/3 of the optimum, which is at least total / shards.
            self.assertLessEqual(max(totals), sum(seconds) / 3 * 4 / 3)

        def test_alternatives_sharing_a_test_stay_in_one_shard(self) -> None:
            """Two alternatives that select one test would run it twice if split."""
            patterns = ["TestFoo", "TestFooBar", "TestOther"]
            groups = shards.overlap_groups(
                patterns, ["TestFooBarLive", "TestOtherLive", "TestFooLive"]
            )
            self.assertEqual(sorted(sorted(group) for group in groups), [[0, 1], [2]])
            placed = shards.partition([5.0, 5.0, 100.0], groups, 2)
            self.assertTrue(any({0, 1} <= set(shard) for shard in placed))

        def test_rebalance_is_a_fixed_point_of_the_committed_file(self) -> None:
            """Rebalancing the committed file changes nothing, so it is deterministic."""
            data = shards.load_shards()
            names = shards.inventory_tests(repo)
            once = shards.rebalance(data, names)
            self.assertEqual(once, data)
            self.assertEqual(shards.dump_shards(once), shards.SHARD_FILE.read_text())
            self.assertEqual(shards.rebalance(once, names), once)

        def test_real_workflow_matches_the_shard_source(self) -> None:
            """GREEN: the committed workflow filters are the shard file rendered."""
            data = shards.load_shards()
            self.assertEqual(len(data["shards"]), 4)
            events.verify_shards(repo, events.load_inventory())

        def test_rewrite_is_idempotent_on_the_real_workflow(self) -> None:
            """Regenerating the workflow from the shard file changes no byte."""
            data = shards.load_shards()
            original = (repo / events.WORKFLOW).read_text()
            self.assertEqual(shards.rewrite_workflow(original, data), original)

        def test_budget_covers_every_shard(self) -> None:
            """Each shard's measured sum stays within the budget share of its timeout."""
            data = shards.load_shards()
            limit = data["budget_fraction"] * data["timeout_seconds"]
            for shard in data["shards"]:
                self.assertLessEqual(shards.shard_seconds(shard), limit, shard["step"])

        def check(self, mutate_data, expected: str) -> None:
            """Apply mutate_data to the shard file and require verify_shards to refuse."""
            data = copy.deepcopy(shards.load_shards())
            mutate_data(data)
            with self.assertRaisesRegex(ValueError, expected):
                events.verify_shards(repo, events.load_inventory(), data)

        def test_a_stale_alternative_is_refused(self) -> None:
            """RED: an alternative matching zero root storage/postgres Go tests fails closed."""

            def add_stale(data: dict) -> None:
                data["shards"][0]["alternatives"].append({"pattern": "TestNonExistentStaleProofLive", "seconds": 1.0})

            self.check(add_stale, "stale shard alternative")

        def test_a_shard_selecting_zero_inventory_tests_is_refused(self) -> None:
            """RED: a shard with no inventory tests would fail events verification in CI."""

            def empty_shard(data: dict) -> None:
                pat = "TestDeferredBackfillPublishesOncePerPartitionAcrossBatches"
                for shard in data["shards"]:
                    shard["alternatives"] = [a for a in shard["alternatives"] if a["pattern"] != pat]
                data["shards"][0]["alternatives"] = [{"pattern": pat, "seconds": 0.2}]

            self.check(empty_shard, "selects zero enrolled inventory tests")

        def test_a_stale_extra_pattern_is_refused(self) -> None:
            """RED: a stale STEP_EXTRA_PATTERNS test name fails closed."""
            bad = dict(shards.STEP_EXTRA_PATTERNS)
            bad["Run shared intents package proofs"] = (
                *bad["Run shared intents package proofs"],
                "TestNonExistentRelocatedExtraProofLive",
            )
            with self.assertRaisesRegex(ValueError, "stale STEP_EXTRA_PATTERNS"):
                shards.verify_step_extra_patterns(repo, extra_patterns=bad)

        def test_a_shard_over_budget_is_refused(self) -> None:
            """RED: a shard whose measured sum passes the budget share must be rebalanced."""

            def inflate(data: dict) -> None:
                data["shards"][0]["alternatives"][0]["seconds"] = 10_000.0

            self.check(inflate, "exceeds the budget")

        def test_timeout_mismatch_is_refused(self) -> None:
            """RED: the workflow -timeout is the shard file's, not a hand-edited cap."""
            self.check(
                lambda data: data.__setitem__("timeout_seconds", data["timeout_seconds"] - 1),
                "drifts from the shard file|exceeds the budget",
            )

        def test_shard_file_is_valid_json_with_unique_alternatives(self) -> None:
            """No pattern may appear twice across the shards."""
            data = json.loads(shards.SHARD_FILE.read_text())
            patterns = [a["pattern"] for s in data["shards"] for a in s["alternatives"]]
            self.assertEqual(len(patterns), len(set(patterns)))

    return ShardPartitionTest

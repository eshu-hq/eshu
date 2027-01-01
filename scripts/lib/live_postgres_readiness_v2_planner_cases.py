"""Seeded brute-force equivalence cases for the v2 spread-fallback planner."""

from __future__ import annotations

import itertools
import random
import unittest
from collections.abc import Callable

import live_postgres_readiness_v2_planner as planner


def _bruteforce_spread(
        count: int, shards: int, cap: int, cost: Callable[[int, int], int],
) -> list[int] | None:
    """Return the exact lexicographic spread-legal optimum or None."""
    best: tuple[int, int, int, tuple[int, ...]] | None = None
    for cuts in itertools.combinations(range(1, count), shards - 1):
        bounds = (0, *cuts, count)
        values = [cost(low, high) for low, high in zip(bounds, bounds[1:])]
        if max(values) <= cap and planner._spread_ok(values, shards):
            key = (-min(values), max(values),
                   sum(value * value for value in values), bounds)
            if best is None or key < best:
                best = key
    return list(best[3]) if best is not None else None


class V2PlannerEquivalenceTest(unittest.TestCase):
    """Pin exact_bounds_spread against exhaustive brute force across shapes."""

    def _assert_matches_bruteforce(
            self, count: int, shards: int, cap: int,
            cost: Callable[[int, int], int], label: str,
    ) -> bool:
        expected = _bruteforce_spread(count, shards, cap, cost)
        if expected is None:
            with self.assertRaises(ValueError, msg=label):
                planner.exact_bounds_spread(count, shards, cap, cost)
            return False
        actual = planner.exact_bounds_spread(count, shards, cap, cost)
        self.assertEqual(actual, expected, label)
        return True

    def test_seeded_mixed_and_nonmonotone_instances_match_bruteforce(self) -> None:
        """Compare exact_bounds_spread against brute force on 800 seeded tables.

        Covers additive prefix sums, arbitrary non-monotone interval cost
        tables, zero-cost intervals, and tight caps across 2 to 4 shards so
        dropping the _spread_ok guard or skipping binary refinement in the
        floor DP fails closed.
        """
        rng = random.Random(13647)
        feasible_count = 0
        fallback_count = 0
        for trial in range(800):
            count = rng.randint(4, 8)
            shards = rng.randint(2, min(4, count))
            mode = trial % 4
            if mode == 0:
                table = {
                    (low, high): rng.randint(0, 14)
                    for low in range(count)
                    for high in range(low + 1, count + 1)
                }
                cost = lambda low, high, tbl=table: tbl[(low, high)]
                cap = rng.randint(8, 20)
            elif mode == 1:
                items = [rng.randint(0, 6) for _ in range(count)]
                cost = lambda low, high, arr=items: sum(arr[low:high])
                cap = rng.randint(6, 20)
            elif mode == 2:
                # Near-uniform tie-heavy values to exercise lexicographic ties
                # and binary floor refinement.
                items = [rng.choice((0, 3, 4, 5, 8)) for _ in range(count)]
                cost = lambda low, high, arr=items: sum(arr[low:high])
                cap = rng.randint(8, 22)
            else:
                # Sparse zero-cost intervals on non-monotone tables.
                table = {
                    (low, high): (0 if rng.random() < 0.35 else rng.randint(4, 16))
                    for low in range(count)
                    for high in range(low + 1, count + 1)
                }
                cost = lambda low, high, tbl=table: tbl[(low, high)]
                cap = rng.randint(10, 22)
            if self._assert_matches_bruteforce(
                    count, shards, cap, cost, f"trial={trial} mode={mode}"):
                feasible_count += 1
                primary = planner.exact_bounds(count, shards, cap, cost)
                primary_vals = [cost(low, high)
                                for low, high in zip(primary, primary[1:])]
                if not planner._spread_ok(primary_vals, shards):
                    fallback_count += 1
        self.assertGreaterEqual(feasible_count, 150)
        self.assertGreaterEqual(fallback_count, 15)

    def test_binary_refinement_recovers_exact_floor_inside_exponential_gap(self) -> None:
        """Pin binary refinement when optimal floor lies between backoff steps."""
        # Primary exact_bounds picks [0, 1, 5] (28, 40 -> fails spread).
        # Backoff steps down from 28 (27, 26, 24, 20, 12, 0) and first passes
        # at lo=0 ([0, 3, 5] with 7, 9); binary refinement over [1..11]
        # recovers the true optimal floor 9 ([0, 4, 5] with 9, 9).
        table = {
            (0, 1): 28, (0, 2): 24, (0, 3): 7, (0, 4): 9, (0, 5): 27,
            (1, 2): 1, (1, 3): 20, (1, 4): 1, (1, 5): 40,
            (2, 3): 38, (2, 4): 29, (2, 5): 0,
            (3, 4): 37, (3, 5): 9, (4, 5): 9,
        }
        cost = lambda low, high: table[(low, high)]
        self.assertTrue(self._assert_matches_bruteforce(
            5, 2, 40, cost, "binary-refinement-gap"))
        self.assertEqual(planner.exact_bounds_spread(5, 2, 40, cost), [0, 4, 5])


if __name__ == "__main__":
    unittest.main()

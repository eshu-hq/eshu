"""Exact guard-constrained lexicographic cuts for row-aware readiness costs."""

from __future__ import annotations

from collections.abc import Callable

_SPREAD_PERCENT = 15
_SPREAD_SEARCH_BUDGET = 10_000_000


def exact_bounds(count: int, shards: int, cap: int,
                 cost: Callable[[int, int], int]) -> list[int]:
    """Maximize minimum, minimize maximum, then minimize squared job costs.

    Every interval is inspected because midpoint row counts make cost
    nonmonotone in interval length. Ties keep the first ascending cut.
    """
    if count < shards or shards < 1 or cap < 0:
        raise ValueError("invalid exact partition dimensions")
    infinity = 1 << 62
    minima = [[-1] * (count + 1) for _ in range(shards + 1)]
    minima[0][0] = infinity
    for parts in range(1, shards + 1):
        for end in range(parts, count - (shards - parts) + 1):
            for begin in range(parts - 1, end):
                prior = minima[parts - 1][begin]
                if prior < 0:
                    continue
                segment = cost(begin, end)
                if segment <= cap:
                    minima[parts][end] = max(minima[parts][end], min(prior, segment))
    lower = minima[shards][count]
    if lower < 0:
        raise ValueError("no shard partition fits the job budget")

    maxima = [[infinity] * (count + 1) for _ in range(shards + 1)]
    maxima[0][0] = 0
    for parts in range(1, shards + 1):
        for end in range(parts, count - (shards - parts) + 1):
            for begin in range(parts - 1, end):
                if maxima[parts - 1][begin] == infinity:
                    continue
                segment = cost(begin, end)
                if lower <= segment <= cap:
                    maxima[parts][end] = min(maxima[parts][end],
                                             max(maxima[parts - 1][begin], segment))
    upper = maxima[shards][count]
    if upper > cap:
        raise ValueError("no partition reaches the optimal minimum")

    squares = [[infinity] * (count + 1) for _ in range(shards + 1)]
    choices = [[-1] * (count + 1) for _ in range(shards + 1)]
    squares[0][0] = 0
    for parts in range(1, shards + 1):
        for end in range(parts, count - (shards - parts) + 1):
            for begin in range(parts - 1, end):
                prior = squares[parts - 1][begin]
                if prior == infinity:
                    continue
                segment = cost(begin, end)
                if lower <= segment <= upper:
                    candidate = prior + segment * segment
                    if candidate < squares[parts][end]:
                        squares[parts][end] = candidate
                        choices[parts][end] = begin
    if choices[shards][count] < 0:
        raise ValueError("no partition reaches the optimal extrema")
    bounds = [count]
    for parts in range(shards, 0, -1):
        bounds.append(choices[parts][bounds[-1]])
    bounds.reverse()
    if bounds[0] != 0 or any(a >= b for a, b in zip(bounds, bounds[1:])):
        raise ValueError("exact partition produced an empty shard")
    return bounds


class _SpreadBudgetExhausted(Exception):
    """Internal signal: the bounded spread search gave up fail-closed."""


def _spread_ok(values: list[int], shards: int) -> bool:
    """Check the integer spread budget exactly as the weights gate does.

    A cut passes when every job stays within 15% of the mean, computed
    in integers as ``max(abs(value * shards - total)) * 100`` against
    ``15 * total``. An all-zero cut passes.
    """
    total = sum(values)
    if total == 0:
        return True
    return (max(abs(value * shards - total) for value in values) * 100
            <= _SPREAD_PERCENT * total)


def _floor_bounds(count: int, shards: int, cap: int,
                  cost: Callable[[int, int], int], lower: int,
                  ) -> tuple[int, int, list[int] | None]:
    """Compute min-max, max-sum, and optimal spread cut for segments >= lower.

    Assumes non-negative integer interval costs (tenths of a second).
    Returns ``(upper, max_total, spread_bounds)`` where ``upper`` is the
    minimum achievable largest shard and ``max_total`` is the maximum total
    cost among cuts with every segment in ``[lower, cap]``. When ``upper *
    shards * 100 > (100 + _SPREAD_PERCENT) * max_total``, no cut with
    ``min >= lower`` can satisfy ``_spread_ok``. Otherwise ``spread_bounds``
    is the exact lexicographically optimal cut in ``[lower, upper]`` if it
    satisfies ``_spread_ok``, else ``None``.
    """
    infinity = 1 << 62
    maxima = [[infinity] * (count + 1) for _ in range(shards + 1)]
    max_sums = [[-1] * (count + 1) for _ in range(shards + 1)]
    maxima[0][0] = 0
    max_sums[0][0] = 0
    for parts in range(1, shards + 1):
        for end in range(parts, count - (shards - parts) + 1):
            best_max = infinity
            best_sum = -1
            for begin in range(parts - 1, end):
                prior_max = maxima[parts - 1][begin]
                if prior_max == infinity:
                    continue
                segment = cost(begin, end)
                if lower <= segment <= cap:
                    cand_max = segment if segment > prior_max else prior_max
                    if cand_max < best_max:
                        best_max = cand_max
                    cand_sum = max_sums[parts - 1][begin] + segment
                    if cand_sum > best_sum:
                        best_sum = cand_sum
            maxima[parts][end] = best_max
            max_sums[parts][end] = best_sum
    upper = maxima[shards][count]
    max_total = max_sums[shards][count]
    if upper > cap or upper * shards * 100 > (100 + _SPREAD_PERCENT) * max_total:
        return upper, max_total, None
    best_at: list[list[tuple[int, tuple[int, ...]] | None]] = [
        [None] * (count + 1) for _ in range(shards + 1)]
    best_at[0][0] = (0, (0,))
    for parts in range(1, shards + 1):
        for end in range(parts, count - (shards - parts) + 1):
            best_entry: tuple[int, tuple[int, ...]] | None = None
            for begin in range(parts - 1, end):
                prior = best_at[parts - 1][begin]
                if prior is None:
                    continue
                segment = cost(begin, end)
                if lower <= segment <= upper:
                    candidate = (prior[0] + segment * segment,
                                 prior[1] + (end,))
                    if best_entry is None or candidate < best_entry:
                        best_entry = candidate
            best_at[parts][end] = best_entry
    final = best_at[shards][count]
    if final is None:
        return upper, max_total, None
    bounds = list(final[1])
    values = [cost(low, high) for low, high in zip(bounds, bounds[1:])]
    return upper, max_total, bounds if _spread_ok(values, shards) else None


def _exact_spread_via_floor_dp(
        count: int, shards: int, cap: int, cost: Callable[[int, int], int],
        top_lower: int,
) -> tuple[list[int] | None, list[int] | None]:
    """Locate the highest spread-admissible floor by monotone binary search.

    Because ``upper(L)`` is non-increasing and ``max_total(L)`` is
    non-decreasing as ``L`` drops, the necessary spread inequality
    ``upper(L) * shards * 100 <= 115 * max_total(L)`` is monotone in ``L``.
    When the highest passing floor ``best_L`` yields a spread-legal optimal
    cut while ``best_L + 1`` fails that necessary inequality, ``best_L``'s
    cut is proven globally optimal without exploring the DFS tree.

    Returns ``(proven_optimal, seed_cut)``: either an exact optimum or an
    optional spread-legal seed cut to prune the fallback DFS.
    """
    upper_top, sum_top, cut_top = _floor_bounds(
        count, shards, cap, cost, top_lower)
    if (upper_top <= cap
            and upper_top * shards * 100 <= (100 + _SPREAD_PERCENT) * sum_top):
        return (cut_top, cut_top) if cut_top is not None else (None, None)
    # Exponentially bracket downward from top_lower so near-top floors
    # (typical when exact_bounds nudges min by tenths of a second) resolve in
    # a few DP passes instead of log2(top_lower).
    hi = top_lower
    step = 1
    lo = max(0, top_lower - step)
    best_lo = -1
    best_cut: list[int] | None = None
    last_valid_cut: list[int] | None = None
    while True:
        upper, max_total, cut = _floor_bounds(count, shards, cap, cost, lo)
        if upper <= cap and upper * shards * 100 <= (100 + _SPREAD_PERCENT) * max_total:
            best_lo = lo
            best_cut = cut
            if cut is not None:
                last_valid_cut = cut
            break
        hi = lo
        if lo == 0:
            return None, None
        step *= 2
        lo = max(0, top_lower - step)
    left, right = best_lo + 1, hi - 1
    while left <= right:
        mid = (left + right) // 2
        upper, max_total, cut = _floor_bounds(count, shards, cap, cost, mid)
        if upper <= cap and upper * shards * 100 <= (100 + _SPREAD_PERCENT) * max_total:
            best_lo = mid
            best_cut = cut
            if cut is not None:
                last_valid_cut = cut
            left = mid + 1
        else:
            right = mid - 1
    if best_cut is not None:
        return best_cut, best_cut
    return None, last_valid_cut


def exact_bounds_spread(count: int, shards: int, cap: int,
                        cost: Callable[[int, int], int]) -> list[int]:
    """Cut into shards meeting the cap at the same lexicographic optimum.

    Among cap-feasible cuts whose jobs meet the 15% spread budget, this
    maximizes the minimum, minimizes the maximum, then minimizes squared
    job costs. Ties keep the first ascending cut, matching exact_bounds.

    The search seeds from exact_bounds, proves or seeds the floor via the
    monotone floor DP, prunes cap-violating and lexicographically dominated
    branches, and compares full keys including the bounds so ties resolve
    identically. It fails closed when _SPREAD_SEARCH_BUDGET < 1, evaluates
    at most _SPREAD_SEARCH_BUDGET DFS segments if the floor DP leaves a
    gap, and raises ValueError when the budget is exhausted or no cut
    meets the spread.

    Args:
        count: The number of items to partition.
        shards: The number of nonempty contiguous shards.
        cap: The maximum cost of any single shard.
        cost: The cost of the half-open interval [low, high).

    Returns:
        The shard_count + 1 ascending boundaries starting at 0.

    Raises:
        ValueError: The dimensions are invalid, no cap-feasible cut
            exists, or no cap-feasible cut meets the spread budget.
    """
    if count < shards or shards < 1 or cap < 0:
        raise ValueError("invalid exact partition dimensions")
    if _SPREAD_SEARCH_BUDGET < 1:
        raise ValueError("no shard partition meets the spread budget")
    seed = exact_bounds(count, shards, cap, cost)
    seed_values = [cost(low, high) for low, high in zip(seed, seed[1:])]
    best_key: tuple[int, int, int, tuple[int, ...]] | None = None
    if _spread_ok(seed_values, shards):
        best_key = (-min(seed_values), max(seed_values),
                    sum(value * value for value in seed_values),
                    tuple(seed))
    proven, dp_seed = _exact_spread_via_floor_dp(
        count, shards, cap, cost, min(seed_values))
    if proven is not None:
        return proven
    if dp_seed is not None:
        dp_values = [cost(low, high) for low, high in zip(dp_seed, dp_seed[1:])]
        dp_key = (-min(dp_values), max(dp_values),
                  sum(value * value for value in dp_values),
                  tuple(dp_seed))
        if best_key is None or dp_key < best_key:
            best_key = dp_key
    spent = 0
    cuts = [0]
    segments: list[int] = []

    def search(start: int, done: int, least: int, most: int,
               squares: int) -> None:
        """Extend the cut depth-first, tracking the running key prefix."""
        nonlocal best_key, spent
        if done == shards - 1:
            spent += 1
            if spent > _SPREAD_SEARCH_BUDGET:
                raise _SpreadBudgetExhausted
            segment = cost(start, count)
            if segment > cap:
                return
            values = segments + [segment]
            if not _spread_ok(values, shards):
                return
            key = (-min(values), max(values),
                   sum(value * value for value in values),
                   tuple(cuts + [count]))
            if best_key is None or key < best_key:
                best_key = key
            return
        for cut in range(start + 1, count - shards + done + 2):
            spent += 1
            if spent > _SPREAD_SEARCH_BUDGET:
                raise _SpreadBudgetExhausted
            segment = cost(start, cut)
            if segment > cap:
                continue
            if done:
                branch_least = min(least, segment)
                branch_most = max(most, segment)
                branch_squares = squares + segment * segment
            else:
                branch_least, branch_most = segment, segment
                branch_squares = segment * segment
            if best_key is not None:
                floor, ceiling, quota = best_key[0], best_key[1], best_key[2]
                if (branch_least < -floor
                        or (branch_least == -floor
                            and (branch_most > ceiling
                                 or (branch_most == ceiling
                                     and branch_squares > quota)))):
                    continue
            cuts.append(cut)
            segments.append(segment)
            search(cut, done + 1, branch_least, branch_most, branch_squares)
            cuts.pop()
            segments.pop()

    try:
        search(0, 0, 0, 0, 0)
    except _SpreadBudgetExhausted:
        raise ValueError("no shard partition meets the spread budget")
    if best_key is None:
        raise ValueError("no shard partition meets the spread budget")
    return list(best_key[3])

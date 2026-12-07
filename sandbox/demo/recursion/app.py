"""CPU-heavy and recursive functions. Inputs are capped so a call stays bounded."""

import time
from functools import lru_cache

from cactuskit import ApiMethod, HttpStatus, cactuize


def number(value, low, high):
    """Query string values arrive as strings: returns an int within bounds, or None."""
    text = str(value)
    if not text.isdigit() or not low <= int(text) <= high:
        return None
    return int(text)


def bad_request(name, low, high):
    return HttpStatus.HTTP_CUSTOM(400), {"error": f"{name} must be a number from {low} to {high}"}


def timed(compute):
    start = time.perf_counter()
    result = compute()
    return result, round((time.perf_counter() - start) * 1000, 3)


def naive_fib(n):
    return n if n < 2 else naive_fib(n - 1) + naive_fib(n - 2)


@cactuize(method=ApiMethod.GET)
def fib(n="30"):
    """Exponential on purpose: each +1 on n costs about 1.6 times more."""
    n = number(n, 0, 35)
    if n is None:
        return bad_request("n", 0, 35)
    value, ms = timed(lambda: naive_fib(n))
    return {"n": n, "fib": value, "compute_ms": ms}


@cactuize(method=ApiMethod.GET)
def fib_memo(n="500"):
    """The same recursion with a cache: linear, to compare with fib."""
    n = number(n, 0, 900)  # one stack frame per step: stay under Python's recursion limit
    if n is None:
        return bad_request("n", 0, 900)

    @lru_cache(maxsize=None)  # per call, so a warm instance does not answer from memory
    def memo(k):
        return k if k < 2 else memo(k - 1) + memo(k - 2)

    value, ms = timed(lambda: memo(n))
    return {"n": n, "fib": str(value), "compute_ms": ms}  # a string: too big for JSON numbers


@cactuize(method=ApiMethod.GET)
def nqueens(n="8"):
    """Backtracking: counts the ways to place n queens on an n x n board."""
    n = number(n, 1, 11)
    if n is None:
        return bad_request("n", 1, 11)

    def place(row, columns, falling, rising):
        if row == n:
            return 1
        return sum(
            place(row + 1, columns | {c}, falling | {row - c}, rising | {row + c})
            for c in range(n)
            if c not in columns and row - c not in falling and row + c not in rising
        )

    solutions, ms = timed(lambda: place(0, frozenset(), frozenset(), frozenset()))
    return {"n": n, "solutions": solutions, "compute_ms": ms}

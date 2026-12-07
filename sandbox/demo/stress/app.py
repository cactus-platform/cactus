"""Functions that use memory, CPU or time, to watch how the platform behaves."""

import hashlib
import time

from cactuskit import ApiMethod, HttpStatus, cactuize


def number(value, low, high):
    text = str(value)
    if not text.isdigit() or not low <= int(text) <= high:
        return None
    return int(text)


def bad_request(name, low, high):
    return HttpStatus.HTTP_CUSTOM(400), {"error": f"{name} must be a number from {low} to {high}"}


@cactuize(method=ApiMethod.GET)
def primes(limit="1000000"):
    """Sieve of Eratosthenes: CPU and memory grow with the limit."""
    limit = number(limit, 2, 5_000_000)
    if limit is None:
        return bad_request("limit", 2, 5_000_000)
    sieve = bytearray([1]) * (limit + 1)
    sieve[0:2] = b"\x00\x00"
    for i in range(2, int(limit**0.5) + 1):
        if sieve[i]:
            sieve[i * i :: i] = bytes(len(range(i * i, limit + 1, i)))
    return {"limit": limit, "primes": sum(sieve)}


@cactuize(method=ApiMethod.GET)
def memory(mb="64"):
    """Holds that many megabytes for the duration of the call."""
    mb = number(mb, 1, 256)
    if mb is None:
        return bad_request("mb", 1, 256)
    block = bytearray(b"x") * (mb * 1024 * 1024)
    return {"allocated_mb": len(block) // (1024 * 1024)}


@cactuize(method=ApiMethod.GET)
def burn(seconds="2"):
    """Keeps one core busy. Above 30 seconds the platform answers 504 (timeout)."""
    seconds = number(seconds, 1, 45)
    if seconds is None:
        return bad_request("seconds", 1, 45)
    print(f"burning CPU for {seconds}s")
    digest, rounds, end = b"cactus", 0, time.monotonic() + seconds
    while time.monotonic() < end:
        digest = hashlib.sha256(digest).digest()
        rounds += 1
    return {"seconds": seconds, "hashes": rounds}

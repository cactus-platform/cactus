"""Several functions in one project, with input checks and error statuses."""

from cactuskit import ApiMethod, HttpStatus, cactuize


def bad_request(message):
    return HttpStatus.HTTP_CUSTOM(400), {"error": message}


@cactuize(method=ApiMethod.POST)
def count(text: str):
    """Count the characters, words and lines of a text."""
    if not isinstance(text, str):
        return bad_request('send {"text": "..."}')
    return {"characters": len(text), "words": len(text.split()), "lines": len(text.splitlines())}


@cactuize(method=ApiMethod.POST)
def reverse(text: str):
    """Reverse a text."""
    if not isinstance(text, str):
        return bad_request('send {"text": "..."}')
    return {"reversed": text[::-1]}


@cactuize(method=ApiMethod.GET)
def fizzbuzz(n="15"):
    # query string values arrive as strings
    if not str(n).isdigit() or not 1 <= int(n) <= 1000:
        return bad_request("n must be a number from 1 to 1000")
    words = ("Fizz" * (i % 3 == 0) + "Buzz" * (i % 5 == 0) or str(i) for i in range(1, int(n) + 1))
    return {"fizzbuzz": list(words)}

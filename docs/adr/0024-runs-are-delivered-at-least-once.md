---
status: accepted
---

# Runs are delivered at least once

When a scheduler or the API stops in the middle of a Run, nobody knows whether the function finished. Cactus
can then forget the Run or try it again. It tries again, up to 3 times, also for a schedule without `retries`:
that option is about errors of the function, and here there may have been none.

So a function can work twice for one Run. The id of the Run stays the same for every attempt, and a function
that must not do something twice, such as charging a card, records it with what it did. We do not promise
"exactly once", because the platform cannot: only the function knows whether the card was charged.

A 429 or a 503 means that something was busy. It is not an attempt, so a function that is popular does not
lose work, and the Run waits longer each time, for a day at most.

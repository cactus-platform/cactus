---
status: accepted
---

# A workflow is a graph or code

Most workflows are a list of calls with a condition or a wait. As a graph Cactus knows every step in advance: it
checks names and expressions at deploy, draws it, and runs it without an instance. A graph has no loops, and
its conditions are single expressions, in CEL because it always ends and has no side effects.

A workflow whose next step depends on real logic is a function instead. It runs until it needs a step, stops,
and later runs again from the top with the results so far. That needs code that does the same every time, which is
easy to get wrong, so it is the second choice and not the first. `chain()` looks like code but makes a graph.

We could have grown the graph into a language, with loops and variables. Several products did, and their users
write programs in YAML. We could also have offered code alone, and asked everybody to understand replays for
three calls in a row. Both ways share the same Runs, steps, events and limits.

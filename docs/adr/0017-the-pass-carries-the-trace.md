---
status: accepted
---

# The pass carries the trace

A function that calls another sends the pass of its own call. The pass now names the trace, the call
and whether it is a debug call, so nested calls are linked in functions that were built before, and in
every language, without a header that libraries would have to forward. It is signed: a function cannot
write itself into the trace of another, nor turn debug on for the functions it calls.

A `traceparent` header that comes from outside is not used: anyone could send one. Calls that a
function makes without its pass start a trace of their own.

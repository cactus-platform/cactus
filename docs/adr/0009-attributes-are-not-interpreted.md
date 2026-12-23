---
status: proposed
---


# Cactus stores attributes without interpreting them

Outside projects need to mark functions, for example as a tool for assistants. Functions carry free
`attributes`, grouped by owner and version, which Cactus stores, indexes and returns. A dedicated
option such as `mcp=True` would be shorter, but each new integration would need a Cactus release. The
consequence is that Cactus cannot report a misspelled attribute; the project that reads it has to.

Attributes never grant access. Nested, dotted and mixed keys are all accepted and stored as one nested
form, so nobody has to remember which style is the right one.

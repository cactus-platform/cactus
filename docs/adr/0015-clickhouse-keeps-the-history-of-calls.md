---
status: accepted
---

# ClickHouse keeps the history of calls, and is optional

Calls, spans, log lines and measurements are written once, in large numbers, read by time range and
summed, and deleted by age. Postgres would do each of these a row at a time, in the database that
deploys and settings depend on. A log store and a trace store and a metrics store would be three more
services. ClickHouse does all of it with one, compresses it well, and deletes by time to live.

What it does badly it is not used for: X-rays are read by key and live for minutes, so they are in the
store; live logs come from the API's memory; settings stay in Postgres. Totals for alerts are served to
Prometheus, which most platforms have.

Cactus speaks its HTTP interface with the standard library, so there is no driver to keep up to date.
Without ClickHouse nothing is kept, and everything else works.

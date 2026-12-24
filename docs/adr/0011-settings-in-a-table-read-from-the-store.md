---
status: accepted
---

# Settings live in a table, and calls read a copy

Timeouts, sizes and limits were constants in the code or variables of the API. They are now rows of
the Postgres table `settings`, for the platform or for one project, and take effect on the next call.
Reading Postgres on every call would be slow, and a copy in the API's memory would differ between
two replicas. So every change loads the whole table into the store, and a call reads its two rows of
it in one trip. The API reloads the copy every 10 seconds, which also repairs one that failed.

A store that lost its data looks different from one without settings: the platform's field is always
there. When it is missing, or the store is down, calls read Postgres. When both are down a call
fails, rather than run with limits that nobody chose.

A project can ask for a value in `cactus.yaml`, up to a maximum that an admin sets. The value an admin
gives one project wins over its file, because that is how an incident is handled without a deploy.

---
status: accepted
---

# A cached function sees only what the cache tells apart

A cache that forgets one input of the function gives one person the reply of another. Asking authors
to list every header their function reads would leave that mistake open to anyone. Instead the function
receives nothing that is not part of the key: only the headers in `vary`, and a pass without a user.
A function that needs more notices on its first call, with or without a store, and not after a leak.

For the same reason `cache` cannot be combined with `auth` or middlewares. They run inside the
function, so a cached reply would skip them. `visibility` is checked by the gateway on every call.

The release is part of the key, so nothing has to be removed on a deploy: old replies expire unread.

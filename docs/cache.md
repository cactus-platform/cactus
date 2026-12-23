# Caching replies

A function that gives the same answer to the same question can have it kept, so that Cactus answers
without running the function. The function says for how long:

```python
@cactuize(cache="5m", vary=["accept-language"])
def catalog(page: int = 1): ...
```

```yaml
# cactus.yaml, for a function you do not want to edit
functions:
  catalog: { cache: 5m, vary: accept-language }
```

## What is cached

Replies with status 200 to `GET` and `HEAD`. A reply is only used again for the same function of the
same deploy, with the same path, query, body and `vary` headers. A deploy, a rollback or a rotated secret
therefore starts with an empty cache.

A function with a cache answers everyone alike. So that it cannot mix two callers up, it receives
**only the headers named in `vary`**, and its pass names no user. Who may call it is still checked on
every call, before the cache is read. `auth` and middlewares run inside the function, which a cached
reply does not reach, so a deploy refuses them together with `cache`.

A function can still refuse for one reply, by answering with `Cache-Control: no-store` (or `private`, or
`no-cache`). Replies that set cookies and event streams are never kept,
and a function with a cache answers in one piece, not in parts.

When many callers ask for the same missing reply at once, the function runs once for all of them.

## What clients see

| Header | Meaning |
| --- | --- |
| `X-Cactus-Cache` | `hit` or `miss` |
| `Age` | seconds since the reply was stored |
| `ETag`, `Cache-Control: no-cache` | clients may keep the reply, but ask whether it is still right: a `304` has no body |
| `Content-Encoding: gzip` | text above `cache.compress_above` is stored compressed |

A `Cache-Control` or `ETag` that the function sets is kept.

## Limits

`cache.max_ttl` (`0s` turns the cache off), `cache.max_reply` and `cache.compress_above` are
[settings](settings.md). Replies are kept in the store, which drops the least used ones when it is
full. When the store is down, every call reaches its function.

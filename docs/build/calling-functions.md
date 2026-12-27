---
description: Call functions over HTTP, by name, and from other functions.
---

# Call functions

## Over HTTP

```text
/run/<project id>/<alias>/<function>/<path>
```

| Alias | Address |
|---|---|
| environment | `/run/<project id>/prod/hello` |
| tag | `/run/<project id>/v1.4.0/hello` |
| preview | `/run/<project id>/preview/<owner>/<project name>/<pull request>/hello` |

```sh
curl "$CACTUS_API/run/$PROJECT/prod/hello?name=ada"
curl -X POST "$CACTUS_API/run/$PROJECT/prod/echo" -d '{"a": 1}'
```

`/a/<project name>/prod/hello` does the same with names, and an environment can have a [domain of its own](addresses.md).

The JSON body is the input. Without one, the query string is, with every value as text. A path parameter wins over a field
of the same name.

## By name

`POST /call/<project>/<alias>/<function>` calls a function whatever its routes are. The project is a name or an id, and
the body is the input:

```sh
curl -X POST "$CACTUS_API/call/text-tools/prod/count" -d '{"text": "to be or not"}'
cactus invoke prod count --by-name --project text-tools --data '{"text": "to be or not"}'
```

## With a token

A function that is not public needs a caller who may invoke it:

```sh
curl -H "Authorization: Bearer $CACTUS_TOKEN" "$CACTUS_API/run/$PROJECT/prod/report"
```

`X-Cactus-Token: <token>` does the same, and leaves `Authorization` to your function. Cactus removes its tokens
before the function runs.

## From another function

The caller needs `network: cactus`. The library proves who is calling:

```python
from cactuskit import cactuize, cactus

@cactuize(network="cactus")
def report(text: str):
    return cactus.call("text-tools/prod/count", {"text": text})
```

`cactus.call("count", ...)`, without a `/`, is a function of the same project and environment.

Between two projects, **both sides agree**: the target allows the caller in its `visibility`, and the caller asks
for the scope `cactus.v1.function.invoke@text-tools/prod/count`. See [access control](../access.md).

## Headers of the answer

| Header | About |
|---|---|
| `X-Cactus-Invocation-Id` | id of the call; `cactus logs --invocation <id>` shows its output |
| `X-Cactus-Cache` | `hit` or `miss`, for a [cached](../cache.md) function |
| `Allow` | the methods that exist, with a 405 |

`Set-Cookie` and connection headers from a function are not forwarded. Documents are sandboxed with a
`Content-Security-Policy`, because functions share an address with the platform's API. On an [address of their own](addresses.md#what-a-host-of-its-own-changes)
neither applies, and cookies are for that host.

[Errors](../reference/errors.md) lists every status and code.

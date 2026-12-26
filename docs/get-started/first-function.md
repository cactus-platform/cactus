---
description: Write one function in Python, Node.js or Go.
---

# Your first function

Make an empty directory, and pick a language.

{% tabs %}
{% tab title="Python" %}
`app.py`:

```python
from cactuskit import cactuize

@cactuize()
def hello(name: str = "world"):
    print(f"saying hello to {name}")
    return {"hello": name}
```

Cactus adds `cactuskit` to the image. For your editor and tests: `pip install cactuskit`.
{% endtab %}

{% tab title="Node.js" %}
`package.json`:

```json
{ "name": "my-project", "private": true, "type": "module" }
```

`app.ts`:

```ts
import { cactuize } from "cactuskit";

export const hello = cactuize({}, ({ name = "world" }: { name?: string }) => ({ hello: name }));
```

TypeScript needs no build step. For your editor and tests: `npm install --save-dev cactuskit`.
{% endtab %}

{% tab title="Go" %}
`go.mod`:

```text
module example.com/my-project

go 1.25
```

`greet/greet.go`, in any package but `main`:

```go
package greet

import "context"

type Input struct {
	Name string `json:"name,omitempty"`
}

//cactus:function
func Hello(ctx context.Context, in Input) (map[string]string, error) {
	return map[string]string{"hello": in.Name}, nil
}
```

A comment declares the function, so no library is needed. Its name is `Hello`, with a capital.
{% endtab %}
{% endtabs %}

## What the declaration does

- The **name** of the function becomes its route: `/hello`.
- The **arguments** come from the JSON body. Without a body, they come from the query string, as text.
- The **return value** is sent as JSON with status 200.
- Without other options it answers `GET`, is public, and has no network.

{% hint style="warning" %}
Functions are **public by default**: anyone who can reach Cactus can call them. Set `visibility` to
[close one](../access.md#calling-a-function).
{% endhint %}

Cactus reads these options from the source without running it, so write values out: `warm=2`, not `warm=COUNT`.

Next: [deploy it](first-deploy.md).

## Every option

The language guides cover statuses, errors, raw HTTP, middlewares, streams and tests:
[Python](https://github.com/qerdinger/cactuskit/blob/main/docs/python.md) ·
[Node.js](https://github.com/qerdinger/cactuskit/blob/main/docs/node.md) ·
[Go](https://github.com/qerdinger/cactuskit/blob/main/docs/go.md)

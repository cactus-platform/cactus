---
description: Several calls whose progress is saved, with conditions, waits and what to do when one fails.
---

# Workflows

A **workflow** calls functions one after the other, or at the same time, and Cactus saves how far it got. A crash or a
new deploy does not make it begin again. Between two **steps** nothing runs: a workflow can wait for days without an instance.

There are two ways to write one: as a graph, in a [file](#a-graph-in-a-file) or as a [chain](#a-chain-in-code), or as a
[function](#a-function-with-steps) when the next step depends on real logic. Like [schedules and queues](runs.md), both need the [scheduler](runs.md#the-scheduler).

The demo [`shop-workflows`](https://github.com/cactus-platform/cactus/tree/main/sandbox/demo/shop-workflows) has the same order in all three forms.

## A chain, in code

When each function only needs the result of the one before:

```python
from cactuskit import chain, parallel, queue

process_order = chain("validate", "charge", parallel("send_email", "update_stock"), triggers=[queue("orders")])
```

The input of the workflow goes to the first function, and the result of each to the next. After `parallel` the next
one gets an object with the result of each, by name. The result of the last is that of the workflow.

A chain takes functions or their names, `triggers`, `visibility`, `on_success`, `on_error`, `id` and `renamed_from`.
It is named after the variable, at the top level of its file. In Node.js the functions are a list of names, and the
options follow: `export const order = chain(["validate", "charge"], { triggers: [queue("orders")] })`. Go has no chain; a file does the same.

## A graph, in a file

A file in `workflows/`, next to the code, works with functions in every language. This is `workflows/process-order.yaml`:

```yaml
triggers:
  - http: POST /orders
  - queue: orders
visibility: project
steps:
  charge:
    call: charge
    input: { order: "${input.order_id}" }
    retries: 3
  approval:
    after: charge
    if: input.amount > 1000
    wait_for: { event: approval, timeout: 3d }
  ship:
    after: approval
    call: Orders.ship
    input: { order: "${input.order_id}", payment: "${steps.charge.id}" }
    on_error: refund
  refund:
    call: refund
    input: { payment: "${steps.charge.id}", why: "${error.message}" }
output: { payment: "${steps.charge.id}" }
on_error:
  - queue: alerts
```

`.yml` and `.json` files work too, with the same fields.

| Field | Meaning |
|---|---|
| `name` | the name of the file without its ending, unless this says otherwise |
| `triggers` | `http: METHOD /path`, `queue: name`, `cron: "0 3 * * *"` `cron: { schedule, timezone }` or `webhook: { provider, secret, path }`, whose [fields](runs.md#webhooks) are the input |
| `steps` | by name, in any order |
| `output` | the result of the workflow, `null` without it |
| `description`, `visibility`, `on_success`, `on_error`, `id`, `renamed_from` | as for a function; `on_success` and `on_error` are lists of `queue: name` and `function: name` |

| Field of a step | Meaning |
|---|---|
| `call` | a function of the project. One that needs a request, serves WebSockets or is a workflow cannot be a step |
| `input` | what it gets: an object, or one expression. Without it, the input of the workflow |
| `wait_for` | instead of `call`: an `event`, for as long as `timeout` (`90s`, `2h`, `3d`), else until the workflow ends |
| `after` | the step or steps that come first. Those that do not depend on each other run at the same time |
| `if` | an expression. When it is false the step is skipped, which counts as done, and its result is `null` |
| `retries` | how often to try again after an error; without it, what the function says, else 0 |
| `on_error` | the step that runs when this one finally fails, and only then |

### When a step fails

- With `on_error`, that step runs. What comes after the failed step does not, and the workflow succeeds.
- Without it, no new step begins. Calls that run end first, then the workflow fails, and its own `on_error` applies.

### Expressions

`${...}` holds an expression in [CEL](https://cel.dev), and `if` is one without the braces.

- `input` is that of the workflow, `steps.<name>` the result of a step, and `run.id` the id of the Run.
- `error` has `code`, `message` and `step`, in a step that an `on_error` names.
- A text that is one expression keeps its type: `"${input.amount}"` is a number. In a longer text the value is written out.
- `has(input.note) ? input.note : ""` is for a field that may be missing. Reading one that is not there is an error, and the step fails.
- `$${` is a `${` that means nothing.

The deploy checks the names of steps and functions, circles, and each expression. An expression can only use a step that
comes before its own.

## A function with steps

```python
from cactuskit import StepError, cactuize, http, step

@cactuize(workflow=True, triggers=[http("POST", "/")])
def order(order_id: str, amount: int):
    payment = step.call("charge", {"id": order_id}, retries=3)
    if amount > 1000:
        step.wait_for("approval", timeout="3d")
    try:
        step.call("ship", {"id": order_id})
    except StepError:
        step.call("refund", {"payment": payment["id"]})
```

| | |
|---|---|
| `step.call(function, input)` | the result of a function of the project. `retries` as in a graph |
| `step.start(function, input)` | the same without waiting: `.result()` waits. The workflow ends after all of its steps |
| `step.wait_for(event)` | the data of an event, with a `timeout` |
| `step.sleep("12h")` | nothing, later, without an instance |
| `StepError` | a step finally failed: `step`, `code` and `message`. One that nobody catches fails the workflow |

The function **stops** when it needs a result that is not there yet. Later it runs again **from the top**, and each step that is
done returns its saved result at once. Two rules follow:

- **Ask for the same steps every time.** Whatever may differ belongs into a function that you call: the time, random
  numbers, a request to another service. A workflow that asks for other steps fails with `replay_mismatch`.
- **Do the work in steps.** Any other line runs several times, also one that prints or writes.

A step is known by its name: that of its function or event, with a number when it comes again (`charge_2`). `name=` chooses another.
What stops the function is no `Exception`, so `except Exception` does not catch it. `finally` and `with` blocks do run each time.

Node.js and Go have the same steps:

{% tabs %}
{% tab title="Node.js" %}
```ts
import { cactuize, step } from "cactuskit";

export const order = cactuize({ workflow: true }, async ({ id }: { id: string }) => {
  const payment = await step.call("charge", { id }, { retries: 3 });
  await step.waitFor("approval", { timeout: "3d" });
  await Promise.all([step.call("ship", { id }), step.call("notify", { id })]); // at the same time
  return payment.id;
});
```
{% endtab %}
{% tab title="Go" %}
```go
import "github.com/qerdinger/cactuskit/go/step"

//cactus:function workflow=true
func Order(ctx context.Context, in Order) (string, error) {
	var payment Payment
	if err := step.Call(ctx, "Charge", in, &payment, step.Retries(3)); err != nil {
		return "", err
	}
	if err := step.WaitFor(ctx, "approval", nil, step.Timeout(72*time.Hour)); err != nil {
		return "", err
	}
	ship, notify := step.Start(ctx, "Ship", in, step.Retries(2)), step.Start(ctx, "Notify", in)
	return payment.ID, errors.Join(ship.Result(nil), notify.Result(nil)) // at the same time
}
```
{% endtab %}
{% endtabs %}

In Node.js a step begins when it is asked for, also without `await`, and nothing after a stop runs, not even `finally`. In Go
a stop ends the goroutine: deferred calls run, and `recover` does not see it.

An error of the function itself is tried again 3 times by default, and goes on after the last step. The results of all
steps have 16 MiB at most.

## Starting one

A workflow has an address, `visibility` and triggers like a function. The body, the query and the parameters of the
path are its input. Nobody waits for the result: a request gets a 202 with the id of the Run.

```sh
curl -X POST .../run/shop/prod/process-order/orders -d '{"order_id": "o-1", "amount": 1500}'
# {"run":"0198c5a0-7f1e-7000-8000-000000000001"}
cactus runs start process-order --data '{"order_id": "o-1", "amount": 1500}'
```

`auth`, middlewares and `cache` do not apply, and a deploy refuses them. Only environments run workflows, not tags or previews.

## Events

```sh
cactus runs send 0198c5a0-7f1e-7000-8000-000000000001 approval --data '{"by": "ada"}'
```

A function of the same environment does it with `cactus.send_event(run, "approval", {"by": "ada"})`, and other programs with
the [API](reference/http-api.md). The data is the result of the step. An event that comes before its step is kept, and each ends one wait.

## Following one

`cactus runs show <id>` lists the steps. Each call is a Run of its own, with its attempts: `cactus runs show` takes that id too.
Canceling a workflow cancels its steps. Restarting one begins with the first step, in the release of today.

{% hint style="info" %}
A workflow stays on the release that it began with, also after a deploy or a rollback, with the secrets of today.
Do not delete images from the registry while a workflow may still need them.
{% endhint %}

- A step acts as its workflow, never as whoever started it. `visibility` does not limit which functions of its own project
  a workflow calls.
- A call can happen twice, as [any Run](runs.md#what-happens-to-a-run). `current_run().id` is the same both times.
- When an older release runs a function that the environment no longer has, that function cannot call others: Cactus
  does not know it any more.
- `workflow.timeout` (30 days) and `workflow.max_steps` (1000) are [settings](settings.md). The limits of `runs.*` count
  a workflow as one Run.

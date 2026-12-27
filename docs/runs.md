---
description: Schedules, queues, webhooks, retries, and what happens to a result that nobody waits for.
---

# Schedules, queues and webhooks

A request has someone who waits for the answer. A **Run** has nobody: a schedule, a queue, a webhook or another Run
started it, and Cactus keeps it until it succeeds or finally fails.

```python
from cactuskit import cactuize, cactus, cron, http, queue

@cactuize(triggers=[cron("0 3 * * *", "Europe/Paris")])
def clean(): ...

@cactuize(triggers=[http("POST", "/")], network="cactus")
def order(id: str, email: str):
    cactus.enqueue("mail", {"to": email, "order": id})             # now
    cactus.enqueue("mail", {"to": email, "remind": id}, delay=86400) # tomorrow

@cactuize(triggers=[queue("mail")], retries=5, on_error=[queue("alerts")])
def send(to: str, order: str = "", remind: str = ""): ...

@cactuize(triggers=[queue("alerts")])
def alert(function: str, input: dict, error: dict): ...
```

The [demos](https://github.com/cactus-platform/cactus/tree/main/sandbox/demo) `jobs`, `jobs-go` and `webhooks` have more to try. This needs a [scheduler](#the-scheduler). Without one a deploy with these triggers fails.

{% tabs %}
{% tab title="Node.js" %}
```ts
import { cactuize, cactus, cron, queue } from "cactuskit";

export const clean = cactuize({ triggers: [cron("0 3 * * *", "Europe/Paris")] }, () => undefined);
export const order = cactuize({ method: "POST", network: "cactus" }, ({ email }: { email: string }) =>
  cactus.enqueue("mail", { to: email }, { delay: 86_400 }));
export const send = cactuize({ triggers: [queue("mail")], retries: 5, onError: queue("alerts") },
  ({ to }: { to: string }, { run }) => console.log(to, run?.id));
```
{% endtab %}
{% tab title="Go" %}
```go
//cactus:function
//cactus:cron 0 3 * * * Europe/Paris
func Clean(ctx context.Context) (any, error) { return nil, nil }

//cactus:function method=POST network=cactus
func Order(ctx context.Context, in Order) (string, error) {
	return cactuskit.Enqueue(ctx, "mail", Mail{To: in.Email}, 24*time.Hour)
}

//cactus:function retries=5 on_error=queue:alerts
//cactus:queue mail
func Send(ctx context.Context, in Mail) (any, error) {
	run, _ := cactuskit.CurrentRun(ctx)
	fmt.Println(in.To, run.ID)
	return nil, nil
}
```
{% endtab %}
{% endtabs %}

## Schedules

`cron` takes five fields (minute, hour, day, month, weekday) or `@hourly`, `@daily`, `@weekly`, `@monthly`, `@yearly`. Times
are in UTC unless a time zone is named.

- The function has no required arguments.
- When a Run is not over at the next time, that time is left out.
- After a downtime it runs once, for the last time it missed.
- When clocks change, an hour that comes twice counts once, unless the schedule is for every hour. A time that is
  skipped is left out.

## Queues

A queue exists because a function has it as a trigger, one function per queue. It belongs to an environment: a function
of `staging` cannot reach a queue of `prod`. `cactus.enqueue` returns the id of the Run, and needs `network="cactus"`.

The input is a JSON object, and its fields are the arguments. An input and a result have 1 MiB at most.

## Webhooks

Another service, such as GitHub or Stripe, calls a function when something happens, and signs what it sends:

{% tabs %}
{% tab title="Python" %}
```python
@cactuize(triggers=[webhook("github", secret="GITHUB_SECRET")])
def on_push(payload: dict, event: str): ...
```
{% endtab %}
{% tab title="Node.js" %}
```ts
export const onPush = cactuize({ triggers: [webhook("github", "GITHUB_SECRET")] },
  ({ payload, event }: Webhook) => console.log(event, payload));
```
{% endtab %}
{% tab title="Go" %}
```go
//cactus:function
//cactus:webhook github GITHUB_SECRET
func OnPush(ctx context.Context, in Push) (any, error) { return nil, nil }
```
{% endtab %}
{% endtabs %}

1. Put the secret that both sides share in a variable of the environment, and declare it in `cactus.yaml`: see
   [Environments and secrets](build/environments-and-secrets.md). The code only has its name.
2. Give the service the [address](build/calling-functions.md) of the function, such as
   `https://cactus.example.com/a/shop/prod/on_push`. `cactus function show on_push` shows the route.

| `provider` | Signature | `event` | `delivery` |
| --- | --- | --- | --- |
| `github` | `X-Hub-Signature-256`; choose the content type `application/json` | `push`, `ping`, … | `X-GitHub-Delivery` |
| `stripe` | `Stripe-Signature` | `invoice.paid`, … | the id of the event |
| `standard` | [Standard Webhooks](https://www.standardwebhooks.com), also with the headers of Svix | `type` in the body, if there is one | `webhook-id` |

- Cactus checks the signature before anything runs, and answers a wrong one with a 401. The secret must not be empty.
- The answer is a 202 with `{"run": "..."}`. The function then runs like one behind a queue, and is tried again 3 times by
  default.
- The function gets `payload` (the body), `event` and `delivery`. In Python it declares those that it wants.
- A service that sends the same delivery again gets the same Run, for as long as Cactus keeps it.
- Signatures of `stripe` and `standard` are refused after 5 minutes. GitHub signs neither the time nor the id: use HTTPS, so
  that nobody can record what it sends.
- The function stays private for everyone else. A path may come last: `webhook("stripe", "STRIPE_SECRET", "/stripe")`.
- A new secret is known after `env.refresh`, a [setting](settings.md).

## What happens to a Run

```mermaid
stateDiagram-v2
  [*] --> waiting
  waiting --> running
  running --> succeeded
  running --> waiting: an error with retries left, or busy
  running --> failed
  waiting --> canceled
  running --> canceled
```

- **`retries`**: how often to try again after an error or a timeout, 3 by default for a queue or a webhook and 0 for a schedule. The
  waits grow from 10 seconds to an hour.
- **Busy**: a 429 or a 503 is no error. The Run waits for a second, then longer, for a day at most.
- **`on_success`**: queues and functions that get the result: its fields, or `{"result": ...}` when it is no object.
- **`on_error`**: the same after the last attempt, with `function`, `run`, `input` and `error` (`code`, `message`).
- A Run whose function is gone fails with `function_gone`.

{% hint style="warning" %}
A Run can happen twice, when something crashed in the middle. `current_run().id` (`run.id` in the context of Node.js,
`cactuskit.CurrentRun(ctx)` in Go) is the same both times: record it if
the work must not be done twice.
{% endhint %}

Every Run belongs to the environment, and uses the release that it serves at that moment. A rollback therefore also stops
a schedule that the older release does not have. Tags and previews start nothing.

For several calls that belong together, see [workflows](workflows.md).

## Who may do what

- A function that no request can start is `private` unless it says otherwise.
- `auth` is about requests, and does not run for a Run. Middlewares would be skipped, so a deploy refuses them.
- A Run acts as its function, never as the user whose request led to it.
- Inputs and results are shown to those who may read the logs of the function (`cactus.v1.log.read`). To start, cancel or
  restart one takes `cactus.v1.function.invoke`.

## Watching Runs

```sh
cactus runs --env prod --state failed
cactus runs show <id>          # input, result and every attempt
cactus runs restart <id>       # again, with the same input
cactus runs cancel <id>
cactus runs start clean        # now
```

They stay for 30 days.

## Limits

Runs that lead to one another could go on for ever. These [settings](settings.md) stop them, and the Run that reaches one
fails without `on_error`:

| Setting | Default | |
| --- | --- | --- |
| `runs.max_depth` | 10 | one after the other |
| `runs.timeout` | 1h | in time; requested delays do not count |
| `runs.max_total` | 1000 | with every branch |

## The scheduler

It is a [program of its own](https://github.com/cactus-platform/cmaestro-scheduler). `run.sh` starts it when its repository is next to this one.
With Helm, build its image and set `scheduler.enabled=true`. Two replicas share the work. While it is down, requests work, schedules
pause, and `enqueue` fails with a 503.

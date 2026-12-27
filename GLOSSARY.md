# Cactus

Cactus turns functions declared in a project's source into container images, and serves them.

## Language

**Function**:
The deployable thing: named, versioned, and run in its own image.
_Avoid_: lambda, endpoint

**Declaration**:
What makes a piece of code a Function: a decorator in Python, a `cactuize` call in Node.js, a comment
in Go.
_Avoid_: annotation, registration

**Trigger**:
What starts a Function or a Workflow: a request, a Schedule, a message in a Queue, a Webhook.
_Avoid_: entry, event source

**Destination**:
Where the result of a queued call goes: `on_success` and `on_error`.
_Avoid_: exit, then, hook

**Run**:
One piece of work that a Schedule, a Queue or another Run started, with its input, attempts and result.
_Avoid_: job, task, execution

**Webhook**:
A Trigger for what another service sends and signs.
_Avoid_: callback, hook

**Domain**:
A host of a Project that leads to one of its Environments, once its DNS shows whose it is.
_Avoid_: route, custom URL

**Schedule**:
A Trigger that starts a Function at set times.
_Avoid_: timer, cron job

**Queue**:
A name in an environment that work is sent to, and that one Function takes it from.
_Avoid_: topic, channel, stream

**Workflow**:
Several calls whose progress is saved. It is a graph, from a file or `chain()`, or a Function that decides while it runs.
_Avoid_: pipeline, saga, orchestration

**Step**:
One call or wait of a Workflow. A call is a Run of its own.
_Avoid_: task, node, activity

**Event**:
Data with a name that someone sends to the Run of a Workflow, for the Step that waits for it.
_Avoid_: signal, message

**Scheduler**:
The program that keeps Runs and decides when each begins.
_Avoid_: worker, dispatcher

**Controller**:
A class that groups Functions, and sets their prefix and defaults.
_Avoid_: service, module, namespace

**Handler**:
The user's code inside a Declaration.
_Avoid_: callback

**Raw handler**:
A Handler that takes the HTTP request itself instead of decoded input.
_Avoid_: proxy function

**Middleware**:
Code of the user that runs around a Handler, in the same Instance.
_Avoid_: hook, filter, interceptor

**Parallel group**:
Middlewares that do not depend on each other and run at the same time.

**Shim**:
The program in an image that loads one Function and speaks the wire protocol.
_Avoid_: runtime, wrapper

**Contract**:
What a Function means in every language, kept in the cactuskit repository.
_Avoid_: spec, SDK interface

**Instance**:
A running copy of one Function in one environment. It serves one call at a time.
_Avoid_: worker, replica

**Warm instance**:
An Instance kept alive so that calls do not wait for a cold start.
_Avoid_: prewarmed, provisioned

**Identity**:
Who is asking: a user, an API token, or a Function in one environment.
_Avoid_: principal, account

**Scope**:
An action a Function asks to be allowed, and the resource it applies to.
_Avoid_: permission, grant

**Limit**:
The most that the Functions of a project can be allowed, whatever their Scopes. An admin sets it.
_Avoid_: boundary, quota

**Setting**:
A number of the platform that can change while it runs, such as how long a call may take. It has a
default, and can differ per project.
_Avoid_: config, parameter, limit

**Store**:
The Redis that holds what may be lost: cached replies, Sessions and a copy of the Settings.
_Avoid_: cache database, Redis

**Cached reply**:
The answer of a Function, kept in the Store and given again to the same question.
_Avoid_: memoized, static response

**Event stream**:
A reply sent in parts while the Function writes it, as Server-Sent Events.
_Avoid_: SSE channel, subscription

**Connection**:
An open WebSocket between one client and one Function.
_Avoid_: socket, channel

**Session**:
What a Connection remembers from one call to the next. It ends with the Connection.
_Avoid_: state, context

**Stateful function**:
A Function that serves each Connection with one call, in an Instance of its own.
_Avoid_: persistent, long-running

**Restricted environment**:
An environment that serves real users, where debug calls are refused: `prod`, `production`, and those
that `cactus.yaml` marks. Tags are restricted too.
_Avoid_: production, protected, locked

**Deployment**:
One attempt to change what an environment, a tag or a preview serves, with its source and its result.
_Avoid_: build, rollout

**Stage**:
An environment with a place in the order that `cactus.yaml` declares.
_Avoid_: phase, tier

**Promotion**:
A Deployment that serves the release of one Stage in the next, without building.
_Avoid_: release, copy

**Rollback**:
A Deployment that serves the release of an earlier one again, without building.
_Avoid_: revert, undo

**Stack**:
The services that Cactus itself runs on, such as its database and its registry.
_Avoid_: infrastructure, backend

**Observation**:
What Cactus measured about one call. Its history, trace and X-ray are made from it.
_Avoid_: event, record

**X-ray**:
Everything Cactus knows about one debug call, in one report.
_Avoid_: profile, debug dump

**Role**:
A named set of actions. A role assignment gives it to a user or a group, on a resource.

**Visibility**:
Who may call a Function: anyone, its project, no Function, or those that a pattern matches.

**Pass**:
Short-lived proof of which Function is calling and, if there is one, for which user.
_Avoid_: delegated token

**Attribute**:
Information on a Function, for an outside project, that Cactus stores and does not interpret.
_Avoid_: label, tag, annotation

**Node.js**:
The language runtime, always written in full. A "node" is a Kubernetes node.

# Event streams and WebSockets

| You need | Use | An open connection holds |
| --- | --- | --- |
| to send to the client while a function works | an event stream | an instance |
| messages in both directions | a WebSocket | nothing between two messages |
| messages in both directions, and state that stays in memory | a WebSocket with `stateful` | an instance |

The guides of [Python](https://github.com/qerdinger/cactuskit/blob/main/docs/python.md),
[Node.js](https://github.com/qerdinger/cactuskit/blob/main/docs/node.md) and
[Go](https://github.com/qerdinger/cactuskit/blob/main/docs/go.md) show how to write each. There is a
[demo](https://github.com/cactus-platform/cactus/tree/main/sandbox/demo/realtime) of all three.

## Event streams

A function that yields values, or writes its response in parts, is sent as it writes. The status goes
out first, so an error after that cannot change it: the response ends early instead. An idle event
stream gets a comment every `stream.heartbeat`, so that proxies keep it open.

The function's `timeout` limits the whole stream. When the client leaves, the instance is stopped.
A function can have `stream.max_open` streams per environment, and more get a 429.

## WebSockets, one call per message

Connect, every message and disconnect are ordinary calls. Those of one connection run one after the
other, and what the function returns is sent to the client.

```mermaid
sequenceDiagram
    participant C as Client
    participant A as API
    participant S as Store
    participant F as Instance
    C->>A: connect
    A->>F: call (connect)
    F-->>A: reply, session
    A->>S: save the session
    A-->>C: accepted
    C->>A: message
    A->>S: read the session
    A->>F: call (message, session)
    F-->>A: reply, session
    A->>S: save the session if it changed
    A-->>C: reply
```

- The **session** is any JSON object, up to `session.max_size`. It ends with the connection.
- It is saved before the client gets the reply. When a call fails, the session stays as it was, the client
  receives `{"error": {"code": ..., "message": ...}}`, and the connection stays open.
- A deploy reaches open connections at their next message, and so does a change of who may call the function.
- These connections need the store. Without one they are refused with a 503.

## WebSockets with `stateful`

One call has the connection from its beginning to its end, in an instance of its own. Variables are the
state, and the function can send when it likes. The price is an instance per connection: 100 idle
clients are 100 containers. So a function can have `websocket.max_stateful` connections per
environment, and more get a 429.

The function's `timeout` limits the whole connection (`call.timeout` when it has none), so set one that
is long enough. A deploy does not reach connections that are open.

## Writing to other connections

A function with `network: cactus` can list, write to and close the WebSockets of its own project and
environment. The libraries have helpers for it.

| Request | |
| --- | --- |
| `GET /connections?function=chat` | their ids, of one function or of all |
| `POST /connections/{id}` | sends `{"text": "..."}` or `{"data": "base64"}` |
| `DELETE /connections/{id}?code=&reason=` | closes it |

Any other caller gets a 404, administrators included.

## Who may connect

`visibility` applies as for any call, and `auth` runs at connect. A browser cannot send a token when it
opens a WebSocket, so it only reaches functions that are `public`. Such a function can check a value of the
query or of the first message itself. Middlewares run around requests, so a deploy refuses them on a
WebSocket.

## How a connection ends

| Code | Meaning |
| --- | --- |
| 1000, 3000 to 4999 | the function closed it, or a stateful one returned |
| 1001 | Cactus restarts: connect again |
| 1007 | a text message was not UTF-8 |
| 1008 | the function is gone, or the client may not call it any more |
| 1009 | a message was larger than `websocket.max_message` |
| 1011 | the session was lost, or a stateful function failed or ran out of time |

Before a connection is open, the client gets an HTTP status instead: 426 for a request that is not a
WebSocket, 503 with `no_room` when sessions fill the store, or what the function answered.

**Every connection ends when the API restarts**, and its session with it. Clients have to reconnect,
and anything that must last longer belongs in a database.

## Limits

They are all [settings](settings.md): `stream.*`, `websocket.*` and `session.*`. There is no fixed number
of connections. New ones are refused when the sessions of a project fill `session.project_share` of the
store, or those of all projects `session.refuse_above`; open ones go on.

The API holds each connection itself, and an open one takes about 50 KB of its memory. Sessions and cached
replies are only in the store.

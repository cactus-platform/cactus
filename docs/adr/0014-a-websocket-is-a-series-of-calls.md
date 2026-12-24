---
status: accepted
---

# A WebSocket is a series of calls, unless it is stateful

An instance serves one call at a time. Giving each connection an instance is simple to program, but 100
idle users are then 100 containers. So by default connect, each message and disconnect are ordinary
calls, and the API holds the connection. Logs, limits, deploys and `visibility` work as for any call,
and an idle connection costs only its memory. What a function wants to remember goes into a session.

Some functions cannot work that way: a game loop, or a process fed by the client. `stateful` gives them
an instance per connection, and is off by default because of what it costs.

The session is saved before the reply, so that a client never relies on an answer that was forgotten.
When it cannot be read, the connection is closed: going on with an empty one would look like it works.

Connections live in one API process and end with it. Moving them to a service of their own would let them
survive a deploy of Cactus. The API has one replica today, so that is left for when it has more; a
message to a connection would then have to find the replica that holds it.

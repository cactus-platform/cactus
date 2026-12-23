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

**Node.js**:
The language runtime, always written in full. A "node" is a Kubernetes node.

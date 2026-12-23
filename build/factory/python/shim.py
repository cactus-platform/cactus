"""Cactus Python shim: runs one function and speaks the Cactus wire protocol.

Protocol (newline-delimited JSON on stdin/stdout, logs on stderr; user stdout is
redirected to stderr so print() shows up as logs):
  in : {"id": "...", "payload": {...}, "headers": {...}, "params": {...}, "debug": false}
       params are the path parameters of the route; they are passed to the function
       as arguments and win over a payload key of the same name.
  out: {"id": "...", "status": 200, "payload": ..., "error": null, "handler_ms": 1.2}
A first line {"ready": true, "init_ms": 12.3} is written once the function is loaded.
HTTP events also carry "http": {"method", "path", "query", ...}. When "raw" is
set, the function's parameter annotated Request receives a cactuskit.Request.
A returned cactuskit.Response becomes "http": {"header", "body"} in the output.
When the event has "stream", a response whose body is an iterator is sent in parts,
before the usual line:
  out: {"id": "...", "stream": {"status": 200, "header": {...}}}
       {"id": "...", "chunk": "text"} or {"id": "...", "chunk64": "..."}, any number
A line {"ping": true} is answered with the same ready line again: a client that
attaches late (kubectl attach) would otherwise miss the first one.

Around the function run, in this order: its auth check, its controller's
middlewares, its own middlewares. See Chain.
"""
import base64
import importlib
import inspect
import json
import os
import sys
import time
import traceback

DEBUG = os.environ.get("CACTUS_DEBUG") == "1"
# Tells cactuskit what this shim runs: it refuses to load a function whose
# middlewares would be skipped.
os.environ["CACTUS_SHIM_FEATURES"] = "middlewares"


def load(target):
    """The function named by target, and its controller instance if it has one."""
    module_name, _, attr = target.partition(":")
    mod = importlib.import_module(module_name)
    parts = attr.split(".")
    if len(parts) == 2:  # Controller.method
        controller = getattr(mod, parts[0])()
        return mod, getattr(controller, parts[1]), controller
    return mod, getattr(mod, parts[0]), None


_loop = None


def wait(awaitable):
    """Runs an awaitable to its end. The event loop is kept between calls, so
    clients that belong to a loop keep their connections."""
    global _loop
    if _loop is None:
        import asyncio

        _loop = asyncio.new_event_loop()
        asyncio.set_event_loop(_loop)

    async def main():
        return await awaitable

    return _loop.run_until_complete(main())


def is_async(fn):
    return inspect.iscoroutinefunction(fn) or inspect.iscoroutinefunction(getattr(fn, "__call__", None))


class Chain:
    """
    What runs around a cactuize function: auth, then middlewares.

    A chained middleware is called with (request, next). A parallel group's
    members are called with (request), all at once: a Response refuses the call,
    the earliest in the list winning, and any other value goes to request.state.
    The function runs only when everything before it let the call through.
    """

    def __init__(self, module, fn, controller):
        from cactuskit import runtime as kit

        self.kit = kit
        declaration = fn._cactus_runtime
        call = declaration["call"]
        self.call = call.__get__(controller) if controller is not None else call
        self.auth = declaration["auth"]
        declared = tuple(getattr(controller, "_cactus_middlewares", ())) + tuple(declaration["middlewares"])
        self.steps = [self.resolve(module, m) for m in declared]
        self.asynchronous = self.check()
        self.pool = None

    def resolve(self, module, ref):
        if hasattr(ref, "members"):
            return [self.resolve(module, m) for m in ref.members]
        if isinstance(ref, str):
            target = module
            for part in ref.split("."):
                target = getattr(target, part, None)
            if not callable(target):
                raise RuntimeError(f"middleware {ref!r} is not a function of {module.__name__}")
            return target
        return ref

    def check(self):
        """Whether calls need the event loop. Refuses a sync middleware wrapped
        around something async, whose result it could not wait for."""
        later = is_async(self.call)
        for step in reversed(self.steps):
            if isinstance(step, list):
                later = later or any(is_async(m) for m in step)
            elif is_async(step):
                later = True
            elif later:
                raise RuntimeError(f"middleware {name_of(step)!r} must be async: it runs before async code")
        return later or is_async(self.auth)

    def serve(self, request, arguments, reply):
        """The function's response to request; arguments(request) are its kwargs.
        A streamed one is sent from here, where context() is still the call's."""
        if self.asynchronous:
            return wait(self.serve_async(request, arguments, reply))
        result = self.run(0, request, arguments, first=True)
        return result if whole(result) else reply.stream(result)

    async def serve_async(self, request, arguments, reply):
        result = await self.run_async(0, request, arguments, first=True)
        return result if whole(result) else await reply.stream_async(result)

    def run(self, i, request, arguments, first=False):
        self.kit.set_request(request)
        if first and self.auth is not None and not self.settled(self.kit.run_auth(self.auth)):
            return self.kit.unauthorized()
        if i == len(self.steps):
            return self.call(**arguments(request))
        step = self.steps[i]
        if isinstance(step, list):
            refused = self.together(step, request)
            return refused if refused is not None else self.run(i + 1, request, arguments)
        result = self.settled(step(request, lambda r: self.run(i + 1, r, arguments)))
        return self.answer(step, result)

    async def run_async(self, i, request, arguments, first=False):
        self.kit.set_request(request)
        if first and self.auth is not None and not await maybe(self.kit.run_auth(self.auth)):
            return self.kit.unauthorized()
        if i == len(self.steps):
            return await maybe(self.call(**arguments(request)))
        step = self.steps[i]
        if isinstance(step, list):
            refused = await self.together_async(step, request)
            return refused if refused is not None else await self.run_async(i + 1, request, arguments)
        result = await maybe(step(request, lambda r: self.run_async(i + 1, r, arguments)))
        return self.answer(step, result)

    def settled(self, value):
        if inspect.isawaitable(value):  # truthy: must never pass for an answer
            raise TypeError("an async check or middleware was not recognised as async; use async def")
        return value

    def answer(self, step, result):
        if result is None:
            raise TypeError(f"middleware {name_of(step)!r} returned nothing: return next(request) or a Response")
        if isinstance(result, (self.kit.Response, self.kit.CactusResponse)):
            return result
        return self.kit.to_response(result)

    def threads(self):
        if self.pool is None:
            from concurrent.futures import ThreadPoolExecutor

            self.pool = ThreadPoolExecutor(max_workers=32, thread_name_prefix="middleware")
        return self.pool

    def in_thread(self, member, request):
        from contextvars import copy_context

        return self.threads().submit(copy_context().run, member, request)

    def together(self, members, request):
        from concurrent.futures import wait as all_done

        futures = [self.in_thread(m, request) for m in members]
        try:
            return self.verdict(members, request, (f.result() for f in futures))
        finally:
            # Work must not outlive the call: its logs would land on the next one.
            for f in futures:
                f.cancel()
            all_done(futures)

    def verdict(self, members, request, results):
        for member, value in zip(members, results):
            if self.refusal(member, request, self.settled(value)):
                return value
        return None

    async def together_async(self, members, request):
        import asyncio

        tasks = [asyncio.ensure_future(m(request) if is_async(m) else asyncio.wrap_future(self.in_thread(m, request)))
                 for m in members]
        try:
            for member, task in zip(members, tasks):
                value = self.settled(await task)
                if self.refusal(member, request, value):
                    return value
            return None
        finally:
            for t, m in zip(tasks, members):
                if is_async(m):  # a thread cannot be stopped, only waited for
                    t.cancel()
            await asyncio.gather(*tasks, return_exceptions=True)

    def refusal(self, member, request, value):
        """Whether value refuses the call; otherwise it is kept for the function."""
        if isinstance(value, (self.kit.Response, self.kit.CactusResponse)):
            return True
        request.state[name_of(member)] = value
        return False


async def maybe(value):
    return await value if inspect.isawaitable(value) else value


def name_of(fn):
    return getattr(fn, "__name__", type(fn).__name__)


def chain_of(module, fn, controller):
    """The Chain of a cactuize function, None for a plain one."""
    if hasattr(fn, "_cactus_runtime"):
        return Chain(module, fn, controller)
    spec = getattr(fn, "_cactus", {}).get("spec", {})
    inherited = getattr(controller, "_cactus_controller", {})
    if spec.get("middlewares") or inherited.get("middlewares"):
        raise RuntimeError("middlewares need cactuskit 0.4 or later")
    return None


def unwrap(result):
    """Turn a CactusResponse (or any value) into (status, payload)."""
    if hasattr(result, "get_payload") and hasattr(result, "get_status_code"):
        return int(result.get_status_code()), result.get_payload()
    return 200, result


def request_parameter(fn):
    """Name of the parameter annotated Request, or None."""
    for name, p in inspect.signature(fn).parameters.items():
        ann = p.annotation
        label = ann if isinstance(ann, str) else getattr(ann, "__name__", "")
        if label.split(".")[-1] == "Request":
            return name
    return None


def build_request(ev):
    from cactuskit import Request  # needs cactuskit 0.3 or later

    http = ev.get("http") or {}
    if http.get("raw"):
        headers = {k.lower(): ", ".join(v) for k, v in (http.get("header") or {}).items()}
        body = base64.b64decode(http.get("body") or "")
    else:  # the platform decoded the input; show it as JSON
        headers = dict(ev.get("headers") or {})
        body = b"" if ev.get("payload") is None else json.dumps(ev["payload"]).encode("utf-8")
    return Request(
        method=http.get("method", "GET"),
        path=http.get("path", "/"),
        query_string=http.get("query", ""),
        headers=headers,
        body=body,
        path_params=dict(ev.get("params") or {}),
    )


def raw_arguments(fn, request):
    name = request_parameter(fn)
    if name is None:
        raise TypeError("function has no parameter annotated Request")
    accepted = inspect.signature(fn).parameters
    kwargs = {k: v for k, v in request.path_params.items() if k in accepted}
    kwargs[name] = request
    return kwargs


def json_arguments(payload, params):
    kwargs = dict(payload) if isinstance(payload, dict) else {}
    kwargs.update(params or {})
    return kwargs


CHUNK = 1 << 20  # a protocol line has a limit; larger parts are cut


def whole(response):
    return getattr(response, "chunks", None) is None


class Reply:
    """
    Sends the parts of a response whose body is an iterator (its "chunks").
    A platform that did not ask for parts gets them as one body.
    """

    streamed = False
    size = 0

    def __init__(self, out, ev):
        self.out, self.ev = out, ev

    def send(self, line):
        self.out.write(json.dumps({"id": self.id, **line}) + "\n")
        self.out.flush()

    def begin(self, response):
        self.id, self.wanted, self.limit = self.ev.get("id"), self.ev.get("stream"), self.ev.get("max_response")
        self.parts = []
        if self.wanted:
            status, headers = response.head()
            self.send({"stream": {"status": status, "header": {k: [v] for k, v in headers.items()}}})
            self.streamed = True

    def part(self, data):
        if not isinstance(data, (str, bytes)):
            raise TypeError(f"a streamed body is made of str and bytes, not {type(data).__name__}")
        if not self.wanted:
            data = data.encode("utf-8") if isinstance(data, str) else data
            self.size += len(data)
            if self.limit and self.size > self.limit:
                raise ValueError(f"response is larger than {self.limit} bytes (call.max_response)")
            self.parts.append(data)
            return
        for i in range(0, len(data), CHUNK):
            piece = data[i:i + CHUNK]
            if isinstance(piece, str):
                self.send({"chunk": piece})
            else:
                self.send({"chunk64": base64.b64encode(piece).decode("ascii")})

    def end(self, response):
        """What is left to answer with after the last part."""
        status, headers = response.head()
        return type(response)(b"" if self.streamed else b"".join(self.parts), status, headers)

    def stream(self, response):
        self.begin(response)
        if hasattr(response.chunks, "__aiter__"):
            wait(self.drain(response.chunks))
        else:
            for data in response.chunks:
                self.part(data)
        return self.end(response)

    async def stream_async(self, response):
        self.begin(response)
        if hasattr(response.chunks, "__aiter__"):
            await self.drain(response.chunks)
        else:
            for data in response.chunks:
                self.part(data)
        return self.end(response)

    async def drain(self, chunks):
        async for data in chunks:
            self.part(data)


def invoke(fn, chain, ev, reply):
    raw = (ev.get("http") or {}).get("raw")
    if chain is None:
        if raw:
            result = fn(**raw_arguments(fn, build_request(ev)))
        else:
            result = fn(**json_arguments(ev.get("payload"), ev.get("params")))
        if inspect.isawaitable(result):
            result = wait(result)
        return result if whole(result) else reply.stream(result)

    original = build_request(ev)

    def arguments(request):
        if raw:
            return raw_arguments(fn, request)
        # A middleware may have replaced the input.
        payload = ev.get("payload") if request.body is original.body else request.json()
        return json_arguments(payload, request.path_params)

    return chain.serve(original, arguments, reply)


def hand_over(identity):
    """Gives cactuskit the pass of the current call. A version that cannot call
    Cactus does not have the module."""
    platform = sys.modules.get("cactuskit.platform")
    if platform is not None:
        platform._pass = identity


def encode_raw(response):
    """The wire form of a cactuskit.Response."""
    status, headers, body = response.encode()
    return status, {"header": {k: [v] for k, v in headers.items()},
                    "body": base64.b64encode(body).decode("ascii")}


def main():
    # The protocol owns the real stdout. Duplicate it, then point fd 1 (and so
    # print() and C-level writes) at stderr: user output becomes log lines and can
    # never corrupt the protocol stream.
    out = os.fdopen(os.dup(1), "w", buffering=1)
    os.dup2(2, 1)
    sys.stdout = sys.stderr
    t0 = time.perf_counter()
    module, fn, controller = load(os.environ["CACTUS_TARGET"])
    chain = chain_of(module, fn, controller)
    ready = json.dumps({"ready": True, "init_ms": round((time.perf_counter() - t0) * 1000, 3)}) + "\n"
    out.write(ready)
    out.flush()
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        ev = json.loads(line)
        if ev.get("ping"):
            out.write(ready)
            out.flush()
            continue
        hand_over(ev.get("identity"))
        start = time.perf_counter()
        try:
            reply = Reply(out, ev)
            result = invoke(fn, chain, ev, reply)
            if reply.streamed:
                res = {"id": ev.get("id"), "status": int(result.status), "payload": None, "error": None}
            elif getattr(result, "_cactus_raw", False):
                status, raw = encode_raw(result)
                res = {"id": ev.get("id"), "status": status, "payload": None, "http": raw, "error": None}
            else:
                status, body = unwrap(result)
                res = {"id": ev.get("id"), "status": status, "payload": body, "error": None}
        except Exception as e:  # sanitized unless debug is on
            err = {"code": "handler_error", "message": "function raised an exception"}
            if DEBUG or ev.get("debug"):
                err = {"code": "handler_error", "message": str(e), "stack": traceback.format_exc()}
            else:
                traceback.print_exc(file=sys.stderr)
            res = {"id": ev.get("id"), "status": 500, "payload": None, "error": err}
        res["handler_ms"] = round((time.perf_counter() - start) * 1000, 3)
        hand_over(None)
        # Marks the end of this invocation's log lines, so the platform can
        # attribute every line before the result is read (stdout and stderr are
        # separate pipes and arrive in no fixed order).
        sys.stderr.write("\x1fcactus-done " + str(ev.get("id")) + "\n")
        sys.stderr.flush()
        out.write(json.dumps(res, default=str) + "\n")
        out.flush()


if __name__ == "__main__":
    main()

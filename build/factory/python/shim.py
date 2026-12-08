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
A line {"ping": true} is answered with the same ready line again: a client that
attaches late (kubectl attach) would otherwise miss the first one.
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


def load(target):
    module_name, _, attr = target.partition(":")
    mod = importlib.import_module(module_name)
    obj = mod
    parts = attr.split(".")
    if len(parts) == 2:  # Controller.method
        obj = getattr(mod, parts[0])()
        obj = getattr(obj, parts[1])
    else:
        obj = getattr(mod, parts[0])
    return obj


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


def raw_arguments(fn, ev):
    from cactuskit import Request  # needs cactuskit 0.3 or later

    http = ev["http"]
    params = ev.get("params") or {}
    request = Request(
        method=http.get("method", "GET"),
        path=http.get("path", "/"),
        query_string=http.get("query", ""),
        headers={k.lower(): ", ".join(v) for k, v in (http.get("header") or {}).items()},
        body=base64.b64decode(http.get("body") or ""),
        path_params=dict(params),
    )
    name = request_parameter(fn)
    if name is None:
        raise TypeError("function has no parameter annotated Request")
    accepted = inspect.signature(fn).parameters
    kwargs = {k: v for k, v in params.items() if k in accepted}
    kwargs[name] = request
    return kwargs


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
    fn = load(os.environ["CACTUS_TARGET"])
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
        start = time.perf_counter()
        try:
            if (ev.get("http") or {}).get("raw"):
                kwargs = raw_arguments(fn, ev)
            else:
                payload = ev.get("payload")
                kwargs = dict(payload) if isinstance(payload, dict) else {}
                kwargs.update(ev.get("params") or {})
            result = fn(**kwargs)
            if getattr(result, "_cactus_raw", False):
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
        # Marks the end of this invocation's log lines, so the platform can
        # attribute every line before the result is read (stdout and stderr are
        # separate pipes and arrive in no fixed order).
        sys.stderr.write("\x1fcactus-done " + str(ev.get("id")) + "\n")
        sys.stderr.flush()
        out.write(json.dumps(res, default=str) + "\n")
        out.flush()


if __name__ == "__main__":
    main()

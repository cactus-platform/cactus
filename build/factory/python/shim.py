"""Cactus Python shim: runs one function and speaks the Cactus wire protocol.

Protocol (newline-delimited JSON on stdin/stdout, logs on stderr; user stdout is
redirected to stderr so print() shows up as logs):
  in : {"id": "...", "payload": {...}, "headers": {...}, "params": {...}, "debug": false}
       params are the path parameters of the route; they are passed to the function
       as arguments and win over a payload key of the same name.
  out: {"id": "...", "status": 200, "payload": ..., "error": null, "handler_ms": 1.2}
A first line {"ready": true, "init_ms": 12.3} is written once the function is loaded.
A line {"ping": true} is answered with the same ready line again: a client that
attaches late (kubectl attach) would otherwise miss the first one.
"""
import importlib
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
            payload = ev.get("payload")
            kwargs = dict(payload) if isinstance(payload, dict) else {}
            kwargs.update(ev.get("params") or {})
            status, body = unwrap(fn(**kwargs))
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

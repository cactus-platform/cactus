"""Static analyzer: finds @cactuize functions and @cactuize_controller classes.

Usage: python3 -I analyze.py <root>
Prints a JSON document matching the Go lookup.Result type. Nothing is executed.
"""
import ast
import json
import os
import sys

BINDINGS = {"http", "websocket", "graphql", "cli", "kafka", "cron", "grpc", "webhook", "queue", "response", "function"}
POS = {
    "http": ["method", "path"], "websocket": ["path"], "graphql": ["query", "mutation"], "cli": ["command"],
    "kafka": ["topic"], "cron": ["schedule"], "grpc": ["method"], "webhook": ["target"],
    "queue": ["name"], "function": ["name"], "response": [],
}


METHODS = {"ANY", "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}


class Unresolved(Exception):
    pass


def ev(node):
    """Evaluate a literal-ish expression into plain JSON-able values."""
    if isinstance(node, ast.Constant):
        return node.value
    if isinstance(node, (ast.List, ast.Tuple)):
        return [ev(e) for e in node.elts]
    if isinstance(node, ast.Dict):
        if None in node.keys:
            raise Unresolved("**")
        return {ev(k): ev(v) for k, v in zip(node.keys, node.values)}
    if isinstance(node, ast.Name):
        return {"$ref": node.id}
    if isinstance(node, ast.Attribute):
        return {"$ref": node.attr}
    if isinstance(node, ast.Call):
        fn = node.func.id if isinstance(node.func, ast.Name) else getattr(node.func, "attr", None)
        args = [ev(a) for a in node.args]
        kwargs = {k.arg: ev(k.value) for k in node.keywords if k.arg}
        if fn in BINDINGS:
            params = {}
            for name, val in zip(POS[fn], args):
                params[name] = val if has_ref(val) else str(val)
            for k, v in kwargs.items():
                params[k] = v if has_ref(v) else str(v)
            if fn == "http" and isinstance(params.get("method"), str):
                params["method"] = params["method"].upper()
            return {"$binding": fn, "params": params}
        if fn == "parallel":
            return {"$parallel": args}
        if fn in ("Resources", "Optimize", "scoped", "Network"):
            return {"$call": fn, "args": args, "kwargs": kwargs}
    raise Unresolved(ast.dump(node)[:60])


def ref_name(v):
    if isinstance(v, str):
        return v
    if isinstance(v, dict) and "$ref" in v:
        return v["$ref"]
    return str(v)


def middlewares(v):
    """Names in declaration order, and the names of each parallel group."""
    names, groups = [], []
    for m in v or []:
        if isinstance(m, dict) and "$parallel" in m:
            group = [ref_name(x) for x in m["$parallel"]]
            groups.append(group)
            names += group
        else:
            names.append(ref_name(m))
    return names, groups


def is_function(node):
    return isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef))


def check_order(chain, fn, functions, path, line, diags):
    """
    A sync middleware cannot wait for what runs after it when that is async.
    functions are those of the file; imported ones are checked when the function starts.
    """
    later = isinstance(fn, ast.AsyncFunctionDef)
    for m in reversed(chain or []):
        if isinstance(m, dict) and "$parallel" in m:
            later = later or any(isinstance(functions.get(ref_name(x)), ast.AsyncFunctionDef) for x in m["$parallel"])
            continue
        declared = functions.get(ref_name(m))
        if isinstance(declared, ast.AsyncFunctionDef):
            later = True
        elif declared is not None and later:
            diags.append({"severity": "error", "code": "PY003", "file": path, "line": line,
                          "message": f"middleware '{ref_name(m)}' must be async: it runs before async code"})


def bindings(v):
    out = []
    for b in v or []:
        if isinstance(b, dict) and "$binding" in b:
            kind = "function" if b["$binding"] == "function" else b["$binding"]
            out.append({"kind": kind, "params": b["params"]})
    return out


def decorator_call(dec, name):
    if isinstance(dec, ast.Call):
        f = dec.func
        n = f.id if isinstance(f, ast.Name) else getattr(f, "attr", None)
        return dec if n == name else None
    if isinstance(dec, (ast.Name, ast.Attribute)):
        n = dec.id if isinstance(dec, ast.Name) else dec.attr
        return ast.Call(func=dec, args=[], keywords=[]) if n == name else None
    return None


# The options of cactuize and cactuize_controller, positional ones first.
POSITIONAL = {"cactuize": ["protocol", "method", "auth", "middleware", "args_mtable"], "cactuize_controller": ["prefix"]}
# Recorded by the library and not acted on by the platform: their value does not matter.
UNUSED = {"exits", "on_error", "pre", "post", "then", "optimize", "debug", "env", "secrets",
          "args_mtable"}
OPTIONS = {
    "cactuize": UNUSED | {"protocol", "stateful", "method", "auth", "entries", "middlewares", "resources", "concurrency", "warm",
                          "isolation", "network", "id", "renamed_from", "visibility", "scopes", "attributes", "cache", "vary"},
    "cactuize_controller": {"prefix", "middlewares", "pre", "resources", "isolation", "network", "optimize"},
}


def kwargs_of(call, diags, path, name="cactuize"):
    """
    The options of a decorator call. One that is unknown, or whose value cannot
    be read without running the code, is an error: dropping it would deploy
    something else than what was written.
    """
    def error(code, node, message):
        diags.append({"severity": "error", "code": code, "message": message, "file": path, "line": node.lineno})

    given = list(zip(POSITIONAL[name], call.args)) + [(kw.arg, kw.value) for kw in call.keywords]
    out = {}
    for option, value in given:
        if option is None:
            error("PY005", value, "options must be written out: **options cannot be read")
            continue
        if option not in OPTIONS[name]:
            hint = {"middleware": "; use middlewares=[...]", "labels": "; use attributes={...}"}.get(option, "")
            error("PY004", value, f"unknown option '{option}'{hint}")
            continue
        try:
            out[option] = ev(value)
        except Unresolved:
            if option == "auth":  # it still runs, only its name is unknown
                out[option] = "custom"
            elif option not in UNUSED:
                out[option] = None
        problem = None if option in UNUSED or option == "auth" else misread(option, out.get(option))
        if problem:
            out.pop(option, None)
            error("PY002" if option == "middlewares" else "PY005", value, problem)
    return out


def misread(option, v):
    """Why the value of an option cannot be used, or None."""
    if option == "middlewares":
        return None if is_chain(v) else (
            "'middlewares' must be a list of function names and parallel(...) groups of names")
    if v is None:
        return f"'{option}' must be written as a literal value"
    if option == "method":
        return None if ref_name(v).upper() in METHODS else f"unknown method '{ref_name(v)}'"
    if option == "protocol":
        return None if ref_name(v) in ("HTTP", "WS") else "'protocol' must be ApiProtocol.HTTP or ApiProtocol.WS"
    if option == "stateful":
        return None if isinstance(v, bool) else "'stateful' must be True or False"
    if option in ("warm", "concurrency"):
        whole = isinstance(v, int) and not isinstance(v, bool) and v >= 0
        return None if whole else f"'{option}' must be a whole number"
    if option in ("visibility", "scopes", "vary"):
        fine = isinstance(v, str) or isinstance(v, list) and all(isinstance(x, str) for x in v)
        return None if fine else f"'{option}' must be a literal string or a list of them"
    if option == "attributes":
        return None if isinstance(v, dict) and is_attribute(v) else (
            "'attributes' must be a dict with literal text, numbers, booleans, lists of text or dicts")
    if option == "entries":
        fine = isinstance(v, list) and all(isinstance(b, dict) and "$binding" in b for b in v)
        return None if fine and not has_ref(v) else "'entries' must be a list like [http(\"GET\", \"/\")] with literal values"
    if option == "resources":
        fine = isinstance(v, dict) and v.get("$call") == "Resources"
        return None if fine and not has_ref(v) else "'resources' must be Resources(...) with literal values"
    if option == "network" and isinstance(v, dict) and "$call" in v and not has_ref(v):
        return None
    return None if isinstance(v, str) else f"'{option}' must be written as a literal string"


def is_attribute(v):
    if isinstance(v, dict):
        return "$ref" not in v and "$call" not in v and all(isinstance(k, str) and is_attribute(x) for k, x in v.items())
    if isinstance(v, list):
        return all(isinstance(x, str) for x in v)
    return isinstance(v, (str, bool, int, float))


def listed(v):
    """A string as a list of one, and None when the option is not given."""
    return [v] if isinstance(v, str) else v


def has_ref(v):
    if isinstance(v, dict):
        return "$ref" in v or any(has_ref(x) for x in v.values())
    return isinstance(v, list) and any(has_ref(x) for x in v)


def is_chain(v):
    def named(x):
        return isinstance(x, str) or (isinstance(x, dict) and "$ref" in x)

    def group(x):
        return isinstance(x, dict) and bool(x.get("$parallel")) and all(named(y) for y in x["$parallel"])

    return isinstance(v, list) and all(named(x) or group(x) for x in v)


def resources(v):
    if isinstance(v, dict) and v.get("$call") == "Resources":
        k = dict(zip(("cpu", "memory", "timeout", "max_concurrency", "pin"), v["args"]), **v["kwargs"])
        r = {x: k[x] for x in ("cpu", "memory", "timeout") if x in k}
        if "max_concurrency" in k:
            r["max_concurrency"] = k["max_concurrency"]
        if "pin" in k:
            r["pin"] = [str(p) for p in k["pin"]]
        return r
    return {}


def network_mode(v):
    if isinstance(v, str):
        return v
    if isinstance(v, dict) and v.get("$call") == "scoped":
        return "scoped"
    if isinstance(v, dict) and v.get("$call") == "Network" and v["args"]:
        return str(v["args"][0])
    return ""


def optimize_mode(v):
    if isinstance(v, dict) and v.get("$call") == "Optimize":
        if v["args"]:
            return str(v["args"][0])
        return str(v["kwargs"].get("mode", "suggest"))
    return ""


def params_of(fn, skip_self):
    args = fn.args
    pos = args.posonlyargs + args.args
    defaults = [None] * (len(pos) - len(args.defaults)) + list(args.defaults)
    out = []
    for i, (a, d) in enumerate(zip(pos, defaults)):
        if i == 0 and skip_self and a.arg in ("self", "cls"):
            continue
        out.append({"name": a.arg, "type": type_name(a.annotation), "required": d is None})
    for a, d in zip(args.kwonlyargs, args.kw_defaults):
        out.append({"name": a.arg, "type": type_name(a.annotation), "required": d is None})
    return out


def type_name(ann):
    if ann is None:
        return "any"
    n = ann.id if isinstance(ann, ast.Name) else getattr(ann, "attr", None) or (
        ann.value.id if isinstance(ann, ast.Subscript) and isinstance(ann.value, ast.Name) else "any")
    return {"str": "string", "int": "number", "float": "number", "bool": "bool",
            "dict": "object", "Dict": "object", "list": "array", "List": "array"}.get(n, "object" if n != "any" else "any")


def request_parameter(fn):
    """Name of the parameter annotated Request (cactuskit.Request), or None."""
    for a in fn.args.posonlyargs + fn.args.args + fn.args.kwonlyargs:
        ann = a.annotation
        if isinstance(ann, ast.Constant) and isinstance(ann.value, str):
            label = ann.value
        else:
            label = getattr(ann, "id", None) or getattr(ann, "attr", None) or ""
        if label.split(".")[-1] == "Request":
            return a.arg
    return None


def build_spec(fn, cdec, path, diags, functions, controller=None):
    kw = kwargs_of(cdec, diags, path)
    names, groups = middlewares(kw.get("middlewares"))
    chain = (controller["chain"] if controller else []) + (kw.get("middlewares") or [])
    check_order(chain, fn, functions, path, fn.lineno, diags)
    raw = request_parameter(fn)
    entries = bindings(kw.get("entries"))
    socket = ref_name(kw.get("protocol")) == "WS" or any(e["kind"] == "websocket" for e in entries)
    if socket:
        for e in entries:
            e["params"].setdefault("path", "/")
        entries = entries or [{"kind": "websocket", "params": {"path": "/"}}]
        if raw or len(params_of(fn, bool(controller))) != 1:
            diags.append({"severity": "error", "code": "PY006", "file": path, "line": fn.lineno,
                          "message": f"{fn.name}: a WebSocket function takes one argument, a SocketEvent, "
                                     "or a Socket when it is stateful"})
    if not entries:
        m = kw.get("method")
        # A function taking the request serves every method and path by default.
        method = ref_name(m) if m else ("ANY" if raw else "GET")
        entries = [{"kind": "http", "params": {"method": method.upper(), "path": "/{path...}" if raw else "/"}}]
    if raw:
        for e in entries:
            if e["kind"] == "http":
                e["params"]["request"] = "raw"
    ctl = controller["name"] if controller else ""
    spec = {
        "name": f"{ctl}.{fn.name}" if ctl else fn.name,
        "controller": ctl, "prefix": controller["prefix"] if controller else "", "file": path, "line": fn.lineno,
        "args": [] if socket else [p for p in params_of(fn, bool(controller)) if p["name"] != raw],
        "return": type_name(fn.returns) if fn.returns else "",
        "entries": entries,
        "exits": bindings(kw.get("exits")),
        "on_error": bindings(kw.get("on_error")),
        "pre": [ref_name(x) for x in kw.get("pre") or []],
        "post": [ref_name(x) for x in kw.get("post") or []],
        "middlewares": names,
        "middleware_groups": groups,
        "auth": ref_name(kw["auth"]) if kw.get("auth") else "",
        "then": [ref_name(x) for x in kw.get("then") or []],
        "isolation": kw.get("isolation") or "",
        "network": network_mode(kw.get("network")),
        "optimize": optimize_mode(kw.get("optimize")),
        "warm": kw.get("warm") or 0,
        "warm_declared": "warm" in kw,
        "description": ast.get_docstring(fn) or "",
        "visibility": listed(kw.get("visibility")),
        "scopes": listed(kw.get("scopes")),
        "attributes": kw.get("attributes"),
        "stateful": bool(kw.get("stateful")),
        "cache": kw.get("cache") or "",
        "vary": listed(kw.get("vary")),
        "resources": resources(kw.get("resources")),
        "renamed_from": kw.get("renamed_from") or "",
        "id": kw.get("id") or "",
    }
    if kw.get("concurrency") and "max_concurrency" not in spec["resources"]:
        spec["resources"]["max_concurrency"] = kw["concurrency"]
    if controller:
        spec["middlewares"] = controller["middlewares"] + spec["middlewares"]
        spec["middleware_groups"] = controller["groups"] + spec["middleware_groups"]
        spec["pre"] = controller["pre"] + spec["pre"]
        for key in ("isolation", "network", "optimize"):
            if not spec[key]:
                spec[key] = controller[key]
        for k, v in controller["resources"].items():
            spec["resources"].setdefault(k, v)
    return spec


def analyze_file(path, rel, controllers, diags):
    try:
        tree = ast.parse(open(path, encoding="utf-8").read(), filename=rel)
    except SyntaxError as e:
        diags.append({"severity": "error", "code": "PY001", "message": f"syntax error: {e.msg}",
                      "file": rel, "line": e.lineno or 0})
        return
    functions = {n.name: n for n in tree.body if is_function(n)}
    for node in tree.body:
        if isinstance(node, ast.ClassDef):
            cdec = next((d for d in (decorator_call(x, "cactuize_controller") for x in node.decorator_list) if d), None)
            if cdec is None:
                continue
            kw = kwargs_of(cdec, diags, rel, "cactuize_controller")
            names, groups = middlewares(kw.get("middlewares"))
            ctl = {
                "name": node.name,
                "prefix": kw.get("prefix") or node.name.lower(),
                "middlewares": names,
                "groups": groups,
                "chain": kw.get("middlewares") or [],
                "pre": [ref_name(x) for x in kw.get("pre") or []],
                "isolation": kw.get("isolation") or "",
                "network": network_mode(kw.get("network")),
                "optimize": optimize_mode(kw.get("optimize")),
                "resources": resources(kw.get("resources")),
                "children": [],
            }
            for m in node.body:
                if is_function(m):
                    d = next((x for x in (decorator_call(y, "cactuize") for y in m.decorator_list) if x), None)
                    if d is not None:
                        ctl["children"].append(build_spec(m, d, rel, diags, functions, ctl))
            out = {k: ctl[k] for k in ("name", "prefix", "middlewares", "pre", "children")}
            controllers.append(out)
        elif is_function(node):
            d = next((x for x in (decorator_call(y, "cactuize") for y in node.decorator_list) if x), None)
            if d is not None:
                controllers.append({"name": "", "children": [build_spec(node, d, rel, diags, functions)]})


def main():
    root = sys.argv[1]
    controllers, diags = [], []
    for dirpath, dirs, files in os.walk(root):
        dirs[:] = sorted(d for d in dirs if d not in (".git", "__pycache__", "venv", ".venv", "node_modules"))
        for f in sorted(files):
            if f.endswith(".py"):
                p = os.path.join(dirpath, f)
                analyze_file(p, os.path.relpath(p, root), controllers, diags)
    json.dump({"controllers": controllers, "diagnostics": diags}, sys.stdout)


main()

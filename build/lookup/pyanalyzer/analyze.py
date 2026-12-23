"""Static analyzer: finds @cactuize functions and @cactuize_controller classes.

Usage: python3 -I analyze.py <root>
Prints a JSON document matching the Go lookup.Result type. Nothing is executed.
"""
import ast
import json
import os
import sys

BINDINGS = {"http", "graphql", "cli", "kafka", "cron", "grpc", "webhook", "queue", "response", "function"}
POS = {
    "http": ["method", "path"], "graphql": ["query", "mutation"], "cli": ["command"],
    "kafka": ["topic"], "cron": ["schedule"], "grpc": ["method"], "webhook": ["target"],
    "queue": ["name"], "function": ["name"], "response": [],
}


class Unresolved(Exception):
    pass


def ev(node):
    """Evaluate a literal-ish expression into plain JSON-able values."""
    if isinstance(node, ast.Constant):
        return node.value
    if isinstance(node, (ast.List, ast.Tuple)):
        return [ev(e) for e in node.elts]
    if isinstance(node, ast.Dict):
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
                params[name] = str(val)
            for k, v in kwargs.items():
                params[k] = str(v)
            if fn == "http" and "method" in params:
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


def kwargs_of(call, diags, path):
    out = {}
    for kw in call.keywords:
        if kw.arg is None:
            continue
        try:
            out[kw.arg] = ev(kw.value)
        except Unresolved:
            if kw.arg == "auth":  # it still runs, only its name is unknown
                out[kw.arg] = "custom"
                continue
            if kw.arg == "middlewares":
                out[kw.arg] = None
                continue
            diags.append({"severity": "warning", "code": "CFG001",
                          "message": f"argument '{kw.arg}' is not a literal; needs spec export",
                          "file": path, "line": kw.value.lineno})
    if "middlewares" in out and not is_chain(out["middlewares"]):
        out["middlewares"] = []
        diags.append({"severity": "error", "code": "PY002", "file": path, "line": call.lineno,
                      "message": "'middlewares' must be a list of function names and parallel(...) groups of names"})
    return out


def is_chain(v):
    def named(x):
        return isinstance(x, str) or (isinstance(x, dict) and "$ref" in x)

    def group(x):
        return isinstance(x, dict) and bool(x.get("$parallel")) and all(named(y) for y in x["$parallel"])

    return isinstance(v, list) and all(named(x) or group(x) for x in v)


def resources(v):
    if isinstance(v, dict) and v.get("$call") == "Resources":
        k = v["kwargs"]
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
        "args": [p for p in params_of(fn, bool(controller)) if p["name"] != raw],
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
            kw = kwargs_of(cdec, diags, rel)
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

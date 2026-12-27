"""Static analyzer: finds the functions and classes decorated with @cactuize.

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
    "kafka": ["topic"], "cron": ["schedule", "timezone"], "grpc": ["method"], "webhook": ["provider", "secret", "path"],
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
            if fn == "webhook":
                params.setdefault("path", "/")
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


def destination(v):
    """A queue or a function, which may be given as itself or by its name. None for anything else."""
    if isinstance(v, dict) and "$binding" in v:
        fine = v["$binding"] in ("queue", "function") and set(v["params"]) == {"name"} and not has_ref(v)
        return {"kind": v["$binding"], "params": v["params"]} if fine else None
    named = isinstance(v, str) or isinstance(v, dict) and set(v) == {"$ref"}
    return {"kind": "function", "params": {"name": ref_name(v)}} if named else None


def destinations(v):
    """None when the code says nothing, unlike an empty list."""
    return None if v is None else [destination(d) for d in (v if isinstance(v, list) else [v])]


def decorator_call(dec, name):
    if isinstance(dec, ast.Call):
        f = dec.func
        n = f.id if isinstance(f, ast.Name) else getattr(f, "attr", None)
        return dec if n == name else None
    if isinstance(dec, (ast.Name, ast.Attribute)):
        n = dec.id if isinstance(dec, ast.Name) else dec.attr
        return ast.Call(func=dec, args=[], keywords=[]) if n == name else None
    return None


# Recorded by the library and not acted on by the platform: their value does not matter.
UNUSED = {"optimize", "debug", "env", "secrets", "args_mtable"}
# What a class can say for its methods, and a method for itself.
SHARED = {"auth", "middlewares", "resources", "warm", "isolation", "network", "visibility", "scopes", "attributes",
          "optimize", "retries", "on_success", "on_error"}
OPTIONS = {
    "function": SHARED | UNUSED | {"protocol", "stateful", "method", "triggers", "entries", "concurrency", "id",
                                   "renamed_from", "cache", "vary", "workflow"},
    "class": SHARED | {"prefix"},
}
# In this order when they are not written by name. The former name of the decorator of a
# class took its prefix that way.
POSITIONAL = {"cactuize": ["protocol", "method", "auth", "middleware", "args_mtable"], "cactuize_controller": ["prefix"]}
HINTS = {"middleware": "; use middlewares=[...]", "labels": "; use attributes={...}",
         **{k: ": it never had an effect, and was removed" for k in ("exits", "then", "pre", "post")}}


def kwargs_of(call, diags, path, on="function", name="cactuize"):
    """
    The options of a decorator call, on a function or a class. One that is unknown,
    or whose value cannot be read without running the code, is an error: dropping it
    would deploy something else than what was written.
    """
    def error(code, node, message):
        diags.append({"severity": "error", "code": code, "message": message, "file": path, "line": node.lineno})

    positional = [] if on == "class" and name == "cactuize" else POSITIONAL[name]
    for extra in call.args[len(positional):]:
        error("PY005", extra, "options must be written by name, such as prefix=\"admin\"")
    given = list(zip(positional, call.args)) + [(kw.arg, kw.value) for kw in call.keywords]
    out = {}
    for option, value in given:
        if option is None:
            error("PY005", value, "options must be written out: **options cannot be read")
            continue
        if option not in OPTIONS[on]:
            if on == "class" and option in OPTIONS["function"]:
                error("PY004", value, f"'{option}' is for the methods of a class, not for the class")
            elif option == "prefix":
                error("PY004", value, "'prefix' is for classes; the path of a function is in its triggers")
            else:
                error("PY004", value, f"unknown option '{option}'{HINTS.get(option, '')}")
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
    if "triggers" in out and "entries" in out:
        error("PY007", call, "'entries' is the former name of 'triggers': use only triggers=[...]")
    if "entries" in out:
        out.setdefault("triggers", out.pop("entries"))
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
    if option in ("stateful", "workflow"):
        return None if isinstance(v, bool) else f"'{option}' must be True or False"
    if option in ("on_success", "on_error"):
        fine = all(d is not None for d in map(destination, v if isinstance(v, list) else [v]))
        return None if fine else f"'{option}' must be a list of queue(\"name\") and functions"
    if option in ("warm", "concurrency", "retries"):
        whole = isinstance(v, int) and not isinstance(v, bool) and v >= 0
        return None if whole else f"'{option}' must be a whole number"
    if option in ("visibility", "scopes", "vary"):
        fine = isinstance(v, str) or isinstance(v, list) and all(isinstance(x, str) for x in v)
        return None if fine else f"'{option}' must be a literal string or a list of them"
    if option == "attributes":
        return None if isinstance(v, dict) and is_attribute(v) else (
            "'attributes' must be a dict with literal text, numbers, booleans, lists of text or dicts")
    if option in ("triggers", "entries"):
        fine = isinstance(v, list) and v and all(isinstance(b, dict) and "$binding" in b for b in v)
        return None if fine and not has_ref(v) else f"'{option}' must be a list like [http(\"GET\", \"/\")] with literal values"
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


def shared_options(kw):
    """What a class can say as well as a function, in the neutral form."""
    names, groups = middlewares(kw.get("middlewares"))
    return {
        "middlewares": names,
        "middleware_groups": groups,
        "auth": ref_name(kw["auth"]) if kw.get("auth") else "",
        "isolation": kw.get("isolation") or "",
        "network": network_mode(kw.get("network")),
        "optimize": optimize_mode(kw.get("optimize")),
        "warm": kw.get("warm") or 0,
        "warm_declared": "warm" in kw,
        "visibility": listed(kw.get("visibility")),
        "scopes": listed(kw.get("scopes")),
        "attributes": kw.get("attributes"),
        "resources": resources(kw.get("resources")),
        "retries": kw.get("retries"),
        "on_success": destinations(kw.get("on_success")),
        "on_error": destinations(kw.get("on_error")),
    }


def build_spec(fn, cdec, path, diags, functions, controller=None):
    """controller is the class of a method: its name, and its chain of middlewares."""
    kw = kwargs_of(cdec, diags, path)
    chain = (controller["chain"] if controller else []) + (kw.get("middlewares") or [])
    check_order(chain, fn, functions, path, fn.lineno, diags)
    raw = request_parameter(fn)
    entries = bindings(kw.get("triggers"))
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
        method = ref_name(m) if m else ("ANY" if raw else "POST" if kw.get("workflow") else "GET")
        entries = [{"kind": "http", "params": {"method": method.upper(), "path": "/{path...}" if raw else "/"}}]
    if raw:
        for e in entries:
            if e["kind"] == "http":
                e["params"]["request"] = "raw"
    ctl = controller["name"] if controller else ""
    spec = {
        **shared_options(kw),
        "name": f"{ctl}.{fn.name}" if ctl else fn.name,
        "file": path, "line": fn.lineno,
        "args": [] if socket else [p for p in params_of(fn, bool(controller)) if p["name"] != raw],
        "return": type_name(fn.returns) if fn.returns else "",
        "entries": entries,
        "description": ast.get_docstring(fn) or "",
        "stateful": bool(kw.get("stateful")),
        "cache": kw.get("cache") or "",
        "vary": listed(kw.get("vary")),
        "renamed_from": kw.get("renamed_from") or "",
        "id": kw.get("id") or "",
    }
    if kw.get("workflow"):
        spec["workflow"] = {"code": True}
    if kw.get("concurrency") and "max_concurrency" not in spec["resources"]:
        spec["resources"]["max_concurrency"] = kw["concurrency"]
    return spec


# What a chain can say besides its steps.
CHAIN_OPTIONS = {"triggers", "visibility", "description", "on_success", "on_error", "id", "renamed_from"}


def imported(tree):
    """How a file names what it imports: {"send": "cactuskit.chain"}."""
    out = {}
    for node in ast.walk(tree):
        if isinstance(node, ast.ImportFrom) and node.module and not node.level:
            out.update({a.asname or a.name: f"{node.module}.{a.name}" for a in node.names})
        elif isinstance(node, ast.ImportFrom):
            out.update({a.asname or a.name: f".{a.name}" for a in node.names})
        elif isinstance(node, ast.Import):
            out.update({a.asname or a.name: a.name for a in node.names})
    return out


def is_workflow(node, names):
    """Whether node is a call of cactuskit's chain. Others have one too, such as itertools."""
    if not isinstance(node, ast.Call):
        return False
    f = node.func
    if isinstance(f, ast.Attribute) and isinstance(f.value, ast.Name):
        return names.get(f.value.id) == "cactuskit" and f.attr == "chain"
    return isinstance(f, ast.Name) and names.get(f.id) == "cactuskit.chain"


def build_chain(name, call, rel, diags, names):
    """The workflow of ``name = chain("a", parallel("b", "c"))``: each step gets the result of the one before."""
    def error(code, node, message):
        diags.append({"severity": "error", "code": code, "message": f"{name}: {message}", "file": rel, "line": node.lineno})

    def called(node):
        if isinstance(node, ast.Constant) and isinstance(node.value, str):
            return node.value
        if isinstance(node, ast.Name):
            return names.get(node.id, node.id).split(".")[-1]
        if isinstance(node, ast.Attribute) and isinstance(node.value, ast.Name):
            of = node.value.id
            # Class.method is the name of a method, and module.function that of a function.
            return node.attr if of in names and not of[:1].isupper() else f"{names.get(of, of).split('.')[-1]}.{node.attr}"
        error("PY005", node, "the steps of a chain are functions, their names, or parallel(...) of them")
        return None

    kw = {}
    for k in call.keywords:
        if k.arg not in CHAIN_OPTIONS:
            error("PY004", k.value, f"unknown option '{k.arg}' of chain" if k.arg else "options must be written out: **options cannot be read")
            continue
        try:
            v = ev(k.value)
        except Unresolved:
            v = None
        problem = misread(k.arg, v)
        if problem:
            error("PY005", k.value, problem)
        else:
            kw[k.arg] = v

    steps, taken = [], set()
    before, given = [], None  # the names of the last steps, and the input that they make
    for arg in call.args:
        together = isinstance(arg, ast.Call) and getattr(arg.func, "id", getattr(arg.func, "attr", "")) == "parallel"
        members = arg.args if together else [arg]
        if not members or together and arg.keywords:
            error("PY005", arg, "parallel takes the functions that run at the same time")
        group = []
        for m in members:
            function = called(m)
            if function is None:
                continue
            base = step = "".join(c if c.isalnum() or c == "_" else "_" for c in function)
            n = 2
            while step in taken:
                step, n = f"{base}_{n}", n + 1
            taken.add(step)
            group.append(step)
            s = {"name": step, "line": m.lineno, "call": function}
            if before:
                s.update(after=before, input=given)
            steps.append(s)
        if group:
            before = group
            given = {g: "${steps.%s}" % g for g in group} if together else "${steps.%s}" % group[0]
    spec = {
        "name": name, "file": rel, "line": call.lineno, "args": [], "entries": bindings(kw.get("triggers")),
        "description": kw.get("description") or "", "visibility": listed(kw.get("visibility")),
        "on_success": destinations(kw.get("on_success")), "on_error": destinations(kw.get("on_error")),
        "id": kw.get("id") or "", "renamed_from": kw.get("renamed_from") or "", "workflow": {"steps": steps},
    }
    if given is not None:
        spec["workflow"]["output"] = given
    return spec


def chains(tree, rel, controllers, diags):
    names, deployed = imported(tree), set()
    for node in tree.body:
        target = None
        if isinstance(node, ast.Assign) and len(node.targets) == 1:
            target = node.targets[0]
        elif isinstance(node, ast.AnnAssign):
            target = node.target
        if isinstance(target, ast.Name) and is_workflow(node.value, names):
            deployed.add(id(node.value))
            controllers.append({"name": "", "children": [build_chain(target.id, node.value, rel, diags, names)]})

    def visit(node, inside):
        for child in ast.iter_child_nodes(node):
            if is_workflow(child, names) and id(child) not in deployed:
                diags.append({"severity": "warning" if inside else "error", "code": "PY008", "file": rel, "line": child.lineno,
                              "message": "a chain must be assigned to a name at the top level of its file, such as order = chain(...)"
                                         + (", so it is not deployed" if inside else "")})
            visit(child, inside or is_function(child))

    visit(tree, False)


def decoration(node, *names):
    """The first of its decorators that has one of the names, with that name."""
    for name in names:
        for d in node.decorator_list:
            call = decorator_call(d, name)
            if call is not None:
                if not hasattr(call, "lineno"):
                    call.lineno = node.lineno
                return call, name
    return None, ""


def build_controller(node, call, name, rel, diags, functions):
    kw = kwargs_of(call, diags, rel, "class", name)
    prefix = kw.get("prefix")
    ctl = {"name": node.name, "chain": kw.get("middlewares") or []}
    children = []
    for m in node.body:
        if is_function(m):
            own, _ = decoration(m, "cactuize")
            if own is not None:
                children.append(build_spec(m, own, rel, diags, functions, ctl))
    if not children:
        diags.append({"severity": "warning", "code": "PY009", "file": rel, "line": node.lineno,
                      "message": f"{node.name} has no method decorated with @cactuize, so nothing of it is deployed"})
    defaults = {**shared_options(kw), "prefix": prefix or node.name.lower(), "file": rel, "line": node.lineno}
    return {"name": node.name, "defaults": defaults, "children": children}


def analyze_file(path, rel, controllers, diags, classes, known, modules):
    try:
        tree = ast.parse(open(path, encoding="utf-8").read(), filename=rel)
    except SyntaxError as e:
        diags.append({"severity": "error", "code": "PY001", "message": f"syntax error: {e.msg}",
                      "file": rel, "line": e.lineno or 0})
        return
    functions = {n.name: n for n in tree.body if is_function(n)}
    for node in tree.body:
        if isinstance(node, ast.ClassDef):
            call, name = decoration(node, "cactuize", "cactuize_controller")
            if call is not None:
                controllers.append(build_controller(node, call, name, rel, diags, functions))
        elif is_function(node):
            call, _ = decoration(node, "cactuize")
            if call is not None:
                controllers.append({"name": "", "children": [build_spec(node, call, rel, diags, functions)]})
    chains(tree, rel, controllers, diags)
    modules[rel] = needs_of(tree, rel, known)
    out_of_reach(tree, rel, diags)
    remember_classes(tree, rel, classes)


def decorated_methods(cls):
    return [m for m in cls.body if is_function(m) and decoration(m, "cactuize")[0] is not None]


def out_of_reach(tree, rel, diags):
    """
    Reports what is decorated where Cactus does not deploy it from. Code inside of a
    function may never run, or belong to a test, so there it is only a warning.
    """
    def report(node, message, inside):
        diags.append({"severity": "warning" if inside else "error", "code": "PY008", "file": rel,
                      "line": node.lineno, "message": message + (", so it is not deployed" if inside else "")})

    def visit(node, top, inside):
        for child in ast.iter_child_nodes(node):
            if isinstance(child, ast.ClassDef):
                methods = decorated_methods(child)
                declared = decoration(child, "cactuize", "cactuize_controller")[0] is not None
                if (declared or methods) and not top:
                    report(child, f"class {child.name} must be at the top level of its file", inside)
                elif methods and not declared:
                    report(methods[0], f"{child.name}.{methods[0].name} is decorated, but its class is not: "
                                       f"decorate {child.name} with @cactuize() too", inside)
                for m in child.body:
                    visit(ast.Module([m], []) if not is_function(m) else m, False, inside or is_function(m))
            elif is_function(child):
                if not top and decoration(child, "cactuize")[0] is not None:
                    report(child, f"function {child.name} must be at the top level of its file", inside)
                visit(child, False, True)
            else:
                visit(child, False, inside)

    visit(tree, True, False)


def remember_classes(tree, rel, classes):
    """Keeps what is needed to follow the parents of a class into other files."""
    module = rel[:-3].replace(os.sep, ".")
    package = module.split(".") if module.endswith("__init__") else module.split(".")[:-1]
    module = module.removesuffix(".__init__")
    names = {}
    for node in ast.walk(tree):
        if isinstance(node, ast.ImportFrom):
            base = package[:len(package) - node.level + 1] if node.level else []
            origin = ".".join(base + ([node.module] if node.module else []))
            for a in node.names:
                names[a.asname or a.name] = (origin, a.name)
    for node in tree.body:
        if isinstance(node, ast.ClassDef):
            names[node.name] = (module, node.name)
            classes[(module, node.name)] = (node, rel, names)


def inherited_methods(classes, diags):
    """Warns about decorated methods that a class only has from a parent."""
    for node, rel, names in classes.values():
        if decoration(node, "cactuize", "cactuize_controller")[0] is None:
            continue
        have = {m.name for m in node.body if is_function(m)}
        todo, seen = [(node, names)], set()
        while todo:
            cls, known = todo.pop(0)
            for b in cls.bases:
                key = known.get(b.id) if isinstance(b, ast.Name) else None
                if key not in classes or key in seen:
                    continue
                seen.add(key)
                parent, _, theirs = classes[key]
                for m in decorated_methods(parent):
                    if m.name not in have:
                        have.add(m.name)
                        diags.append({
                            "severity": "warning", "code": "PY008", "file": rel, "line": node.lineno,
                            "message": f"{node.name} inherits {m.name} from {parent.name}: only {parent.name}.{m.name} "
                                       f"is deployed, not {node.name}.{m.name}"})
                todo.append((parent, theirs))


# Names that load code which is not written as an import.
DYNAMIC = {"importlib", "pkgutil", "runpy", "imp", "zipimport"}
DYNAMIC_CALLS = {"__import__", "exec", "eval", "execfile"}


def resolve(name, known):
    """The files that importing a dotted name runs: its packages, then itself."""
    out, at = [], ""
    for part in name.split("."):
        at = f"{at}/{part}" if at else part
        found = [f for f in (f"{at}/__init__.py", f"{at}.py") if f in known]
        out += found
    return out


def needs_of(tree, rel, known):
    """The project files that a module imports, and why that may not be all of them."""
    package = rel.split("/")[:-1]
    needs = set(resolve(".".join(package), known)) if package else set()
    unknown = ""
    docs = {id(n.value) for n in ast.walk(tree) if isinstance(n, ast.Expr) and isinstance(n.value, ast.Constant)}

    def below(name):  # import * takes what __all__ names, which can be any module of the package
        prefix = name.replace(".", "/") + "/" if name else ""
        return [f for f in known if f.startswith(prefix)] if f"{prefix}__init__.py" in known else []

    for node in ast.walk(tree):
        if isinstance(node, ast.Import):
            for a in node.names:
                needs.update(resolve(a.name, known))
                if a.name.split(".")[0] in DYNAMIC:
                    unknown = unknown or f"line {node.lineno} uses {a.name}"
        elif isinstance(node, ast.ImportFrom):
            base = package[:len(package) - node.level + 1] if node.level else []
            origin = ".".join(base + ([node.module] if node.module else []))
            if not node.level and origin.split(".")[0] in DYNAMIC:
                unknown = unknown or f"line {node.lineno} uses {origin}"
            if origin:
                needs.update(resolve(origin, known))
            for a in node.names:
                needs.update(below(origin) if a.name == "*" else resolve(f"{origin}.{a.name}".strip("."), known))
        elif isinstance(node, ast.Call) and isinstance(node.func, ast.Name) and node.func.id in DYNAMIC_CALLS:
            unknown = unknown or f"line {node.lineno} uses {node.func.id}"
        elif isinstance(node, ast.Attribute) and node.attr in ("path", "meta_path", "path_hooks", "modules") \
                and isinstance(node.value, ast.Name) and node.value.id == "sys":
            unknown = unknown or f"line {node.lineno} uses sys.{node.attr}"
        elif isinstance(node, ast.Constant) and isinstance(node.value, str) and id(node) not in docs:
            text = node.value
            if text.endswith(".py"):
                unknown = unknown or f"line {node.lineno} names a Python file"
            module = text.split(":")[0]
            if ("." in module or ":" in text) and all(p.isidentifier() for p in module.split(".")):
                needs.update(resolve(module, known))  # "app.models" or "app:main", for a framework to load
    needs.discard(rel)
    return {"needs": sorted(needs), "unknown": unknown}


# Python runs these by itself when they are at the root.
STARTUP = ("sitecustomize.py", "usercustomize.py")


def main():
    root = sys.argv[1]
    controllers, diags, classes, modules, found = [], [], {}, {}, []
    for dirpath, dirs, files in os.walk(root):
        dirs[:] = sorted(d for d in dirs if d not in (".git", "__pycache__", "venv", ".venv", "node_modules"))
        for f in sorted(files):
            if f.endswith(".py"):
                p = os.path.join(dirpath, f)
                found.append((p, os.path.relpath(p, root)))
    known = {rel for _, rel in found}
    for p, rel in found:
        analyze_file(p, rel, controllers, diags, classes, known, modules)
    inherited_methods(classes, diags)
    json.dump({"controllers": controllers, "diagnostics": diags, "modules": modules,
               "always": [f for f in STARTUP if f in known]}, sys.stdout)


main()

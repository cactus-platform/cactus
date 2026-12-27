// Static analyzer: finds the functions declared with cactuize of cactuskit.
//
// Reads {"sources": {path: text}, "files": [path], "package": text|null} on standard
// input and prints a JSON document matching the Go lookup.Result type. The source
// is only parsed, never run.
import { createRequire } from "node:module";
import { readFileSync } from "node:fs";
import { posix } from "node:path";

const { parse } = createRequire(import.meta.url)("./babel-parser.cjs");

const METHODS = new Set(["ANY", "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"]);
const STRINGS = new Set(["memory", "cpu", "timeout", "id", "renamedFrom", "path", "cache", "prefix", "description"]);
const NUMBERS = new Set(["maxConcurrency", "warm", "retries"]);
const NETWORKS = new Set(["isolated", "cactus", "full"]);
// What a group of functions can say as well as one of them.
const SHARED = new Set([
  "prefix", "visibility", "scopes", "auth", "middlewares", "attributes", "network", "warm",
  "memory", "cpu", "timeout", "maxConcurrency", "retries", "onSuccess", "onError",
]);
const CHAIN = new Set(["triggers", "visibility", "onSuccess", "onError", "id", "renamedFrom", "description"]);
// Names become part of an image repository, which has fewer characters.
const NAME = /^[A-Za-z][A-Za-z0-9]*(_[A-Za-z0-9]+)*$/;

const input = JSON.parse(readFileSync(0, "utf8"));
const files = new Set(input.files);
let manifest = null; // of package.json
const controllers = [];
const diagnostics = [];
const modules = new Map(); // path -> what analyzing a module needs

function report(code, file, node, message) {
  diagnostics.push({ severity: "error", code, message, file, line: node?.loc?.start.line ?? 0 });
}

function load(file) {
  if (modules.has(file)) return modules.get(file);
  const typescript = /\.m?ts$/.test(file);
  let program = null;
  try {
    program = parse(input.sources[file], {
      sourceType: "unambiguous",
      allowReturnOutsideFunction: true, // CommonJS
      plugins: typescript ? ["typescript", "decorators"] : ["decorators"],
    }).program;
  } catch (e) {
    report("JS001", file, e.loc && { loc: { start: e.loc } }, `syntax error: ${e.message.replace(/ \(\d+:\d+\)$/, "")}`);
  }
  modules.set(file, program);
  return program;
}

// unwrap removes what TypeScript adds around an expression.
function unwrap(node) {
  while (node && ["TSAsExpression", "TSSatisfiesExpression", "TSNonNullExpression", "ParenthesizedExpression"].includes(node.type)) {
    node = node.expression;
  }
  return node;
}

// kit returns how a module calls the exports of cactuskit.
function kit(program) {
  const names = new Map();
  let namespace = null;
  for (const s of program.body) {
    if (s.type !== "ImportDeclaration" || s.source.value !== "cactuskit") continue;
    for (const i of s.specifiers) {
      if (i.type === "ImportSpecifier") names.set(i.local.name, i.imported.name ?? i.imported.value);
      if (i.type === "ImportNamespaceSpecifier") namespace = i.local.name;
    }
  }
  return (node) => {
    node = unwrap(node);
    if (node?.type !== "CallExpression") return null;
    const callee = node.callee;
    if (callee.type === "Identifier") return names.get(callee.name) ?? null;
    if (callee.type === "MemberExpression" && !callee.computed && callee.object.name === namespace) return callee.property.name;
    return null;
  };
}

function key(property) {
  if (property.type !== "ObjectProperty" || property.computed) return null;
  return property.key.name ?? property.key.value ?? null;
}

function literal(node) {
  node = unwrap(node);
  if (node?.type === "StringLiteral" || node?.type === "NumericLiteral" || node?.type === "BooleanLiteral") return node.value;
  if (node?.type === "TemplateLiteral" && node.expressions.length === 0) return node.quasis[0].value.cooked;
  return undefined;
}

// attribute evaluates what an attribute can hold, undefined for anything else.
function attribute(node) {
  node = unwrap(node);
  if (node?.type === "ArrayExpression") return texts(node);
  if (node?.type !== "ObjectExpression") return literal(node);
  const entries = [];
  for (const p of node.properties) {
    const [name, value] = [key(p), attribute(p.value)];
    if (name === null || value === undefined) return undefined;
    entries.push([String(name), value]);
  }
  return Object.fromEntries(entries);
}

// texts evaluates a list of strings, undefined for anything else.
function texts(node) {
  const out = node.elements.map(literal);
  return out.every((x) => typeof x === "string") ? out : undefined;
}

function reference(node) {
  node = unwrap(node);
  if (node?.type === "Identifier") return node.name;
  if (node?.type === "MemberExpression" && !node.computed) return node.property.name;
  return null;
}

// options reads the options of a function, a group or a chain. of is what may be said, and
// about what; without it they are those of a function. fail(node, message) reports.
function options(node, called, fail, of) {
  const out = { middlewares: [], groups: [] };
  node = unwrap(node);
  if (node?.type !== "ObjectExpression") {
    fail(node, "the options must be written out as an object");
    return out;
  }
  for (const p of node.properties) {
    const name = key(p);
    if (name === null && p.type !== "ObjectMethod") {
      fail(p, "options must be written out: spreads and computed names cannot be read");
      continue;
    }
    const value = unwrap(p.value);
    if (of && !of.names.has(name)) {
      fail(p, `'${name ?? p.key?.name}' is not an option of ${of.what}`, "JS004");
    } else if (!of && name === "prefix") {
      fail(p, "'prefix' is for groups; the path of a function is in its triggers", "JS004");
    } else if (!of && name === "description") {
      fail(p, "'description' is for chains; that of a function is its comment", "JS004");
    } else if (name === "auth") {
      out.auth = reference(value) ?? "custom";
    } else if (name === "middlewares") {
      middlewares(value, called, out, fail);
    } else if (name === "triggers" || name === "entries") {
      if (out.entries) fail(p, "'entries' is the former name of 'triggers': use only triggers");
      out.entries = triggers(value, name, called, fail);
    } else if (name === "raw" || name === "websocket" || name === "stateful" || name === "workflow") {
      if (typeof literal(value) !== "boolean") fail(p, `'${name}' must be true or false`);
      out[name] = literal(value) === true;
    } else if (name === "method") {
      const m = literal(value);
      if (typeof m !== "string" || !METHODS.has(m.toUpperCase())) fail(p, "'method' must be an HTTP method such as \"GET\"");
      else out.method = m.toUpperCase();
    } else if (name === "network") {
      if (!NETWORKS.has(literal(value))) fail(p, "'network' must be \"isolated\" or \"full\"");
      else out.network = literal(value);
    } else if (name === "visibility" || name === "scopes" || name === "vary") {
      const list = value?.type === "ArrayExpression" ? texts(value) : typeof literal(value) === "string" ? [literal(value)] : undefined;
      if (!list) fail(p, `'${name}' must be a literal string or a list of them`);
      else out[name] = list;
    } else if (name === "onSuccess" || name === "onError") {
      out[name] = destinations(value, called);
      if (!out[name]) fail(p, `'${name}' takes queue("name") and the names of functions, written out`);
    } else if (name === "attributes") {
      const found = value?.type === "ObjectExpression" ? attribute(value) : undefined;
      if (!found) fail(p, "'attributes' must be an object with literal text, numbers, booleans, lists of text or objects");
      else out.attributes = found;
    } else if (STRINGS.has(name)) {
      if (typeof literal(value) !== "string") fail(p, `'${name}' must be written as a literal string`);
      else out[name] = literal(value);
    } else if (NUMBERS.has(name)) {
      if (!Number.isInteger(literal(value)) || literal(value) < 0) fail(p, `'${name}' must be a whole number`);
      else out[name] = literal(value);
    } else {
      fail(p, `unknown option '${name ?? p.key?.name}'`, "JS004");
    }
  }
  if (out.websocket && (out.entries || out.method || out.raw)) fail(node, "a WebSocket has a path, and no 'method', 'triggers' or 'raw'");
  if (out.entries && (out.method || out.path)) fail(node, "use either 'triggers' or 'method' and 'path'");
  return out;
}

function middlewares(node, called, out, fail) {
  const wrong = (n) => fail(n, "'middlewares' must be a list of function names and parallel(...) groups of names", "JS002");
  if (node?.type !== "ArrayExpression") return wrong(node);
  for (const item of node.elements) {
    if (called(item) === "parallel") {
      const group = unwrap(item).arguments.map(reference);
      if (group.length === 0 || group.includes(null)) return wrong(item);
      out.groups.push(group);
      out.middlewares.push(...group);
    } else {
      const name = item && reference(item);
      if (!name) return wrong(item ?? node);
      out.middlewares.push(name);
    }
  }
}

function triggers(node, option, called, fail) {
  const wrong = (n) => fail(n, `'${option}' must be a list like [http("GET", "/"), cron("@daily"), queue("mail")] with literal values`);
  if (node?.type !== "ArrayExpression" || node.elements.length === 0) return wrong(node);
  const out = [];
  for (const item of node.elements) {
    const kind = called(item);
    const [least, most] = { http: [1, 2], cron: [1, 2], queue: [1, 1], webhook: [2, 3] }[kind] ?? [1, 0];
    const args = most ? unwrap(item).arguments.map(literal) : [];
    if (args.length < least || args.length > most || args.some((x) => typeof x !== "string")) return wrong(item ?? node);
    const [first, second, third] = args;
    if (kind === "http") {
      if (!METHODS.has(first.toUpperCase())) return wrong(item);
      out.push({ kind, params: { method: first.toUpperCase(), path: second ?? "/" } });
    } else if (kind === "cron") {
      out.push({ kind, params: { schedule: first, ...(second ? { timezone: second } : {}) } });
    } else if (kind === "webhook") {
      out.push({ kind, params: { provider: first, secret: second, path: third ?? "/" } });
    } else {
      out.push({ kind, params: { name: first } });
    }
  }
  return out;
}

// destinations reads where the result of a Run goes, undefined for what it cannot read.
function destinations(node, called) {
  const out = (node?.type === "ArrayExpression" ? node.elements : [node]).map((item) => {
    if (called(item) === "queue") {
      const [name, ...more] = unwrap(item).arguments.map(literal);
      return typeof name === "string" && !more.length ? { kind: "queue", params: { name } } : undefined;
    }
    return typeof literal(item) === "string" ? { kind: "function", params: { name: literal(item) } } : undefined;
  });
  return out.includes(undefined) ? undefined : out;
}

// steps reads the functions of a chain: each step gets the result of the one before.
function steps(node, called, fail) {
  const wrong = (n) => fail(n, 'a chain takes a list of the names of functions and parallel("a", "b") groups, written out', "JS014");
  node = unwrap(node);
  if (node?.type !== "ArrayExpression" || node.elements.length === 0) return wrong(node);
  const out = [];
  const taken = new Set();
  let before = []; // the names of the last steps
  let given; // the input that they make
  for (const item of node.elements) {
    const together = called(item) === "parallel";
    const members = together ? unwrap(item).arguments : [item];
    if (members.length === 0) return wrong(item);
    const group = [];
    for (const m of members) {
      const call = literal(m);
      if (typeof call !== "string" || !call) return wrong(m ?? item);
      const base = call.replace(/[^A-Za-z0-9_]/g, "_");
      let name = base;
      for (let n = 2; taken.has(name); n++) name = `${base}_${n}`;
      taken.add(name);
      group.push(name);
      out.push({ name, line: m.loc.start.line, call, ...(before.length ? { after: before, input: given } : {}) });
    }
    before = group;
    given = together ? Object.fromEntries(group.map((g) => [g, `\${steps.${g}}`])) : `\${steps.${group[0]}}`;
  }
  return { steps: out, output: given };
}

// scope finds the top-level functions and types of a module.
function scope(program) {
  const functions = new Map();
  const types = new Map();
  for (let s of program.body) {
    if (s.type === "ExportNamedDeclaration" && s.declaration) s = s.declaration;
    if (s.type === "FunctionDeclaration" && s.id) functions.set(s.id.name, s);
    if (s.type === "TSInterfaceDeclaration") types.set(s.id.name, { type: "TSTypeLiteral", members: s.body.body, extended: s.extends?.length > 0 });
    if (s.type === "TSTypeAliasDeclaration") types.set(s.id.name, s.typeAnnotation);
    if (s.type === "VariableDeclaration") {
      for (const d of s.declarations) {
        const init = unwrap(d.init);
        if (d.id.type === "Identifier" && isFunction(init)) functions.set(d.id.name, init);
      }
    }
  }
  return { functions, types };
}

const isFunction = (n) => n?.type === "ArrowFunctionExpression" || n?.type === "FunctionExpression";

function resolve(type, types, depth = 0) {
  if (type?.type === "TSParenthesizedType") return resolve(type.typeAnnotation, types, depth);
  if (type?.type === "TSTypeReference" && type.typeName.type === "Identifier" && types.has(type.typeName.name) && depth < 10) {
    return resolve(types.get(type.typeName.name), types, depth + 1);
  }
  return type;
}

function typeName(type, types) {
  type = resolve(type, types);
  switch (type?.type) {
    case "TSStringKeyword":
      return "string";
    case "TSNumberKeyword":
      return "number";
    case "TSBooleanKeyword":
      return "bool";
    case "TSArrayType":
    case "TSTupleType":
      return "array";
    case "TSTypeLiteral":
    case "TSObjectKeyword":
    case "TSMappedType":
    case "TSIntersectionType":
      return "object";
    case "TSTypeOperator": // readonly string[]
      return typeName(type.typeAnnotation, types);
    case "TSLiteralType":
      return { StringLiteral: "string", TemplateLiteral: "string", NumericLiteral: "number", BooleanLiteral: "bool" }[type.literal.type] ?? "any";
    case "TSTypeReference":
      return ["Array", "ReadonlyArray"].includes(type.typeName.name) ? "array" : "object";
    case "TSUnionType": {
      const kinds = new Set(type.types.filter((t) => !["TSUndefinedKeyword", "TSNullKeyword"].includes(t.type)).map((t) => typeName(t, types)));
      return kinds.size === 1 ? [...kinds][0] : "any";
    }
    default:
      return "any";
  }
}

// parameters describes the fields of the handler's input.
function parameters(fn, types) {
  let param = fn?.params[0];
  if (param?.type === "AssignmentPattern") param = param.left;
  if (!param) return [];
  const defaults = new Set();
  const written = [];
  if (param.type === "ObjectPattern") {
    for (const p of param.properties) {
      const name = key(p);
      if (name === null) continue; // ...rest
      written.push(name);
      if (p.value.type === "AssignmentPattern") defaults.add(name);
    }
  }
  const type = resolve(param.typeAnnotation?.typeAnnotation, types);
  if (type?.type !== "TSTypeLiteral") return written.map((name) => ({ name, type: "any", required: !defaults.has(name) }));
  return type.members
    .filter((m) => m.type === "TSPropertySignature" && !m.computed)
    .map((m) => {
      const name = m.key.name ?? m.key.value;
      return { name, type: typeName(m.typeAnnotation?.typeAnnotation, types), required: !m.optional && !defaults.has(name) };
    });
}

function walk(node, visit) {
  if (!node || typeof node !== "object") return;
  if (Array.isArray(node)) return node.forEach((n) => walk(n, visit));
  if (typeof node.type !== "string" || visit(node) === false) return;
  for (const [k, v] of Object.entries(node)) {
    if (k !== "loc" && !k.endsWith("Comments")) walk(v, visit);
  }
}

const seen = new Map(); // lower case name -> file
const DECLARES = new Set(["cactuize", "chain"]);

function analyze(file, program) {
  const called = kit(program);
  const { functions, types } = scope(program);
  const exported = new Map(); // local name -> exported name
  const declared = new Map(); // call node -> local name
  const docs = new Map(); // call node -> documentation
  for (const s of program.body) {
    if (s.type === "ExportNamedDeclaration" && !s.source) {
      for (const x of s.specifiers) exported.set(x.local.name, x.exported.name ?? x.exported.value);
    }
    const inline = s.type === "ExportNamedDeclaration" && s.declaration;
    const d = inline || s;
    if (d.type !== "VariableDeclaration") continue;
    for (const v of d.declarations) {
      if (v.id.type !== "Identifier" || !DECLARES.has(called(v.init))) continue;
      declared.set(unwrap(v.init), v.id.name);
      docs.set(unwrap(v.init), documentation(s));
      if (inline) exported.set(v.id.name, v.id.name);
    }
  }

  let found = false;
  walk(program.body, (node) => {
    const word = node.type === "CallExpression" ? called(node) : null;
    if (!DECLARES.has(word)) return true;
    found = true;
    const name = exported.get(declared.get(node));
    if (!name || name === "default") {
      report("JS003", file, node, word === "chain" ? 'a chain must be exported by name: export const order = chain(["a", "b"])'
        : "a function must be exported by name: export const hello = cactuize({ ... }, handler)");
      return false;
    }
    if (word === "chain") {
      if (free(name, file, node)) controllers.push({ name: "", children: [chainSpec(name, file, node, called, docs.get(node))] });
      return false;
    }
    const members = unwrap(node.arguments[1]);
    if (node.arguments.length === 2 && members?.type === "ObjectExpression") {
      group(name, file, node, members);
      return false;
    }
    const s = declaredFunction(name, file, node, docs.get(node));
    if (s) controllers.push({ name: "", children: [s] });
    return false;
  });

  // group reads the functions of cactuize({ ... }, { one: cactuize(...) }).
  function group(name, file, node, members) {
    const o = options(node.arguments[0], called, (n, message, code = "JS005") => report(code, file, n ?? node, `${name}: ${message}`), { names: SHARED, what: "a group, but of its functions" });
    const children = [];
    for (const p of members.properties) {
      const member = key(p);
      const value = unwrap(p.value);
      if (member === null || called(value) !== "cactuize") {
        report("JS003", file, p, `${name}: a group holds functions, each declared in place: ${member ?? "name"}: cactuize({ ... }, handler)`);
        continue;
      }
      const s = declaredFunction(`${name}.${member}`, file, value, documentation(p));
      if (s) children.push(s);
    }
    if (members.properties.length === 0) report("JS003", file, node, `${name}: a group needs at least one function`);
    if (free(name, file, node, true)) controllers.push({ name, defaults: { ...shared(o), prefix: o.prefix ?? name.toLowerCase(), file, line: node.loc.start.line }, children });
  }

  // free reports a name that cannot be used, or that another function has.
  function free(name, file, node, ofGroup = false) {
    if (!name.split(".").every((part) => NAME.test(part))) {
      report("JS006", file, node, `function ${name}: a name has letters, digits and single underscores, and starts with a letter`);
      return false;
    }
    const taken = ofGroup ? name.toLowerCase() + "." : name.toLowerCase();
    const other = seen.get(taken);
    if (other) {
      report("JS007", file, node, `${ofGroup ? "group" : "function"} ${name} is also declared in ${other}`);
      return false;
    }
    seen.set(taken, file);
    return true;
  }

  // declaredFunction describes one cactuize({ ... }, handler), null when it cannot be one.
  function declaredFunction(name, file, node, description) {
    if (!free(name, file, node)) return null;
    const o = options(node.arguments[0], called, (n, message, code = "JS005") => report(code, file, n ?? node, `${name}: ${message}`));
    let handler = unwrap(node.arguments[1]);
    if (handler?.type === "Identifier") handler = functions.get(handler.name) ?? handler;
    if (node.arguments.length !== 2 || ["ObjectExpression", "StringLiteral", "NumericLiteral"].includes(handler.type)) {
      report("JS008", file, node, `${name}: cactuize takes the options and one function`);
      return null;
    }
    if (!o.raw && typedAsRequest(handler, types)) {
      report("JS009", file, node, `${name}: a function that takes the Request needs the option raw: true`);
    }
    return spec(name, file, node, o, description, o.raw || o.websocket ? [] : parameters(isCode(handler) ? handler : null, types));
  }
  return found;
}

const isCode = (n) => isFunction(n) || n?.type === "FunctionDeclaration";

function typedAsRequest(fn, types) {
  const t = isCode(fn) && fn.params[0]?.typeAnnotation?.typeAnnotation;
  return t?.type === "TSTypeReference" && t.typeName.name === "Request" && !types.has("Request");
}

// documentation is the text of the JSDoc comment before a statement, up to its tags.
function documentation(statement) {
  const comment = statement.leadingComments?.at(-1);
  if (comment?.type !== "CommentBlock" || !comment.value.startsWith("*")) return "";
  const lines = comment.value.slice(1).split("\n").map((l) => l.replace(/^\s*\* ?/, "").trimEnd());
  const tags = lines.findIndex((l) => l.trimStart().startsWith("@"));
  return (tags < 0 ? lines : lines.slice(0, tags)).join("\n").trim();
}

function chainSpec(name, file, node, called, description) {
  const fail = (n, message, code = "JS005") => report(code, file, n ?? node, `${name}: ${message}`);
  const o = node.arguments.length > 1 ? options(node.arguments[1], called, fail, { names: CHAIN, what: "a chain" }) : {};
  return {
    name,
    file,
    line: node.loc.start.line,
    args: [],
    entries: o.entries ?? [],
    description: o.description || (description ?? ""),
    visibility: o.visibility ?? null,
    on_success: o.onSuccess ?? null,
    on_error: o.onError ?? null,
    id: o.id ?? "",
    renamed_from: o.renamedFrom ?? "",
    workflow: steps(node.arguments[0], called, fail) ?? { steps: [] },
  };
}

// shared is what a group can say as well as a function, in the neutral form.
function shared(o) {
  const resources = {};
  for (const [to, from] of [["cpu", "cpu"], ["memory", "memory"], ["timeout", "timeout"], ["max_concurrency", "maxConcurrency"]]) {
    if (o[from] !== undefined) resources[to] = o[from];
  }
  return {
    middlewares: o.middlewares,
    middleware_groups: o.groups,
    auth: o.auth ?? "",
    network: o.network ?? "",
    warm: o.warm ?? 0,
    warm_declared: o.warm !== undefined,
    visibility: o.visibility ?? null,
    scopes: o.scopes ?? null,
    attributes: o.attributes ?? null,
    resources,
    ...(o.retries === undefined ? {} : { retries: o.retries }),
    on_success: o.onSuccess ?? null,
    on_error: o.onError ?? null,
  };
}

function spec(name, file, node, o, description, args) {
  const method = o.method ?? (o.raw ? "ANY" : o.workflow ? "POST" : "GET");
  const routes = o.entries ?? [{ kind: "http", params: { method, path: o.path ?? (o.raw ? "/{path...}" : "/") } }];
  return {
    ...shared(o),
    name,
    controller: "",
    file,
    line: node.loc.start.line,
    args,
    entries: o.websocket ? [{ kind: "websocket", params: { path: o.path ?? "/" } }]
      : routes.map((r) => (o.raw && r.kind === "http" ? { ...r, params: { ...r.params, request: "raw" } } : r)),
    stateful: o.stateful === true,
    cache: o.cache ?? "",
    vary: o.vary ?? null,
    description: description ?? "",
    renamed_from: o.renamedFrom ?? "",
    id: o.id ?? "",
    ...(o.workflow ? { workflow: { code: true } } : {}),
  };
}

// runnable reports what Node.js cannot run without a build step, in a module that
// a function loads, and returns the modules it imports in turn.
function runnable(file, program) {
  const next = [];
  const typescript = /\.m?ts$/.test(file);
  // npm init writes this type, with which Node.js refuses import and export.
  const modules = program.body.find((s) => /^(Import|Export)/.test(s.type));
  if (modules && manifest?.type === "commonjs" && /\.[jt]s$/.test(file)) {
    report("JS013", file, modules, 'import and export need "type": "module" in package.json, which says "commonjs"');
  }
  const unsupported = (node, what) =>
    report("JS010", file, node, `${what} cannot run: Node.js removes types but does not compile TypeScript`);
  walk(program.body, (node) => {
    if (node.declare) return false;
    if (node.type === "Decorator") unsupported(node, "a decorator");
    if (typescript && node.type === "TSEnumDeclaration") unsupported(node, "an enum");
    if (typescript && node.type === "TSParameterProperty") unsupported(node, "a constructor parameter property");
    if (typescript && node.type === "TSImportEqualsDeclaration" && node.importKind !== "type") unsupported(node, "import x = ...");
    if (typescript && node.type === "TSModuleDeclaration" && hasValues(node)) unsupported(node, "a namespace with values");
    const imports = ["ImportDeclaration", "ExportNamedDeclaration", "ExportAllDeclaration"].includes(node.type);
    if (!imports || !node.source || node.importKind === "type" || node.exportKind === "type") return true;
    const from = node.source.value;
    if (!/^\.\.?\//.test(from)) return true;
    const target = posix.join(posix.dirname(file), from);
    if (target.startsWith("../")) {
      report("JS011", file, node, `"${from}" is outside of the project's source`);
    } else if (!files.has(target)) {
      const base = target.replace(/\.m?js$/, "");
      const guess = [".ts", ".mts", ".js", ".mjs", "/index.ts", "/index.js"].map((x) => base + x).find((x) => files.has(x));
      let hint = "";
      if (guess) {
        const path = posix.relative(posix.dirname(file), guess);
        hint = `; write "${path.startsWith(".") ? path : "./" + path}"`;
      }
      report("JS011", file, node, `"${from}" does not exist${hint}`);
    } else if (target in input.sources) {
      next.push(target);
    }
    return true;
  });
  return next;
}

function hasValues(module) {
  const body = module.body?.body ?? [];
  return !Array.isArray(body) || body.some((s) => !/^TS(Interface|TypeAlias)/.test((s.declaration ?? s).type));
}

function dependencies() {
  try {
    manifest = JSON.parse(input.package);
  } catch (e) {
    report("JS012", "package.json", null, `not valid JSON: ${e.message}`);
    return;
  }
  if (Object.keys(manifest?.dependencies ?? {}).length === 0 || files.has("package-lock.json")) return;
  const other = ["pnpm-lock.yaml", "yarn.lock", "bun.lock", "bun.lockb"].find((f) => files.has(f));
  report("JS012", "package.json", null, other
    ? `${other} is not supported yet: create a package-lock.json with npm install --package-lock-only`
    : "the dependencies need a package-lock.json: run npm install and deploy it as well");
}

const needed = {}; // module -> what it needs, see lookup.Module
for (const file of input.files) {
  if (file in input.sources) needed[file] = { needs: [] };
  else if (/\.[mc]?[jt]s$/.test(file) && !/\.d\.[mc]?ts$/.test(file)) needed[file] = { needs: [], unknown: "it is not a module that Cactus reads" };
}

const LOADERS = new Set(["require", "Worker", "fork", "eval", "registerHooks"]);

// needs finds the project files that a module loads: what it imports, and any text
// that is the path of one, such as that of a worker.
function needs(file, program) {
  const found = new Set();
  let unknown = "";
  const doubt = (node, what) => (unknown ||= `line ${node.loc.start.line} ${what}`);
  const at = (path) => {
    const target = posix.normalize(posix.join(/^\.\.?\//.test(path) ? posix.dirname(file) : "", path));
    // require finds a file without its extension.
    const names = [target, ...[".js", ".json", ".mjs", ".cjs", "/index.js"].map((x) => target + x)];
    return names.filter((x) => files.has(x));
  };
  const add = (path) => {
    for (const x of at(path)) if (x in needed && x !== file) found.add(x);
  };
  const specifier = (node, from) => {
    if (from.startsWith("#") || (manifest?.name && (from === manifest.name || from.startsWith(manifest.name + "/")))) doubt(node, `imports ${from}, which package.json maps`);
    else if (/^\.\.?\//.test(from)) add(from);
  };
  walk(program.body, (node) => {
    if (node.source && (node.importKind === "type" || node.exportKind === "type")) return false; // gone when it runs
    if (node.source && node.source.type === "StringLiteral") specifier(node, node.source.value);
    const text = node.type === "StringLiteral" || node.type === "TemplateLiteral" ? literal(node) : undefined;
    if (text !== undefined && /^[^\s:?#]+$/.test(text)) add(text);
    const dynamic = node.type === "ImportExpression" || (node.type === "CallExpression" && node.callee.type === "Import");
    if (dynamic) {
      const from = literal(node.source ?? node.arguments[0]);
      if (from === undefined) doubt(node, "imports a module that is not written out");
      else specifier(node, from);
    } else if (node.type === "CallExpression" || node.type === "NewExpression") {
      const name = reference(node.callee);
      if (LOADERS.has(name) && (name === "eval" || !fixed(node.arguments[0]))) doubt(node, `uses ${name} with something that is not written out`);
    }
    return true;
  });
  return { needs: [...found].sort(), ...(unknown ? { unknown } : {}) };
}

// fixed tells whether a path is written out: "./a.js", or new URL("./a.js", import.meta.url).
function fixed(node) {
  node = unwrap(node);
  return literal(node) !== undefined || (node?.type === "NewExpression" && reference(node.callee) === "URL" && literal(node.arguments[0]) !== undefined);
}

if (input.package !== null) dependencies();
const entryPoints = [];
for (const file of Object.keys(input.sources).sort()) {
  // Only files that use cactuskit declare functions; others may be anything.
  if (!input.sources[file].includes("cactuskit")) continue;
  const program = load(file);
  if (program && analyze(file, program)) entryPoints.push(file);
}
const visited = new Set();
const loaded = [];
while (entryPoints.length) {
  const file = entryPoints.pop();
  if (visited.has(file)) continue;
  visited.add(file);
  const program = load(file);
  if (!program) continue;
  entryPoints.push(...runnable(file, program));
  needed[file] = needs(file, program);
  // Loaded in another way than with import: followed too, but not checked.
  loaded.push(...needed[file].needs);
}
while (loaded.length) {
  const file = loaded.pop();
  if (visited.has(file) || !(file in input.sources)) continue;
  visited.add(file);
  const program = load(file);
  needed[file] = program ? needs(file, program) : { needs: [], unknown: "it cannot be parsed" };
  loaded.push(...needed[file].needs);
}
process.stdout.write(JSON.stringify({ controllers, diagnostics, modules: needed }));

// Cactus Node.js shim: runs one function and speaks the Cactus wire protocol, which
// is described in the cactuskit contract.
//
// The image starts it with the protocol's output on file descriptor 3, and with
// standard output pointing at standard error: whatever the function, a dependency
// or a child process prints is a log line and can never corrupt a reply.
//
// Around the function run, in this order: its auth check, then its middlewares.
import { Buffer, isUtf8 } from "node:buffer";
import { writeSync } from "node:fs";
import { resolve } from "node:path";
import { performance } from "node:perf_hooks";
import { pathToFileURL } from "node:url";
import { inspect } from "node:util";

const OUT = 3;
const PASS = Symbol.for("cactus.pass"); // where cactuskit finds the pass of the current call
const LOGS = 2;
const DEBUG = process.env.CACTUS_DEBUG === "1";
const MAX_RESPONSE = 6 << 20; // of a response that is not streamed, when the platform does not say
const NO_BODY = new Set(["GET", "HEAD"]);

// Tells cactuskit what this shim runs: it refuses to load a function whose checks
// would be skipped.
process.env.CACTUS_SHIM_FEATURES = "middlewares,auth";

function write(fd, text) {
  const data = Buffer.from(text);
  for (let sent = 0; sent < data.length; ) {
    try {
      sent += writeSync(fd, data, sent);
    } catch (e) {
      if (e.code !== "EAGAIN") throw e;
      Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 1); // the pipe is full
    }
  }
}

const log = (error) => write(LOGS, `${inspect(error)}\n`);

async function load(target) {
  const at = target.lastIndexOf(":");
  const module = await import(pathToFileURL(resolve(target.slice(0, at))).href);
  const declared = module[target.slice(at + 1)]?.[Symbol.for("cactus.declaration")];
  if (typeof declared?.handler !== "function") throw new Error(`${target} is not declared with cactuize`);
  return declared;
}

// latin1 gives the bytes of a header the form that the Headers class accepts.
const latin1 = (text) => Buffer.from(text, "utf8").toString("latin1");

function buildRequest(event) {
  const http = event.http ?? {};
  const headers = new Headers();
  let body;
  if (http.raw) {
    for (const [name, values] of Object.entries(http.header ?? {})) {
      for (const value of values) headers.append(name, latin1(value));
    }
    body = Buffer.from(http.body ?? "", "base64");
  } else {
    // The platform decoded the input; show it as JSON.
    for (const [name, value] of Object.entries(event.headers ?? {})) headers.set(name, latin1(value));
    if (event.payload != null) body = JSON.stringify(event.payload);
  }
  const host = headers.get("host");
  const url = new URL(host && URL.canParse(`http://${host}`) ? `http://${host}` : "http://function");
  url.pathname = (http.path ?? "/").replaceAll("%", "%25"); // it arrives decoded
  url.search = http.query ?? "";
  const method = http.method ?? "GET";
  return new Request(url, { method, headers, body: NO_BODY.has(method) ? undefined : body });
}

const nameOf = (fn) => fn.name || "(anonymous)";

function toResponse(value) {
  return value instanceof Response ? value : Response.json(value ?? null);
}

// Call is one invocation of the function.
class Call {
  constructor(declared, event) {
    this.declared = declared;
    this.event = event;
    this.started = []; // what next() started
    this.original = null;
    let request = null;
    this.context = {
      id: event.id,
      params: Object.freeze({ ...event.params }),
      state: {},
      get request() {
        return (request ??= buildRequest(event)); // most functions never look at it
      },
      set request(value) {
        request = value;
      },
    };
  }

  async run() {
    const { auth, middlewares = [], raw } = this.declared;
    if (!auth && middlewares.length === 0 && !raw) return this.handle(null);
    const request = (this.original = this.context.request);
    if (auth) {
      const allowed = await auth(request, this.context);
      if (typeof allowed === "object" && allowed !== null) {
        throw new TypeError("auth must return true or false"); // a Response would pass for a yes
      }
      if (!allowed) return Response.json({ error: "unauthorized" }, { status: 401 });
    }
    try {
      return await this.step(0, request);
    } finally {
      // Work must not outlive the call: its logs would land on the next one.
      await Promise.allSettled(this.started);
    }
  }

  async step(i, request) {
    if (!(request instanceof Request)) throw new TypeError("next() takes the request: next(request)");
    this.context.request = request;
    const { middlewares = [] } = this.declared;
    if (i === middlewares.length) return this.handle(request);
    const step = middlewares[i];
    if (Array.isArray(step?.members)) {
      return (await this.together(step.members, request)) ?? this.step(i + 1, request);
    }
    if (typeof step !== "function") throw new TypeError(`middleware ${i + 1} is not a function`);
    const next = (r) => {
      const rest = this.step(i + 1, r).then(toResponse);
      this.started.push(rest);
      return rest;
    };
    const result = await step(request, next, this.context);
    if (!(result instanceof Response)) {
      throw new TypeError(`middleware ${nameOf(step)} must return next(request) or a Response`);
    }
    return result;
  }

  // together runs independent checks at the same time. The first refusal in the
  // order of the list wins, whichever came first.
  async together(members, request) {
    // Each has its own copy of the request, so that several can read its body.
    const checks = members.map(async (member) => member(request.clone(), this.context));
    const results = await Promise.allSettled(checks);
    for (const [i, { status, value, reason }] of results.entries()) {
      if (status === "rejected") throw reason;
      if (value instanceof Response) return value;
      this.context.state[nameOf(members[i])] = value;
    }
    return null;
  }

  async handle(request) {
    const { handler, raw } = this.declared;
    if (raw) return handler(request, this.context);
    let payload = this.event.payload;
    // A middleware may have replaced the input.
    if (request !== this.original && request.body) payload = await request.clone().json();
    const fields = typeof payload === "object" && !Array.isArray(payload) ? payload : {};
    return handler({ ...fields, ...this.event.params }, this.context);
  }
}

const CHUNK = 1 << 20; // a protocol line has a limit; larger parts are cut

// hasParts reports whether a response is meant to arrive while it is written.
function hasParts(response) {
  const type = response.headers.get("content-type") ?? "";
  return response.body !== null && (/^(text\/event-stream|application\/x-ndjson)\b/i.test(type) || response.headers.get("x-accel-buffering") === "no");
}

function headerOf(response) {
  const header = {};
  for (const [name, value] of response.headers) (header[name] ??= []).push(Buffer.from(value, "latin1").toString("utf8"));
  return header;
}

// stream sends a response in parts, before the reply that ends the call.
async function stream(event, response) {
  const send = (line) => write(OUT, `${JSON.stringify({ id: event.id, ...line })}\n`);
  send({ stream: { status: response.status, header: headerOf(response) } });
  for await (const part of response.body) {
    const data = Buffer.from(part.buffer, part.byteOffset, part.byteLength);
    for (let i = 0; i < data.length; i += CHUNK) {
      const piece = data.subarray(i, i + CHUNK);
      send(isUtf8(piece) ? { chunk: piece.toString("utf8") } : { chunk64: piece.toString("base64") });
    }
  }
  return { status: response.status, payload: null };
}

// encode returns the reply's fields for what a function returned.
async function encode(result, raw, event) {
  const limit = event.max_response || MAX_RESPONSE;
  if (!(result instanceof Response)) {
    if (raw) throw new TypeError("a function with raw: true must return a Response");
    return { status: 200, payload: result ?? null };
  }
  if (result.status < 200) throw new TypeError("the function returned Response.error()");
  if (event.stream && hasParts(result)) return stream(event, result);
  const body = Buffer.from(await result.arrayBuffer());
  if (body.length > limit) throw new RangeError(`response is larger than ${limit} bytes (call.max_response)`);
  const header = headerOf(result);
  const names = Object.keys(header);
  if (!raw && names.length === 1 && /^application\/json\b/.test(header["content-type"]?.[0]) && body.length > 0) {
    return { status: result.status, payload: JSON.parse(body.toString("utf8")) };
  }
  return { status: result.status, payload: null, http: { header, body: body.toString("base64") } };
}

let crashed = null; // set during a call: ends it when the function's background work fails

function crash(error) {
  if (crashed) return crashed(error);
  log(error);
  process.exit(1);
}

async function answer(declared, event) {
  const start = performance.now();
  globalThis[PASS] = event.identity;
  let reply;
  let broken = false;
  try {
    const failure = new Promise((_, reject) => {
      crashed = (error) => {
        broken = true;
        reject(error);
      };
    });
    const work = new Call(declared, event).run().then((result) => encode(result, declared.raw === true, event));
    const fields = await Promise.race([work, failure]);
    reply = `${JSON.stringify({ id: event.id, ...fields, error: null, handler_ms: elapsed(start) })}\n`;
  } catch (e) {
    let error = { code: "handler_error", message: "function raised an exception" };
    if (DEBUG || event.debug) error = { ...error, message: String(e?.message ?? e), stack: inspect(e) };
    log(e);
    reply = `${JSON.stringify({ id: event.id, status: 500, payload: null, error, handler_ms: elapsed(start) })}\n`;
  }
  crashed = null;
  globalThis[PASS] = undefined;
  // Marks the end of this call's log lines. Logs and replies are separate pipes
  // and arrive in no fixed order.
  write(LOGS, `\x1fcactus-done ${event.id}\n`);
  write(OUT, reply);
  // After an error nothing was waiting for, the state of the process is unknown.
  if (broken) process.exit(1);
}

const elapsed = (since) => Math.round((performance.now() - since) * 1000) / 1000;

// lines splits the input at \n only: node:readline also splits at U+2028.
async function* lines(stream) {
  let parts = [];
  for await (let chunk of stream) {
    for (let end; (end = chunk.indexOf(10)) >= 0; chunk = chunk.subarray(end + 1)) {
      parts.push(chunk.subarray(0, end));
      yield Buffer.concat(parts).toString("utf8");
      parts = [];
    }
    parts.push(chunk);
  }
}

const start = performance.now();
const declared = await load(process.env.CACTUS_TARGET);
const ready = `${JSON.stringify({ ready: true, init_ms: elapsed(start) })}\n`;
process.on("uncaughtException", crash); // rejections nobody handles arrive here as well
process.on("SIGTERM", () => process.exit(0)); // ignored by default in a container
write(OUT, ready);
for await (const line of lines(process.stdin)) {
  if (!line.trim()) continue;
  const event = JSON.parse(line);
  if (event.ping) write(OUT, ready);
  else await answer(declared, event);
}
process.exit(0); // timers and connections of the function must not keep it running

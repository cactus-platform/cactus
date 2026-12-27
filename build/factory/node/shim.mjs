// Cactus Node.js shim: runs one function and speaks the Cactus wire protocol, which
// is described in the cactuskit contract.
//
// The image starts it with the protocol's output on file descriptor 3, and with
// standard output pointing at standard error: whatever the function, a dependency
// or a child process prints is a log line and can never corrupt a reply.
//
// Around the function run, in this order: its auth check, then its middlewares. Neither runs
// for a Run, which nobody sent a request for.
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
const RUNS = new Set(["cron", "queue", "webhook", "function", "step"]);

// Tells cactuskit what this shim runs: it refuses to load a function whose checks
// would be skipped.
process.env.CACTUS_SHIM_FEATURES = "middlewares,auth,websocket,runs,workflow";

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
  // group.function, or only function
  const found = target.slice(at + 1).split(".").reduce((from, name) => from?.[name], module);
  const declared = found?.[Symbol.for("cactus.declaration")];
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

function aboutRun({ id = "", attempt = 1, queue, scheduled_at } = {}) {
  return Object.freeze({ id, attempt, ...(queue ? { queue } : {}), ...(scheduled_at ? { scheduledAt: new Date(scheduled_at) } : {}) });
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
      run: RUNS.has(event.entry) ? aboutRun(event.run) : undefined,
      get request() {
        return (request ??= buildRequest(event)); // most functions never look at it
      },
      set request(value) {
        request = value;
      },
    };
  }

  async run() {
    if (RUNS.has(this.event.entry)) {
      if (this.declared.raw) throw new TypeError("a function with raw: true needs a request, which a Run does not have");
      return this.handle(null);
    }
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

// Input reads lines. The wait for a line can be given up without losing the line.
class Input {
  constructor(source) {
    this.source = source;
    this.waiting = null;
  }
  peek() {
    return (this.waiting ??= this.source.next());
  }
  take() {
    this.waiting = null;
  }
}

const messageOf = ({ text, data }) => text ?? new Uint8Array(Buffer.from(data ?? "", "base64"));

function checkClose(code, reason) {
  if (!(code === 1000 || (code >= 3000 && code <= 4999) || [1001, 1003, 1007, 1008, 1009, 1011].includes(code))) {
    throw new RangeError(`${code} is not a code to close a WebSocket with: use 1000, or 4000 to 4999`);
  }
  if (Buffer.byteLength(reason) > 123) throw new RangeError("the reason to close a WebSocket has 123 bytes at most");
  return { code, reason };
}

// Held is the connection of a stateful function. Its call reads the lines that
// follow the event: {"id", "message": {"text"} or {"data"}}, then {"id", "close"}.
class Held {
  #event;
  #accepted = false;
  #over = false;
  #ending = null;
  #turn = Promise.resolve();

  constructor(event, about) {
    this.#event = event;
    Object.assign(this, about);
    this.closed = undefined;
  }

  #write(line) {
    if (this.#over) throw new Error("the call of this WebSocket is over");
    write(OUT, `${JSON.stringify({ id: this.#event.id, ...line })}\n`);
  }

  accept() {
    if (this.#accepted) return;
    this.#write({ stream: { status: 101 } });
    this.#accepted = true;
  }

  send(message) {
    this.accept();
    if (message instanceof Uint8Array) this.#write({ chunk64: bytes(message).toString("base64") });
    else this.#write({ chunk: typeof message === "string" ? message : JSON.stringify(message ?? null) });
  }

  receive() {
    this.accept();
    const received = this.#turn.then(() => this.#receive()); // several waits get a message each
    this.#turn = received.catch(() => {});
    return received;
  }

  async #receive() {
    while (!this.closed && !this.#over) {
      const { value: line, done } = await input.peek();
      if (this.closed || this.#over) break; // the line is not for this call
      if (done) {
        this.closed = { code: 1006, reason: "" };
        break;
      }
      input.take();
      const event = line.trim() ? JSON.parse(line) : {};
      if (event.id !== this.#event.id) continue;
      if (event.close) this.closed = { reason: "", ...event.close };
      else if (event.message) return messageOf(event.message);
    }
    return undefined;
  }

  close(code = 1000, reason = "") {
    this.#ending = checkClose(code, reason);
    this.closed ??= this.#ending;
  }

  async *[Symbol.asyncIterator]() {
    for (let message; (message = await this.receive()) !== undefined; ) yield message;
  }

  // serve runs the function, and returns the fields of the reply.
  static async serve(handler, event, about, context) {
    const socket = new Held(event, about);
    try {
      const result = await handler(socket, context);
      if (!socket.#accepted) {
        if (result instanceof Response && result.status >= 400) return refusal(result);
        socket.accept();
      }
    } finally {
      socket.#over = true;
    }
    return { status: 200, payload: null, ...(socket.#ending ? { close: socket.#ending } : {}) };
  }
}

const bytes = (a) => Buffer.from(a.buffer, a.byteOffset, a.byteLength);

async function refusal(response) {
  return { status: response.status, payload: null, http: { header: headerOf(response), body: Buffer.from(await response.arrayBuffer()).toString("base64") } };
}

// serveSocket runs a WebSocket function, and returns the fields of the reply.
async function serveSocket({ handler, auth, stateful }, event, context) {
  if (event.entry !== "websocket") throw new Error("this function only takes WebSockets");
  const given = event.payload ?? {};
  if (given.type === "connect" && auth) {
    const allowed = await auth(context.request, context);
    if (typeof allowed === "object" && allowed !== null) throw new TypeError("auth must return true or false");
    if (!allowed) return refusal(Response.json({ error: "unauthorized" }, { status: 401 }));
  }
  const headers = new Headers();
  for (const [name, value] of Object.entries(given.headers ?? {})) headers.set(name, latin1(value));
  const about = { connection: given.connection, query: given.query ?? {}, headers };
  if (stateful) return Held.serve(handler, event, about, context);

  let ending = null;
  const message = given.type === "message" ? messageOf(given) : undefined;
  const happened = {
    ...about,
    type: given.type,
    message,
    session: given.session ?? {},
    json: () => JSON.parse(typeof message === "string" ? message : Buffer.from(message).toString("utf8")),
    close(code = 1000, reason = "") {
      ending = checkClose(code, reason);
    },
  };
  const known = JSON.stringify(happened.session);
  const result = await handler(happened, context);
  const { session } = happened;
  if (typeof session !== "object" || session === null || Array.isArray(session)) throw new TypeError("the session of a WebSocket is an object");
  if (result instanceof Response) {
    if (given.type !== "connect" || result.status < 400) throw new TypeError("a WebSocket function only returns a Response to refuse a client at connect");
    return refusal(result);
  }
  return {
    status: 200,
    ...(result instanceof Uint8Array ? { payload: null, data: bytes(result).toString("base64") } : { payload: result ?? null }),
    ...(JSON.stringify(session) !== known ? { session } : {}),
    ...(ending ? { close: ending } : {}),
  };
}

// advance runs a workflow from the top, and returns the fields of the reply: the steps that
// it asks for, or how it ended. See the steps of cactuskit.
async function advance(declared, event, call) {
  const outcome = await declared.replay(event.workflow.steps ?? [], () => call.run());
  if (outcome.suspended) return { status: 200, payload: null, suspended: true, steps: outcome.steps };
  if (outcome.final) return { status: 500, payload: null, final: true, error: outcome.error };
  return encode(outcome.result, false, event);
}

let crashed = null; // set during a call: ends it when the function's background work fails

function crash(error) {
  if (crashed) return crashed(error);
  log(error);
  process.exit(1);
}

async function answer(declared, event) {
  const start = performance.now();
  const cpu = process.cpuUsage();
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
    const call = new Call(declared, event);
    if (declared.workflow && !event.workflow) throw new Error("a workflow runs as a Run, with its steps so far");
    const work = declared.websocket
      ? serveSocket(declared, event, call.context)
      : declared.workflow ? advance(declared, event, call)
      : call.run().then((result) => encode(result, declared.raw === true, event));
    const fields = await Promise.race([work, failure]);
    reply = `${JSON.stringify({ id: event.id, error: null, ...fields, handler_ms: elapsed(start), usage: usage(cpu) })}\n`;
  } catch (e) {
    let error = { code: "handler_error", message: "function raised an exception" };
    if (DEBUG || event.debug) error = { ...error, message: String(e?.message ?? e), stack: inspect(e) };
    log(e);
    reply = `${JSON.stringify({ id: event.id, status: 500, payload: null, error, handler_ms: elapsed(start), usage: usage(cpu) })}\n`;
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

// usage is the processor time since a call began, and the most memory that the
// process ever had, in bytes.
function usage(since) {
  const { user, system } = process.cpuUsage(since);
  return { cpu_ms: (user + system) / 1000, memory: process.resourceUsage().maxRSS * 1024 };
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
const input = new Input(lines(process.stdin));
for (;;) {
  const { value: line, done } = await input.peek();
  if (done) break;
  input.take();
  if (!line.trim()) continue;
  const event = JSON.parse(line);
  if (event.ping) write(OUT, ready);
  else if (event.message || event.close) continue; // for a connection whose call is over
  else await answer(declared, event);
}
process.exit(0); // timers and connections of the function must not keep it running

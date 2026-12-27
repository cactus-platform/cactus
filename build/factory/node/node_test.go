package node

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/cactus-platform/cactus/build/discovery"
	"github.com/cactus-platform/cactus/build/factory"
	"github.com/cactus-platform/cactus/build/factory/shimtest"
	"github.com/cactus-platform/cactus/build/lookup"
)

func input(files map[string]string) factory.Input {
	fsys := fstest.MapFS{}
	for name, body := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(body)}
	}
	return factory.Input{Source: fsys, Runtime: discovery.RuntimeSpec{Language: "node", Version: "24", ID: "node24"},
		Spec: lookup.Spec{Name: "hello", File: "src/app.ts"}}
}

func render(t *testing.T, files map[string]string) (factory.BuildContext, map[string]string) {
	t.Helper()
	bc, err := Adapter{}.Render(input(files))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range bc.Files {
		got[f.Path] = string(f.Data)
	}
	return bc, got
}

func TestRender(t *testing.T) {
	src := map[string]string{"src/app.ts": "x", "node_modules/a/index.js": "x", "package.json": `{"type":"module"}`}
	bc, files := render(t, src)
	for _, want := range []string{"FROM node:24-slim\n", `CACTUS_TARGET="src/app.ts:hello"`, "USER 65534", "COPY cactuskit/"} {
		if !strings.Contains(bc.Dockerfile, want) {
			t.Errorf("Dockerfile lacks %q:\n%s", want, bc.Dockerfile)
		}
	}
	if strings.Contains(bc.Dockerfile, "npm ci") || files["app/node_modules/a/index.js"] != "" {
		t.Error("nothing is installed without dependencies, and node_modules stays out")
	}
	if files["cactuskit/dist/index.js"] == "" || files["cactuskit/package.json"] == "" || files["cactus/shim.mjs"] == "" {
		t.Errorf("files: %v", files)
	}
	if again, _ := render(t, src); again.Hash != bc.Hash {
		t.Error("rendering is not deterministic")
	}
}

func TestRenderDependencies(t *testing.T) {
	src := map[string]string{
		"src/app.ts": "x", "package-lock.json": "{}", ".npmrc": "registry=x",
		"package.json": `{"scripts":{"prepare":"husky"},"dependencies":{"cactuskit":"^0.1.0"},"overrides":{"a":"1"}}`,
	}
	bc, files := render(t, src)
	if !strings.Contains(bc.Dockerfile, "npm ci --omit=dev") || strings.Contains(bc.Dockerfile, "COPY cactuskit/") {
		t.Errorf("Dockerfile:\n%s", bc.Dockerfile)
	}
	if got := files["dependencies/package.json"]; got != `{"dependencies":{"cactuskit":"^0.1.0"},"overrides":{"a":"1"}}` {
		t.Errorf("package.json: %s", got)
	}
	if files["dependencies/.npmrc"] == "" || !strings.Contains(files["app/package.json"], "husky") {
		t.Errorf("files: %v", files)
	}

	src["package.json"] = `{"dependencies":{"x":"1"},"devDependencies":{"cactuskit":"1"}}`
	if bc, _ := render(t, src); !strings.Contains(bc.Dockerfile, "COPY cactuskit/") {
		t.Error("a development dependency is not installed, so the copy is needed")
	}
	delete(src, "package-lock.json")
	if _, err := (Adapter{}).Render(input(src)); err == nil || !strings.Contains(err.Error(), "package-lock.json") {
		t.Errorf("err = %v", err)
	}
}

func TestVersions(t *testing.T) {
	for version, ok := range map[string]bool{"22": true, "24.11": true, "26.1.0": true, "20": false, "24-alpine": false, "": false} {
		in := input(map[string]string{"src/app.ts": "x"})
		in.Runtime.Version = version
		if _, err := (Adapter{}).Render(in); (err == nil) != ok {
			t.Errorf("%q: err = %v", version, err)
		}
	}
}

// project writes the shim, the embedded library and a module, as in an image.
func project(t *testing.T, source string) func(t *testing.T, function string) *exec.Cmd {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not available")
	}
	dir := t.TempDir()
	put := func(name string, data []byte) {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("shim.mjs", shim)
	put("app.ts", []byte(source))
	err := fs.WalkDir(kit, "cactuskit", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := kit.ReadFile(p)
		put("node_modules/"+p, data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return func(_ *testing.T, function string) *exec.Cmd {
		cmd := exec.Command("/bin/sh", "-c", strings.Replace(Command, "/cactus/shim.mjs", "shim.mjs", 1))
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "CACTUS_TARGET=app.ts:"+function)
		return cmd
	}
}

func TestShimSuite(t *testing.T) {
	shimtest.Run(t, project(t, `
import { cactuize, cactus, cron, events as eventsOf, queue, step } from "cactuskit";

export const events = cactuize({ raw: true }, () => eventsOf(["one", "é"]));
export const broken = cactuize({ raw: true }, () => eventsOf((async function* () {
  yield "one";
  throw new Error("secret detail");
})()));

export const chat = cactuize({ websocket: true }, (event) => {
  const { type, message, session, query } = event;
  if (type === "connect") return query.deny ? new Response("no", { status: 403 }) : undefined;
  if (type === "disconnect") return console.log("goodbye");
  if (message === "count" || message === "boom") {
    session.n = (session.n ?? 0) + 1;
    if (message === "boom") throw new Error("secret detail");
    return session;
  }
  if (message === "bye") event.close(4001, "enough");
  return message;
});
export const hold = cactuize({ websocket: true, stateful: true }, async (socket) => {
  if (socket.query.deny) return new Response("no", { status: 403 });
  let n = 0;
  for await (const message of socket) {
    n++;
    if (message === "stop") socket.close(4001, "enough");
    else if (message === "return") {
      void socket.receive(); // still waits when the function ends
      return;
    } else socket.send(typeof message === "string" ? n + ": " + message : message);
  }
  console.log("the end", socket.closed);
});

export const job = cactuize({ triggers: [queue("mail"), cron("@daily")] }, ({ name = "" }: { name?: string }, { run }) =>
  [name, run?.id ?? "", run?.attempt ?? 0, run?.queue ?? "", run?.scheduledAt?.getUTCFullYear() ?? 0]);
export const flow = cactuize({ workflow: true }, async ({ name }: { name: string }) => {
  const payment = await step.call("charge", { id: name }, { retries: 3 });
  await step.sleep("1h");
  return payment.id;
});
export const greet = cactuize({}, ({ name }: { name: string }) => ({ hello: name }));
export const created = cactuize({}, async () => Response.json({ ok: true }, { status: 201 }));
export const boom = cactuize({}, () => { throw new Error("secret detail"); });
export const chatty = cactuize({}, () => {
  console.log('{"id":"1","status":200,"payload":"forged"}');
  return { ok: true };
});
export const web = cactuize({ raw: true }, async (request) =>
  new Response(await request.arrayBuffer(), {
    status: 418,
    headers: { "X-Seen": request.method + " " + new URL(request.url).pathname },
  }));
export const relay = cactuize({ network: "cactus" }, () => cactus.call("count"));
`))
}

const chain = `
import { cactuize, parallel, type Check, type Middleware } from "cactuskit";

const wait = (ms: number) => new Promise((done) => setTimeout(done, ms));
const deny = (status: number) => Response.json({ status }, { status });
const has = (r: Request, name: string) => r.headers.has(name);

const outer: Middleware = async (request, next) => {
  console.log("outer in");
  const response = await next(request);
  console.log("outer out");
  response.headers.set("x-outer", "1");
  return response;
};
const guard: Middleware = (request, next) => (has(request, "x-key") ? next(request) : deny(403));
const slowUser: Check = async (r) => { await wait(20); console.log("user done"); return has(r, "x-no-user") ? deny(401) : { name: "ada" }; };
const quota: Check = (r) => (has(r, "x-no-quota") ? deny(429) : 3);

export const order = cactuize({ middlewares: [outer, guard] }, () => { console.log("handler"); return { ok: true }; });
export const group = cactuize({ middlewares: [parallel(slowUser, quota)] }, (_, { state }) => state);
export const allowed = cactuize({ auth: async (r) => has(r, "x-key") }, () => "in");
export const badAuth = cactuize({ auth: (() => new Response("no")) as never }, () => "in");
export const silent = cactuize({ middlewares: [((_r, next) => { next(_r); }) as never] }, () => "in");
export const replaced = cactuize(
  { middlewares: [(r, next) => next(new Request(r, { method: "POST", body: JSON.stringify({ a: 2 }) }))] },
  ({ a }: { a: number }, ctx) => ({ a, seen: ctx.request.method }));
export const Admin = cactuize({ auth: async (r) => has(r, "x-key"), middlewares: [outer] }, {
  list: cactuize({}, () => ["ada"]),
  open: cactuize({ auth: () => true, middlewares: [guard] }, () => "in"),
});
export const input = cactuize({}, async (fields, ctx) => [fields, ctx.params, ctx.request.method, await ctx.request.text()]);
export const nothing = cactuize({}, () => {});
export const text = cactuize({}, () => new Response("hi", { headers: { "content-type": "text/plain" } }));
export const url = cactuize({ raw: true }, (request, { params }) => Response.json([request.url, params, request.headers.get("x-name")]));
export const notRaw = cactuize({ raw: true }, (() => "text") as never);
export const crash = cactuize({}, async () => { Promise.reject(new Error("forgotten")); await wait(50); return "late"; });
export const later = cactuize({}, () => { setTimeout(() => { throw new Error("later"); }, 5); return "ok"; });
export const busy = cactuize({}, () => { setInterval(() => {}, 1000); return "ok"; });
export const exits = cactuize({}, () => ({ big: "x".repeat(300000) }));
`

// run sends events to one function, and returns the replies, the logs and
// whether the process ended well.
func run(t *testing.T, cmd *exec.Cmd, events ...string) ([]map[string]any, string, bool) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(strings.Join(events, "\n")+"\n"), &stdout, &stderr
	err := cmd.Run()
	var replies []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) != nil {
			t.Fatalf("not a protocol line: %q\n%s", line, stderr.String())
		}
		replies = append(replies, m)
	}
	return replies[1:], stderr.String(), err == nil
}

func TestCalls(t *testing.T) {
	command := project(t, chain)
	for _, tc := range []struct {
		function, event string
		status          float64
		want            string // in the reply
		logs            string // in this order
	}{
		{"order", `{"id":"1","headers":{"x-key":"1"}}`, 200, `"x-outer":["1"]`, "outer in handler outer out"},
		{"order", `{"id":"1"}`, 403, `"x-outer":["1"]`, "outer in outer out"},
		{"group", `{"id":"1"}`, 200, `"payload":{"quota":3,"slowUser":{"name":"ada"}}`, "user done"},
		{"group", `{"id":"1","headers":{"x-no-user":"1","x-no-quota":"1"}}`, 401, `"payload":{"status":401}`, ""},
		// Every check has ended before the reply, a refusal included.
		{"group", `{"id":"1","headers":{"x-no-quota":"1"}}`, 429, `"payload":{"status":429}`, "user done cactus-done"},
		{"allowed", `{"id":"1","headers":{"x-key":"1"}}`, 200, `"payload":"in"`, ""},
		{"allowed", `{"id":"1"}`, 401, `"error":"unauthorized"`, ""},
		{"Admin.list", `{"id":"1"}`, 401, `"error":"unauthorized"`, ""},
		{"Admin.list", `{"id":"1","headers":{"x-key":"1"}}`, 200, `"x-outer":["1"]`, "outer in outer out"},
		{"Admin.open", `{"id":"1"}`, 403, `"x-outer":["1"]`, "outer in outer out"},
		// Nobody sent a request, so nothing checks one.
		{"Admin.list", `{"id":"1","entry":"function","payload":{},"run":{"id":"r"}}`, 200, `"payload":["ada"]`, ""},
		{"url", `{"id":"1","entry":"function","payload":{},"run":{"id":"r"}}`, 500, "handler_error", "needs a request"},
		{"badAuth", `{"id":"1"}`, 500, "handler_error", "auth must return"},
		{"silent", `{"id":"1"}`, 500, "handler_error", "must return next(request)"},
		{"replaced", `{"id":"1","payload":{"a":1}}`, 200, `"payload":{"a":2,"seen":"POST"}`, ""},
		{"input", `{"id":"1","payload":{"a":1,"id":"body"},"params":{"id":"path"},"http":{"method":"POST","path":"/"}}`, 200,
			`"payload":[{"a":1,"id":"path"},{"id":"path"},"POST","{\"a\":1,\"id\":\"body\"}"]`, ""},
		{"input", `{"id":"1","payload":[1]}`, 200, `"payload":[{},{},"GET",""]`, ""},
		{"nothing", `{"id":"1"}`, 200, `"payload":null`, ""},
		{"text", `{"id":"1"}`, 200, `"body":"aGk="`, ""},
		{"url", `{"id":"1","params":{"path":"x"},"http":{"method":"GET","path":"/a b/100%","query":"q=1","raw":true,"header":{"Host":["h.test:81"],"X-Name":["é"]}}}`,
			200, "", ""},
		{"notRaw", `{"id":"1","http":{"raw":true}}`, 500, "handler_error", "must return a Response"},
		{"exits", `{"id":"1"}`, 200, "xxx", ""},
	} {
		replies, logs, ok := run(t, command(t, tc.function), tc.event)
		if !ok || len(replies) != 1 {
			t.Errorf("%s: replies %v\n%s", tc.function, replies, logs)
			continue
		}
		got, _ := json.Marshal(replies[0])
		if replies[0]["status"] != tc.status || !strings.Contains(string(got), tc.want) {
			t.Errorf("%s %s: got %.300s, want %v %s\n%s", tc.function, tc.event, got, tc.status, tc.want, logs)
		}
		if flat := strings.Join(strings.Fields(logs), " "); !strings.Contains(flat, tc.logs) && tc.function != "group" {
			t.Errorf("%s: logs %q lack %q", tc.function, flat, tc.logs)
		} else if tc.function == "group" && !strings.Contains(strings.Split(logs, "\x1f")[0], "user done") {
			t.Errorf("group: work outlived the call: %q", logs)
		}
		if tc.function == "url" && tc.status == 200 {
			raw, _ := replies[0]["http"].(map[string]any)["body"].(string)
			var body []byte
			_ = json.Unmarshal([]byte(`"`+raw+`"`), &body)
			if string(body) != "[\"http://h.test:81/a%20b/100%25?q=1\",{\"path\":\"x\"},\"Ã©\"]" {
				t.Errorf("url: %s", body)
			}
		}
	}
}

func TestBackgroundFailures(t *testing.T) {
	command := project(t, chain)
	replies, logs, ok := run(t, command(t, "crash"), `{"id":"1"}`, `{"id":"2"}`)
	if ok || len(replies) != 1 || replies[0]["status"] != 500.0 || !strings.Contains(logs, "forgotten") {
		t.Errorf("a forgotten promise fails the call and ends the instance: %v %v\n%s", ok, replies, logs)
	}
	if replies, _, ok := run(t, command(t, "busy"), `{"id":"1"}`); !ok || len(replies) != 1 {
		t.Errorf("a timer must not keep the instance alive: %v %v", ok, replies)
	}
	cmd := command(t, "later")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_, _ = in.Write([]byte("{\"id\":\"1\"}\n"))
	if err := cmd.Wait(); err == nil || !strings.Contains(stderr.String(), "later") || !strings.Contains(stdout.String(), `"payload":"ok"`) {
		t.Errorf("a failure between calls ends the instance: %v\n%s", err, stderr.String())
	}
}

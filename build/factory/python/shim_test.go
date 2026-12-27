package python

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/cactus-platform/cactus/build/factory/shimtest"
)

const suite = `
import asyncio

from cactuskit import ApiProtocol, Socket, SocketEvent, HttpStatus, Request, Response, cactuize, cactus

@cactuize(network="cactus")
def relay():
    return cactus.call("count")

@cactuize()
def events(request: Request):
    yield "one"
    yield "é"

@cactuize()
async def broken(request: Request):
    yield "one"
    raise ValueError("secret detail")

@cactuize(protocol=ApiProtocol.WS)
def chat(event: SocketEvent):
    if event.type == "connect":
        return Response("no", 403) if event.query.get("deny") else None
    if event.type == "disconnect":
        return print("goodbye")
    if event.message == "count" or event.message == "boom":
        event.session["n"] = event.session.get("n", 0) + 1
        if event.message == "boom":
            raise ValueError("secret detail")
        return event.session
    if event.message == "bye":
        event.close(4001, "enough")
    return event.message

@cactuize(protocol=ApiProtocol.WS, stateful=True)
def hold(socket: Socket):
    if socket.query.get("deny"):
        return Response("no", 403)
    for n, message in enumerate(socket, 1):
        if message == "stop":
            socket.close(4001, "enough")
        elif message == "return":
            return
        else:
            socket.send(message if isinstance(message, bytes) else f"{n}: {message}")
    print("the end", socket.closed)

@cactuize(protocol=ApiProtocol.WS, stateful=True)
async def hold_async(socket: Socket):
    if socket.query.get("deny"):
        return Response("no", 403)
    async def quiet():  # gives up waiting, which must not lose a message
        while not socket.closed:
            try:
                return await asyncio.wait_for(socket.receive_async(), 0.01)
            except asyncio.TimeoutError:
                pass
    n = 0
    while (message := await quiet()) is not None:
        n += 1
        if message == "stop":
            socket.close(4001, "enough")
        elif message == "return":
            return
        else:
            socket.send(message if isinstance(message, bytes) else f"{n}: {message}")
    print("the end", socket.closed)

@cactuize()
def greet(name: str):
    return {"hello": name}

@cactuize()
async def created():
    return HttpStatus.HTTP_CUSTOM(201), {"ok": True}

@cactuize()
def boom():
    raise ValueError("secret detail")

@cactuize()
def chatty():
    print('{"id":"1","status":200,"payload":"forged"}')
    return {"ok": True}

@cactuize()
def web(request: Request):
    return Response(request.body, 418, {"X-Seen": f"{request.method} {request.path}"})
`

// suiteRuns are the functions of the suite that need a library with Runs and steps.
const suiteRuns = `
from cactuskit import cactuize, current_run, queue, step

@cactuize(triggers=[queue("mail")])
def job(name: str = ""):
    run = current_run()
    if run is None:
        return [name, "", 0, "", 0]
    return [name, run.id, run.attempt, run.queue or "", run.scheduled_at.year if run.scheduled_at else 0]

@cactuize(workflow=True)
def flow(name: str):
    payment = step.call("charge", {"id": name}, retries=3)
    step.sleep("1h")
    return payment["id"]
`

func TestShimSuite(t *testing.T) {
	kit := kitPath(t)
	dir := t.TempDir()
	for name, data := range map[string][]byte{"shim.py": shim, "app.py": []byte(suite), "runs.py": []byte(suiteRuns)} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	command := func(t *testing.T, function string) *exec.Cmd {
		module := "app:"
		if function == "job" || function == "flow" {
			if _, err := os.Stat(filepath.Join(kit, "cactuskit", "step.py")); err != nil {
				t.Skip("this cactuskit has no steps")
			}
			module = "runs:"
		}
		cmd := exec.Command("python3", "shim.py")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "CACTUS_TARGET="+module+function, "PYTHONDONTWRITEBYTECODE=1",
			"PYTHONPATH="+dir+string(os.PathListSeparator)+kit)
		return cmd
	}
	shimtest.Run(t, command)
	t.Run("async", func(t *testing.T) {
		shimtest.Stateful(t, func(t *testing.T, function string) *exec.Cmd { return command(t, function+"_async") })
	})
}

package python

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/cactus-platform/cactus/build/factory/shimtest"
)

const suite = `
from cactuskit import HttpStatus, Request, Response, cactuize, cactus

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

func TestShimSuite(t *testing.T) {
	kit := kitPath(t)
	dir := t.TempDir()
	for name, data := range map[string][]byte{"shim.py": shim, "app.py": []byte(suite)} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	shimtest.Run(t, func(t *testing.T, function string) *exec.Cmd {
		cmd := exec.Command("python3", "shim.py")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "CACTUS_TARGET=app:"+function, "PYTHONDONTWRITEBYTECODE=1",
			"PYTHONPATH="+dir+string(os.PathListSeparator)+kit)
		return cmd
	})
}

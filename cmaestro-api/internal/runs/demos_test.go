package runs_test

import (
	"cmaestro-api/internal/runs"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/build/discovery"
	"github.com/cactus-platform/cactus/build/factory"
	"github.com/cactus-platform/cactus/build/factory/golang"
	"github.com/cactus-platform/cactus/build/factory/node"
	"github.com/cactus-platform/cactus/build/factory/python"
	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/build/lookup/goanalyzer"
	"github.com/cactus-platform/cactus/build/lookup/nodeanalyzer"
	"github.com/cactus-platform/cactus/build/lookup/pyanalyzer"
	"github.com/cactus-platform/cactus/build/workflow"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/sandbox"
	"github.com/google/uuid"
)

var dockerTarget = regexp.MustCompile(`CACTUS_TARGET="([^"]+)"`)

// deployDemo serves a demo. Its functions run from the files that their images would have.
func (w *world) deployDemo(name, kit string) func(endpoint.Target) sandbox.LaunchSpec {
	w.Helper()
	files := os.DirFS("../../../sandbox/demo/" + name)
	runtime, err := discovery.Runtime{Detectors: []discovery.Detector{discovery.Go{}, discovery.Python{}, discovery.Node{}}}.Discover(files, ".", "")
	if err != nil {
		w.Fatal(err)
	}
	found, err := lookup.New(goanalyzer.Analyzer{}, pyanalyzer.Analyzer{}, nodeanalyzer.Analyzer{}).Find(context.Background(), runtime.Language, files, ".")
	if err != nil || len(found.Diagnostics) > 0 {
		w.Fatal(err, found.Diagnostics)
	}
	graphs, bad, err := workflow.Find(files, ".")
	if err != nil || len(bad) > 0 {
		w.Fatal(err, bad)
	}
	render := factory.New(golang.Adapter{}, python.Adapter{}, node.Adapter{})
	specs := map[string]sandbox.LaunchSpec{}
	w.live = crn.NewUUID()
	for _, s := range append(found.Functions(), graphs...) {
		w.releases[w.live] = append(w.releases[w.live], endpoint.Target{Version: crn.CRN{Service: crn.ServiceFunction, Type: crn.TypeFunctionVersion, ID: crn.NewUUID()}, Spec: s})
		if s.Workflow != nil && !s.Workflow.Code {
			continue // nothing runs for it
		}
		image, err := render.Render(factory.Input{Source: files, Runtime: runtime, Spec: s})
		if err != nil {
			w.Fatal(s.Name, err)
		}
		dir := w.TempDir()
		for _, f := range image.Files {
			p := filepath.Join(dir, filepath.FromSlash(f.Path))
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				w.Fatal(err)
			}
			if err := os.WriteFile(p, f.Data, 0o600); err != nil {
				w.Fatal(err)
			}
		}
		spec := sandbox.LaunchSpec{Name: s.Name, Dir: filepath.Join(dir, "app"), Env: os.Environ()}
		if m := dockerTarget.FindStringSubmatch(image.Dockerfile); m != nil {
			spec.Env = append(spec.Env, "CACTUS_TARGET="+m[1])
		}
		switch runtime.Language {
		case "python":
			spec.Cmd = []string{"python3", filepath.Join(dir, "cactus_shim.py")}
			spec.Env = append(spec.Env, "PYTHONPATH="+spec.Dir+":"+kit, "PYTHONDONTWRITEBYTECODE=1")
		case "node":
			if err := os.CopyFS(filepath.Join(spec.Dir, "node_modules", "cactuskit"), os.DirFS(filepath.Join(dir, "cactuskit"))); err != nil {
				w.Fatal(err)
			}
			spec.Cmd = []string{"/bin/sh", "-c", strings.Replace(node.Command, "/cactus/", filepath.Join(dir, "cactus")+"/", 1)}
		case "go":
			build := exec.Command("go", "build", "-o", filepath.Join(dir, "fn"), "./"+golang.MainDir)
			build.Dir, build.Env = spec.Dir, append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0")
			if out, err := build.CombinedOutput(); err != nil {
				w.Fatalf("%s: %v\n%s", s.Name, err, out)
			}
			spec.Cmd = []string{filepath.Join(dir, "fn")}
		}
		specs[s.Name] = spec
	}
	return func(t endpoint.Target) sandbox.LaunchSpec { return specs[t.Spec.Name] }
}

// The demos about Runs do what their README says, in every language. It needs what
// TestEndToEnd needs. One after the other, because they share a database.
func TestDemosEndToEnd(t *testing.T) {
	scheduler, sqlPort, kit := os.Getenv("CACTUS_TEST_SCHEDULER"), os.Getenv("CACTUS_TEST_POSTGRES"), os.Getenv("CACTUSKIT_PYTHON")
	if scheduler == "" || sqlPort == "" || kit == "" {
		t.Skip("CACTUS_TEST_SCHEDULER, CACTUS_TEST_POSTGRES or CACTUSKIT_PYTHON is not set")
	}
	const token = "a-token-for-the-test-only-0123"
	type demo struct {
		*world
		url  string
		runs *runs.Service
	}
	open := func(t *testing.T, name string) demo {
		w := newWorld(t, scheduler)
		port := freePort(t)
		srv, svc := w.open(token, port, w.deployDemo(name, kit))
		w.start(srv.URL, token, sqlPort, port)
		w.until(10*time.Second, "the start of the scheduler", func() bool { return svc.Scheduler.Ping(context.Background()) == nil })
		return demo{w, srv.URL, svc}
	}
	// post returns the field of the answer.
	post := func(d demo, path, body, field string) string {
		d.Helper()
		res, err := http.Post(d.url+"/a/shop/prod/"+path, "application/json", strings.NewReader(body))
		if err != nil {
			d.Fatal(err)
		}
		defer res.Body.Close()
		text, _ := io.ReadAll(res.Body)
		var out map[string]string
		if err := json.Unmarshal(text, &out); err != nil || out[field] == "" {
			d.Fatalf("%s: %d %s", path, res.StatusCode, text)
		}
		return out[field]
	}
	get := func(d demo, id string) runs.Run {
		run, err := d.runs.Scheduler.Get(context.Background(), d.project, uuid.MustParse(id))
		if err != nil {
			d.Log(err)
		}
		return run
	}
	ends := func(d demo, id, state, result string) runs.Run {
		d.Helper()
		var run runs.Run
		d.until(60*time.Second, id+" "+state, func() bool {
			run = get(d, id)
			return run.State == "succeeded" || run.State == "failed"
		})
		var got, want any
		_ = json.Unmarshal(run.Result, &got)
		_ = json.Unmarshal([]byte(result), &want)
		a, _ := json.Marshal(got)
		b, _ := json.Marshal(want)
		if run.State != state || string(a) != string(b) {
			d.Errorf("%s %s %s: %s, wanted %s %s", run.State, run.ErrorCode, run.Error, a, state, b)
		}
		return run
	}
	approve := func(d demo, id, data string) {
		d.Helper()
		d.until(20*time.Second, "the wait", func() bool {
			for _, s := range get(d, id).Steps {
				if s.Name == "approval" && s.State == "running" {
					return true
				}
			}
			return false
		})
		if err := d.runs.Scheduler.Send(context.Background(), d.project, uuid.MustParse(id), "approval", json.RawMessage(data)); err != nil {
			d.Fatal(err)
		}
	}

	t.Run("jobs", func(t *testing.T) {
		d := open(t, "jobs")
		id := post(d, "signup", `{"email":"ada@example.com","remind_after":1}`, "welcome")
		ends(d, id, "succeeded", `{"to":"ada@example.com","key":"`+id+`"}`)
		flaky := post(d, "signup", `{"email":"flaky@example.com"}`, "welcome")
		if run := ends(d, flaky, "succeeded", `{"to":"flaky@example.com","key":"`+flaky+`"}`); run.Attempts != 2 {
			t.Errorf("%d attempts", run.Attempts)
		}
		if run := ends(d, post(d, "signup", `{"email":"nobody"}`, "welcome"), "failed", ``); run.Attempts != 3 {
			t.Errorf("%d attempts", run.Attempts)
		}
	})
	t.Run("shop-workflows", func(t *testing.T) {
		d := open(t, "shop-workflows")
		ends(d, post(d, "order", `{"order":"o-1","amount":50}`, "run"), "succeeded", `{"payment":"payment-o-1","parcel":{"parcel":"parcel-o-1"}}`)
		ends(d, post(d, "order", `{"order":"lost-1","amount":50}`, "run"), "succeeded", `{"payment":"payment-lost-1","parcel":null}`)
		big := post(d, "order", `{"order":"o-2","amount":5000}`, "run")
		approve(d, big, `{}`)
		ends(d, big, "succeeded", `{"payment":"payment-o-2","parcel":{"parcel":"parcel-o-2"}}`)
		ends(d, post(d, "quick_order", `{"order":"o-3","amount":50}`, "run"), "succeeded", `{"receipt":{"mail":"receipt for payment-o-3"},"points":{"points":5}}`)
		ends(d, post(d, "careful_order", `{"order":"o-4","amount":50}`, "run"), "succeeded", `{"state":"shipped","parcel":"parcel-o-4"}`)
		ends(d, post(d, "careful_order", `{"order":"lost-2","amount":50}`, "run"), "succeeded", `{"state":"refunded"}`)
		no := post(d, "careful_order", `{"order":"o-5","amount":5000}`, "run")
		approve(d, no, `{"ok":false}`)
		ends(d, no, "succeeded", `{"state":"refused"}`)
	})
	t.Run("webhooks", func(t *testing.T) {
		d := open(t, "webhooks")
		send := func(secret string) string {
			cmd := exec.Command("../../../sandbox/demo/webhooks/send.sh", d.url+"/a/shop/prod/on_github", "delivery-1")
			cmd.Env = append(os.Environ(), "GITHUB_SECRET="+secret)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%v %s", err, out)
			}
			return string(out)
		}
		var first struct{ Run string }
		if err := json.Unmarshal([]byte(send("s3cret")), &first); err != nil {
			t.Fatal(err)
		}
		if again := send("s3cret"); !strings.Contains(again, first.Run) {
			t.Errorf("a second Run: %s", again)
		}
		if wrong := send("guess"); !strings.Contains(wrong, "invalid_signature") {
			t.Error(wrong)
		}
		ends(d, first.Run, "succeeded", `{"commits":2}`)
	})
	t.Run("jobs-go", func(t *testing.T) {
		d := open(t, "jobs-go")
		ends(d, post(d, "compare", `{"first":"Rome","second":"Lisbon"}`, "run"), "succeeded", `"LISBON sold 600"`)
		env := runs.Environment{Project: d.project, Name: "prod"}
		run, err := d.runs.Create(context.Background(), runs.Order{Environment: env, Function: "Reports.Collect"})
		if err != nil {
			t.Fatal(err)
		}
		ends(d, run.String(), "succeeded", `{"city":"Paris","sales":500}`)
	})
	t.Run("workflow-node", func(t *testing.T) {
		d := open(t, "workflow-node")
		ends(d, post(d, "trip", `{"city":"Rome"}`, "run"), "succeeded", `{"train":"train-Rome","hotel":"hotel-Rome","nights":2}`)
		ends(d, post(d, "trip", `{"city":"Atlantis"}`, "run"), "succeeded", `{"canceled":"Atlantis"}`)
		ends(d, post(d, "wish", `{"city":"Oslo"}`, "run"), "succeeded", `{"city":"Oslo","found":4}`)
	})
}

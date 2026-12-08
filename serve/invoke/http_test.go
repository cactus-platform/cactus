package invoke

import (
	"encoding/json"
	"testing"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/serve/endpoint"
)

func TestHTTPRequestReachesOnlyRawFunctionsInFull(t *testing.T) {
	raw := target("web", "", endpoint.MethodAny, "/{path...}", lookup.Resources{})
	raw.Spec.Entries[0].Params[endpoint.ParamRequest] = endpoint.RequestRaw
	f := newFixture(raw, target("json", "", "POST", "/", lookup.Resources{}))

	event := func() endpoint.Event {
		return endpoint.Event{
			Payload: json.RawMessage(`{nope`),
			HTTP:    &endpoint.HTTPRequest{Query: "q=1", Header: map[string][]string{"A": {"b"}}, Body: []byte("{nope")},
		}
	}

	if r := f.do("patch", "/web/a/b", event()); r.Result.Status != 200 {
		t.Fatalf("%+v", r.Result)
	}
	got := f.runner.events[0]
	if got.Payload != nil || !got.HTTP.Raw || got.HTTP.Method != "PATCH" || got.HTTP.Path != "/a/b" ||
		string(got.HTTP.Body) != "{nope" || got.Params["path"] != "a/b" {
		t.Fatalf("raw event: %+v %+v", got, got.HTTP)
	}

	if r := f.do("POST", "/json", event()); r.Result.Status != 400 || r.Result.Error.Code != "invalid_json" {
		t.Fatalf("%+v", r.Result)
	}
	ev := event()
	ev.Payload = json.RawMessage(`{}`)
	f.do("POST", "/json", ev)
	got = f.runner.events[1]
	if got.HTTP.Raw || got.HTTP.Body != nil || got.HTTP.Header != nil || got.HTTP.Method != "POST" || got.HTTP.Query != "q=1" {
		t.Fatalf("json event: %+v", got.HTTP)
	}
}

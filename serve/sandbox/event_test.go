package sandbox

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cactus-platform/cactus/serve/endpoint"
)

// The shim must receive every part of an event that is meant for it.
func TestTheShimReceivesTheWholeEvent(t *testing.T) {
	const echo = `echo '{"ready":true}'; while read -r line; do id=$(printf '%s' "$line" | sed 's/.*"id":"\([^"]*\)".*/\1/'); printf '{"id":"%s","status":200,"payload":%s}\n' "$id" "$line"; printf '\037cactus-done %s\n' "$id" >&2; done`
	inst, err := ProcessProvider{}.Launch(context.Background(), LaunchSpec{Name: "echo", Cmd: []string{"/bin/sh", "-c", echo}})
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()
	ev := endpoint.Event{
		ID: "1", Payload: json.RawMessage(`{"a":1}`), Headers: map[string]string{"h": "v"}, Params: map[string]string{"p": "q"},
		Identity: "cactp_x", Debug: true, HTTP: &endpoint.HTTPRequest{Method: "GET", Path: "/"},
		Entry: "queue", Run: &endpoint.Run{ID: "r"},
	}
	res, err := inst.Invoke(context.Background(), ev)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(res.Payload, &got); err != nil {
		t.Fatalf("%s: %v", res.Payload, err)
	}
	for _, field := range []string{"id", "payload", "headers", "params", "identity", "debug", "http", "entry", "run"} {
		if len(got[field]) == 0 {
			t.Errorf("%s does not reach the shim: %s", field, res.Payload)
		}
	}
}

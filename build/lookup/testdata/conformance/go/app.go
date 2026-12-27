// Package app declares the functions of expected.json.
package app

import (
	"context"
	"encoding/json"
)

type greeting struct {
	Name string `json:"name,omitempty"`
}

//cactus:function
func Hello(_ context.Context, in greeting) (map[string]string, error) {
	return map[string]string{"hello": in.Name}, nil
}

//cactus:function method=POST
func Create(_ context.Context, in struct {
	Order map[string]any `json:"order"`
}) (any, error) {
	return in.Order, nil
}

//cactus:function path=/{id} memory=512Mi timeout=10s cache=5m vary=accept-language,x-tier
func Item(_ context.Context, in *item) (*item, error) { return in, nil }

// Counts characters, words and lines.
//
// A second paragraph.
//
//cactus:function visibility=project,tools/prod/mcp scopes=cactus.v1.project.get,cactus.role.viewer@shop network=cactus warm=0
//cactus:attribute example.v1.tool=true
//cactus:attribute example.v1.order=2
//cactus:attribute example.v1.args.text=The text to measure
//cactus:attribute owner.team=core
func Described(_ context.Context, in struct {
	Text string `json:"text"`
}) (int, error) {
	return len(in.Text), nil
}

type event struct{ Session json.RawMessage }

//cactus:function websocket=true path=/{room}
func Chat(context.Context, event) (string, error) { return "", nil }

type socket interface{ Send(text string) error }

//cactus:function websocket=true stateful=true
func Talk(_ context.Context, s socket) error { return s.Send("hi") }

// Admin is for people who may do everything.
//
//cactus:controller prefix=manage visibility=private network=cactus warm=1 memory=256Mi retries=2 on_error=queue:alerts
//cactus:attribute owner.team=core
type Admin struct{}

//cactus:function warm=0 memory=64Mi retries=0 on_success=Create on_error=
//cactus:cron 0 3 * * * Europe/Paris
//cactus:cron @daily
//cactus:queue clean
//cactus:webhook github CLEAN_SECRET
func (*Admin) Clean(context.Context) (any, error) { return nil, nil }

//cactus:function workflow=true
func Buy(_ context.Context, in struct {
	ID string `json:"id"`
}) (string, error) {
	return in.ID, nil
}

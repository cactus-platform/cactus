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

// Package app declares the functions of expected.json.
package app

import "context"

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

//cactus:function path=/{id} memory=512Mi timeout=10s
func Item(_ context.Context, in *item) (*item, error) { return in, nil }

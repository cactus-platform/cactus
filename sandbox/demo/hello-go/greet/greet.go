// Package greet is the smallest Go project: one GET and one POST function.
package greet

import (
	"context"
	"fmt"
)

// Greeting is the input of Hello.
type Greeting struct {
	Name string `json:"name"`
}

// Hello greets by name.
//
//cactus:function method=GET
func Hello(_ context.Context, in Greeting) (map[string]string, error) {
	if in.Name == "" {
		in.Name = "world"
	}
	fmt.Println("saying hello to", in.Name) // shows up in `cactus logs`
	return map[string]string{"hello": in.Name}, nil
}

// Echo returns what it was sent.
//
//cactus:function method=POST
func Echo(_ context.Context, body map[string]any) (map[string]any, error) {
	return map[string]any{"you_sent": body}, nil
}

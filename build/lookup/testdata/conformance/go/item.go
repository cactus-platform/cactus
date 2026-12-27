package app

import "context"

// item is declared in another file than the function using it.
type item struct {
	ID     string `json:"id"`
	hidden bool
	Skip   int `json:"-"`
}

// Removes someone.
//
//cactus:function method=DELETE path=/{id}
//cactus:attribute kind=admin
func (Admin) Remove(_ context.Context, in item) (string, error) { return in.ID, nil }

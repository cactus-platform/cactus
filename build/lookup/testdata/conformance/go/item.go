package app

// item is declared in another file than the function using it.
type item struct {
	ID     string `json:"id"`
	hidden bool
	Skip   int `json:"-"`
}

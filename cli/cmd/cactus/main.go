// Command cactus deploys projects to Cactus and watches them run.
package main

import (
	"context"
	"os"
	"os/signal"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	a := &app{out: os.Stdout, err: os.Stderr, getenv: os.Getenv, stdin: os.Stdin}
	os.Exit(a.run(ctx, os.Args[1:]))
}

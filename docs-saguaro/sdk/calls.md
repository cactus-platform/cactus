---
description: Call functions, start work without waiting, and read what they print.
---

# Calls, runs and logs

## Call a function

```go
package main

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"os"

	cactus "github.com/cactus-platform/saguaro/sdk/go"
)

func main() {
	client := &cactus.Client{BaseURL: os.Getenv("CACTUS_API"), Token: os.Getenv("CACTUS_TOKEN")}
	var body bytes.Buffer
	reply, err := client.Invoke(context.Background(), os.Args[1], "prod", "POST", "orders", []byte(`{"item": 1}`), false, &body)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(reply.Status, reply.InvocationID, body.String())
}
```

The arguments are the project id, the environment, tag or preview, the method, the path, the body, and whether it is a debug call. A
stream is written as it arrives, so `os.Stdout` works as well as a buffer. `InvokeByName` takes a function instead of a method and a path.

## Start a run, and wait for it

A [run](https://docs.cactus.bluepelicansoft.com/build-functions/runs) goes on without you, and is tried again when it fails.

```go
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	cactus "github.com/cactus-platform/saguaro/sdk/go"
)

func order(ctx context.Context, client *cactus.Client, project string) (json.RawMessage, error) {
	id, err := client.StartRun(ctx, project, "prod", "process-order", json.RawMessage(`{"order_id": "o-1"}`), 0)
	if err != nil {
		return nil, err
	}
	for {
		run, err := client.Run(ctx, project, id)
		if err != nil {
			return nil, err
		}
		switch run.State {
		case "succeeded":
			return run.Result, nil
		case "failed", "canceled":
			return nil, fmt.Errorf("run %s %s: %s %s", id, run.State, run.ErrorCode, run.Error)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func main() {}
```

`SendEvent` gives a [workflow](https://docs.cactus.bluepelicansoft.com/build-functions/workflows) what it waits for. `RestartRun` begins a run again and returns a new id.

## Follow the logs

```go
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"time"

	cactus "github.com/cactus-platform/saguaro/sdk/go"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	client := &cactus.Client{BaseURL: os.Getenv("CACTUS_API"), Token: os.Getenv("CACTUS_TOKEN")}
	filter := cactus.LogFilter{Project: os.Args[1], Environment: "prod", Backlog: 50}
	err := client.Logs(ctx, filter, true, time.Second, func(l cactus.LogLine) {
		fmt.Println(l.Time.Format(time.TimeOnly), l.Function, l.Message)
	})
	if err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
```

With `true` it follows, and after a broken connection goes on behind the last line it saw. With `false` it returns once
no line came for the given time.

## Look back

`Calls`, `Lines`, `Stats`, `Trace`, `Usage` and `Map` take a `cactus.Past`: a project, maybe an environment and a function, and `Since`, a time or `"2h"`.
They need the [history](https://docs.cactus.bluepelicansoft.com/operate/observability) of the platform. Times in the answers are in microseconds.

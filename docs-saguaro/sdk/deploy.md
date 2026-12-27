---
description: Upload a directory, wait for its build, and go back when it was a mistake.
---

# Deploy and follow

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	cactus "github.com/cactus-platform/saguaro/sdk/go"
)

func deploy(ctx context.Context, client *cactus.Client, project, dir string) error {
	archive, err := cactus.ZipDir(dir)
	if err != nil {
		return err
	}
	sent, err := client.DeployChanged(ctx, cactus.Source{Project: project, Environment: "staging"}, archive)
	if err != nil {
		return err
	}
	fmt.Printf("sent %d of %d files\n", sent.Sent, sent.Files)

	done, err := client.WaitDeployment(ctx, project, sent.Deployment, 2*time.Second, func(status string) { fmt.Println(status) })
	if err != nil {
		return err // about asking, not about the build
	}
	if done.Status != "ready" {
		return fmt.Errorf("deployment %d %s: %s\n%s", done.Number, done.Status, done.Reason, done.Output)
	}
	fmt.Println("changed:", done.Changed)
	return nil
}

func main() {
	client := &cactus.Client{BaseURL: os.Getenv("CACTUS_API"), Token: os.Getenv("CACTUS_TOKEN")}
	if err := deploy(context.Background(), client, os.Args[1], "."); err != nil {
		log.Fatal(err)
	}
}
```

- `ZipDir` leaves out what `cactus deploy` does: `.env` files, what `.cactusignore` names, links and caches. `Files` lists both sides without packing.
- `DeployChanged` only sends files that the platform does not have. `Deploy` always sends all, from an `io.Reader`.
- For a new project, leave `Project` empty and set `Name`. The answer has the new id in `sent.Project.ID`.
- An archive has `cactus.MaxUpload` bytes at most, 10 MiB.

## Go back, or forward

```go
package main

import (
	"context"

	cactus "github.com/cactus-platform/saguaro/sdk/go"
)

// undo serves the last deployment with other code again.
func undo(ctx context.Context, client *cactus.Client, project string) error {
	_, err := client.Rollback(ctx, project, "prod", "")
	return err
}

// release serves in prod what staging serves now.
func release(ctx context.Context, client *cactus.Client, project string) error {
	staging, err := client.Environment(ctx, project, "staging")
	if err != nil || staging.Deployment == nil {
		return err
	}
	_, err = client.Promote(ctx, project, "prod", "staging", staging.Deployment.ID)
	return err
}

func main() {}
```

`Promote` takes the deployment that you looked at. When staging serves another one by now, it answers a 409 instead of
promoting something that nobody checked.

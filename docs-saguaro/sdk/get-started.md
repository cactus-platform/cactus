---
description: The Go client of the Cactus API, for your own programs.
---

# Get started

```sh
go get github.com/cactus-platform/saguaro/sdk/go
```

It needs Go 1.25, and only uses the standard library. The package is called `cactus`:

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	cactus "github.com/cactus-platform/saguaro/sdk/go"
)

func main() {
	ctx := context.Background()
	client := &cactus.Client{BaseURL: os.Getenv("CACTUS_API"), Token: os.Getenv("CACTUS_TOKEN")}

	projects, err := client.ListProjects(ctx)
	if err != nil {
		log.Fatal(err)
	}
	for _, p := range projects {
		fmt.Println(p.ID, p.Name, p.Status)
	}
}
```

A `Client` can be used by several goroutines at once. Set its `HTTP` field for a proxy, certificates or a time limit of your own;
the default is 5 minutes, and none for streams.

{% hint style="info" %}
To call other functions **from a function**, use [cactuskit](https://github.com/qerdinger/cactuskit) instead. It gets an
identity for the function, without a token.
{% endhint %}

## Use the login of the command line

The package `profile` chooses the platform as [`cactus` does](../cli/platforms.md#what-comes-first), and never sends the token of one platform to another:

```go
package main

import (
	"fmt"
	"log"
	"os"

	cactus "github.com/cactus-platform/saguaro/sdk/go"
	"github.com/cactus-platform/saguaro/sdk/go/profile"
)

func connect() (*cactus.Client, error) {
	path, err := profile.Path(os.Getenv)
	if err != nil {
		return nil, err
	}
	config, err := profile.Load(path)
	if err != nil {
		return nil, err
	}
	to, err := config.Choose(profile.Options{}, os.Getenv)
	if err != nil {
		return nil, err
	}
	return &cactus.Client{BaseURL: to.API, Token: to.Token}, nil
}

func main() {
	client, err := connect()
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(client.BaseURL)
}
```

## What it covers

| To | Methods |
|---|---|
| [deploy](deploy.md) | `Deploy`, `DeployChanged`, `WaitDeployment`, `Deployments`, `Rollback`, `Promote` |
| manage projects | `CreateProject`, `Status`, `Environments`, `Functions`, `Bind`, `AddDomain`, `VerifyDomain` |
| set variables | `SetEnv`, `EnvNames`, `UnsetEnv`, `RetireEnv` |
| [call and watch](calls.md) | `Invoke`, `InvokeByName`, `Runs`, `StartRun`, `SendEvent`, `Logs`, `Calls`, `Trace`, `Stats` |
| administer | `Users`, `Groups`, `GiveRole`, `CheckAccess`, `CreateToken`, `Settings`, `Stack` |

[pkg.go.dev](https://pkg.go.dev/github.com/cactus-platform/saguaro/sdk/go) lists all of them. For a route without a method,
`client.Do` takes a path of the [HTTP API](https://docs.cactus.bluepelicansoft.com/reference/http-api) below `/api/v1`.

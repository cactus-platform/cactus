---
description: Tell errors of the API apart, and work with platforms that are older than the SDK.
---

# Errors and older platforms

What the API refuses is a `*cactus.APIError`, with the HTTP status and a code:

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	cactus "github.com/cactus-platform/saguaro/sdk/go"
)

func verify(ctx context.Context, client *cactus.Client, project, host string) error {
	_, err := client.VerifyDomain(ctx, project, host)
	var refused *cactus.APIError
	switch {
	case errors.As(err, &refused) && refused.NoRoute():
		return errors.New("this platform has no domains yet: it must be upgraded")
	case errors.As(err, &refused) && refused.Code == "domain_not_verified":
		return errors.New("the DNS record is not there yet: try again in a few minutes")
	case errors.As(err, &refused) && refused.Status == http.StatusForbidden:
		return fmt.Errorf("not allowed: %s", refused.Message)
	}
	return err
}

func main() {}
```

- Compare `Code`, not `Message`: the text can change. [Errors](https://docs.cactus.bluepelicansoft.com/reference/errors) lists the codes.
- A function that answers a 500 is **no error** of `Invoke`. Look at `reply.Status`.
- `WaitDeployment` only fails when it could not ask. Look at `Status` of what it returns.

## Older platforms

The SDK is newer than some platforms it talks to.

- `NoRoute()` says that the platform does not know the request at all, unlike a project that does not exist.
- `Platform` returns the version of the platform, and which version of the command line it recommends.
- `HasDeployments` tells whether it can deploy to a chosen environment.
- `DeployChanged` sends everything when the platform cannot say what it has.

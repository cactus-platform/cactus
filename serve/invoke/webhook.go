package invoke

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/cactus-platform/cactus/build/lookup"
	"github.com/cactus-platform/cactus/catalog"
	"github.com/cactus-platform/cactus/id/crn"
	"github.com/cactus-platform/cactus/serve/endpoint"
	"github.com/cactus-platform/cactus/serve/webhook"
	"github.com/cactus-platform/cactus/settings"
)

// deliver begins the Run that a webhook asks for. Its signature is what lets it in, not
// the visibility of the function or a token.
func (i *Invoker) deliver(ctx context.Context, req Request, f found, hook lookup.Binding) Response {
	switch {
	case i.Start == nil:
		return fail(503, "scheduler_unavailable", "this Cactus does not run webhooks")
	case f.alias != catalog.AliasEnv:
		return fail(409, "not_an_environment", "only environments take webhooks, not tags or previews")
	case req.Event.HTTP == nil:
		return fail(400, "bad_request", "a webhook is a request")
	}
	secret, err := i.webhookSecret(ctx, req, f.release, hook.Params["secret"])
	if err != nil {
		log.Printf("invoke: the secret of a webhook of %s of %s/%s: %v", f.target.Spec.Name, req.Project.ID, req.Alias, err)
		return fail(503, "unavailable", "the signature cannot be checked now")
	}
	body := req.Event.HTTP.Body
	d, err := webhook.Verify(hook.Params["provider"], secret, req.Event.Headers, body, i.now())
	switch {
	case errors.Is(err, webhook.ErrSignature):
		return fail(401, "invalid_signature", err.Error())
	case errors.Is(err, webhook.ErrBody):
		return fail(400, "invalid_webhook", err.Error())
	case err != nil:
		log.Printf("invoke: a webhook of %s of %s/%s: variable %s: %v", f.target.Spec.Name, req.Project.ID, req.Alias, hook.Params["secret"], err)
		return fail(503, "unavailable", "the signature cannot be checked now")
	}
	input, err := json.Marshal(map[string]any{"payload": json.RawMessage(body), "event": d.Event, "delivery": d.ID})
	if err != nil {
		return fail(400, "invalid_webhook", "the body must be JSON")
	}
	// Nobody's rights but its own, even if the request had a token.
	return i.Start(ctx, Start{
		Project: req.Project, Environment: req.Alias, Function: f.target.Spec.Name, Input: input,
		Kind: endpoint.EntryWebhook, Delivery: hook.Params["provider"] + " " + hook.Params["path"] + " " + d.ID,
	})
}

type hookSecret struct {
	release crn.CRN
	env     map[string]string // those variables that webhooks name
	read    time.Time
}

// webhookSecret returns a variable of an environment. It is kept for as long as other
// secrets are (env.refresh): anyone can send a request, and must not cause a read each time.
func (i *Invoker) webhookSecret(ctx context.Context, req Request, release crn.CRN, name string) (string, error) {
	if i.Env == nil {
		return "", errors.New("environments have no variables here")
	}
	ttl := i.EnvRefresh
	if ttl == 0 {
		set, err := req.Settings()
		if err != nil {
			return "", fmt.Errorf("settings: %w", err)
		}
		ttl = set.Duration(settings.EnvRefresh)
	}
	key := req.Project.ID.String() + "/" + req.Alias
	i.mu.Lock()
	kept, ok := i.hookSecrets[key]
	i.mu.Unlock()
	if ok && kept.release == release && i.now().Sub(kept.read) < ttl {
		if v, ok := kept.env[name]; ok {
			return v, nil
		}
	}
	vars, err := i.Env.Resolve(ctx, req.Project, req.Alias)
	if err != nil {
		return "", err
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if !ok || kept.release != release || i.now().Sub(kept.read) >= ttl {
		kept = hookSecret{release: release, read: i.now()}
	}
	env := map[string]string{name: vars.Env[name]} // empty when there is none, which lets nobody in
	for k, v := range kept.env {
		if k != name {
			env[k] = v
		}
	}
	kept.env = env
	if i.hookSecrets == nil {
		i.hookSecrets = map[string]hookSecret{}
	}
	i.hookSecrets[key] = kept
	return env[name], nil
}

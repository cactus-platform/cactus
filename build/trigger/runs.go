package trigger

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // the image of the API has no time zones

	"github.com/robfig/cron/v3"

	"github.com/cactus-platform/cactus/build/lookup"
)

// Function is the kind of a destination that is a function. It starts nothing itself.
const Function = "function"

// DefaultRetries is how often a Run from a queue or a webhook is tried again when the function does
// not say. A schedule has its next time instead, and a function that is a destination may
// not be made for it.
const DefaultRetries = 3

// Providers are how the senders of webhooks sign them (serve/webhook checks it).
var Providers = []string{"github", "standard", "stripe"}

// WebhookFields are what a function gets from a webhook.
var WebhookFields = []string{"payload", "event", "delivery"}

// MaxRetries is the largest number of retries. The waits grow to an hour each.
const MaxRetries = 100

// parser reads schedules. The scheduler has the same one: see internal/timer there.
var parser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// ParseSchedule checks a schedule and its time zone, UTC when empty.
func ParseSchedule(schedule, timezone string) error {
	if strings.HasPrefix(schedule, "@every") {
		return errors.New("@every has no fixed times: write */5 * * * * for every 5 minutes")
	}
	if strings.Contains(schedule, "TZ=") {
		return errors.New("the time zone is a parameter of its own: timezone")
	}
	zone, err := time.LoadLocation(timezone)
	if err != nil || timezone == "Local" {
		return fmt.Errorf("there is no time zone %q; use a name such as Europe/Paris", timezone)
	}
	s, err := parser.Parse(schedule)
	if err != nil {
		return fmt.Errorf("%q is not a schedule such as 0 3 * * * (minute, hour, day, month, weekday): %w", schedule, err)
	}
	if s.Next(time.Now().In(zone)).IsZero() {
		return fmt.Errorf("%q never comes", schedule)
	}
	return nil
}

// Requested reports whether a request can start the function.
func Requested(s lookup.Spec) bool { return delivered(s, Direct) }

// IsQueued reports whether something that nobody waits for starts the function.
func IsQueued(s lookup.Spec) bool { return delivered(s, Queued) }

// NeedsRequest reports whether the function cannot work without one: its middlewares
// would be skipped, or it reads the request itself.
func NeedsRequest(s lookup.Spec) bool {
	return len(s.Middlewares) > 0 || slices.ContainsFunc(s.Entries, func(b lookup.Binding) bool {
		return b.Kind == WebSocket || b.Params["request"] == "raw"
	})
}

func delivered(s lookup.Spec, how Delivery) bool {
	return slices.ContainsFunc(s.Entries, func(b lookup.Binding) bool {
		k, ok := Find(b.Kind)
		return ok && k.Delivery == how
	})
}

// checkRuns reports what does not fit a function that is started without a request.
func checkRuns(s lookup.Spec) []lookup.Diagnostic {
	var out []lookup.Diagnostic
	report := func(severity lookup.Severity, code, format string, args ...any) {
		out = append(out, lookup.Diagnostic{
			Severity: severity, Code: code, File: s.File, Line: s.Line, Message: s.Name + ": " + fmt.Sprintf(format, args...),
		})
	}
	own := func(option string) bool { return !slices.Contains(s.Inherited, option) }
	var kinds []string
	for _, b := range s.Entries {
		if k, ok := Find(b.Kind); ok && k.Supported && k.Delivery == Queued && !slices.Contains(kinds, b.Kind) {
			kinds = append(kinds, b.Kind)
		}
		if b.Kind == Cron && b.Params["schedule"] != "" {
			if err := ParseSchedule(b.Params["schedule"], b.Params["timezone"]); err != nil {
				report(lookup.SeverityError, CodeSchedule, "cron: %v", err)
			}
		}
	}
	for _, b := range s.Entries {
		if p := b.Params["provider"]; b.Kind == Webhook && p != "" && !slices.Contains(Providers, p) {
			report(lookup.SeverityError, CodeParams, "webhook: Cactus does not know how %q signs, only %s", p, strings.Join(Providers, ", "))
		}
		if b.Kind == Webhook && strings.ContainsAny(b.Params["path"], "{}") {
			report(lookup.SeverityError, CodeParams, "webhook: the path has no parameters, which the function would not get")
		}
	}
	if s.Retries != nil && *s.Retries > MaxRetries {
		report(lookup.SeverityError, CodeParams, "retries: %d is more than %d", *s.Retries, MaxRetries)
	}
	if s.Workflow != nil && len(kinds) == 0 {
		return out // always a Run, whatever starts it
	}
	if len(kinds) == 0 {
		if s.Retries != nil && own(lookup.OptionRetries) || s.OnSuccess != nil && own(lookup.OptionOnSuccess) || s.OnError != nil && own(lookup.OptionOnError) {
			report(lookup.SeverityWarning, CodeNoEffect, "retries, on_success and on_error are about Runs: they do nothing for requests, only when the function is itself a destination or run by hand")
		}
		return out
	}
	by := strings.Join(kinds, " and ")
	if s.Auth != "" {
		switch {
		case Requested(s):
			report(lookup.SeverityWarning, CodeRequestOnly, "auth is about requests: it does not run for %s", by)
		case own(lookup.OptionAuth):
			report(lookup.SeverityError, CodeRequestOnly, "auth would never run: no request starts this function, only %s", by)
		default:
			report(lookup.SeverityWarning, CodeRequestOnly, "the auth of %s does not run for this function: no request starts it, only %s", s.Controller, by)
		}
	}
	if len(s.Middlewares) > 0 {
		report(lookup.SeverityError, CodeRequestOnly, "middlewares run around requests, and would not run for %s (%s)", by, strings.Join(s.Middlewares, ", "))
	}
	for _, b := range s.Entries {
		if b.Kind == "http" && b.Params["request"] == "raw" {
			report(lookup.SeverityError, CodeRequestOnly, "it takes a request, which %s does not have", by)
			break
		}
	}
	for _, a := range s.Args {
		switch {
		case !a.Required:
		case slices.Contains(kinds, Cron):
			report(lookup.SeverityError, CodeRequestOnly, "a schedule has no value for the argument %q: give it a default", a.Name)
		case slices.Contains(kinds, Webhook) && !slices.Contains(WebhookFields, a.Name):
			report(lookup.SeverityError, CodeRequestOnly, "a webhook has no value for the argument %q, only for %s: give it a default", a.Name, strings.Join(WebhookFields, ", "))
		}
	}
	return out
}

// Platform is what a project is deployed on.
type Platform struct {
	Language  string
	Scheduler bool
	// Variables are those that some environment of the project has. Nil when nobody knows.
	Variables map[string]bool
}

// languages are those whose shims know Runs.
var languages = []string{"python", "node", "go"}

// CheckProject reports what is wrong between the functions of a project.
func CheckProject(specs []lookup.Spec, on Platform) []lookup.Diagnostic {
	var out []lookup.Diagnostic
	functions, queues := map[string]lookup.Spec{}, map[string]string{}
	for _, s := range specs {
		functions[s.Name] = s
	}
	for _, s := range specs {
		report := func(code, format string, args ...any) {
			out = append(out, lookup.Diagnostic{
				Severity: lookup.SeverityError, Code: code, File: s.File, Line: s.Line, Message: s.Name + ": " + fmt.Sprintf(format, args...),
			})
		}
		if s.Workflow != nil && !IsQueued(s) && !on.Scheduler {
			report(CodeScheduler, "this Cactus has no scheduler, which workflows need; an admin can install one")
		}
		if IsQueued(s) {
			switch {
			case !s.Graph() && !slices.Contains(languages, on.Language):
				report(CodeUnsupported, "cron, queue and webhook are not supported in %s yet", on.Language)
			case !on.Scheduler:
				report(CodeScheduler, "this Cactus has no scheduler, so nothing would start it; an admin can install one")
			}
		}
		for _, b := range s.Entries {
			if secret := b.Params["secret"]; b.Kind == Webhook && secret != "" && on.Variables != nil && !on.Variables[secret] {
				report(CodeSecret, "webhook: no environment has the variable %q. Name the variable with the secret here, and declare it under env in cactus.yaml", secret)
			}
			name := b.Params["name"]
			if b.Kind != Queue || name == "" {
				continue
			}
			if other, taken := queues[name]; taken {
				report(CodeQueue, "the queue %q already starts %s: a queue has one function", name, other)
				continue
			}
			queues[name] = s.Name
		}
	}
	for _, s := range specs {
		for _, option := range []struct {
			name string
			to   []lookup.Binding
		}{{lookup.OptionOnSuccess, s.OnSuccess}, {lookup.OptionOnError, s.OnError}} {
			for _, d := range option.to {
				if problem := missing(d, functions, queues); problem != "" {
					out = append(out, lookup.Diagnostic{
						Severity: lookup.SeverityError, Code: CodeDestination, File: s.File, Line: s.Line, Message: fmt.Sprintf("%s: %s: %s", s.Name, option.name, problem),
					})
				}
			}
		}
	}
	return out
}

func missing(d lookup.Binding, functions map[string]lookup.Spec, queues map[string]string) string {
	name := d.Params["name"]
	switch d.Kind {
	case Queue:
		if queues[name] == "" {
			return fmt.Sprintf("no function takes the queue %q", name)
		}
	case Function:
		f, ok := functions[name]
		if !ok {
			return fmt.Sprintf("the project has no function %q", name)
		}
		if slices.ContainsFunc(f.Entries, func(b lookup.Binding) bool { return b.Kind == WebSocket }) {
			return fmt.Sprintf("%s serves WebSockets, and takes no input", name)
		}
		if NeedsRequest(f) {
			return fmt.Sprintf("%s needs a request, for its middlewares or itself", name)
		}
	default:
		return fmt.Sprintf("%q is neither a queue nor a function", d.Kind)
	}
	return ""
}

// Retries is how often a Run of a kind is tried again after an error of the function.
func Retries(s lookup.Spec, kind string) int {
	switch {
	case s.Graph():
		return 0 // its steps are tried again, not the whole
	case s.Retries != nil:
		return *s.Retries
	case kind == Queue, kind == Webhook, s.Workflow != nil: // which goes on after its last step
		return DefaultRetries
	}
	return 0
}

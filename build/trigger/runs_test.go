package trigger

import (
	"strings"
	"testing"

	"github.com/cactus-platform/cactus/build/lookup"
)

func bind(kind string, params ...string) lookup.Binding {
	b := lookup.Binding{Kind: kind, Params: map[string]string{}}
	for i := 0; i < len(params); i += 2 {
		b.Params[params[i]] = params[i+1]
	}
	return b
}

func codes(diags []lookup.Diagnostic) string {
	var out []string
	for _, d := range diags {
		out = append(out, string(d.Severity)[:1]+d.Code)
	}
	return strings.Join(out, " ")
}

func TestCheckRuns(t *testing.T) {
	daily, one := []lookup.Binding{bind("cron", "schedule", "@daily")}, 1
	mixed := []lookup.Binding{bind("http", "method", "GET", "path", "/"), bind("queue", "name", "mail")}
	hook := []lookup.Binding{bind("webhook", "provider", "github", "secret", "S", "path", "/")}
	for name, c := range map[string]struct {
		spec lookup.Spec
		want string
	}{
		"cron":                    {lookup.Spec{Entries: daily}, ""},
		"every five minutes":      {lookup.Spec{Entries: []lookup.Binding{bind("cron", "schedule", "*/5 * * * *", "timezone", "Europe/Paris")}}, ""},
		"no schedule":             {lookup.Spec{Entries: []lookup.Binding{bind("cron")}}, "eTRG103"},
		"six fields":              {lookup.Spec{Entries: []lookup.Binding{bind("cron", "schedule", "0 0 3 * * *")}}, "eTRG105"},
		"@every":                  {lookup.Spec{Entries: []lookup.Binding{bind("cron", "schedule", "@every 1s")}}, "eTRG105"},
		"never":                   {lookup.Spec{Entries: []lookup.Binding{bind("cron", "schedule", "0 0 30 2 *")}}, "eTRG105"},
		"no such zone":            {lookup.Spec{Entries: []lookup.Binding{bind("cron", "schedule", "@daily", "timezone", "Mars/Base")}}, "eTRG105"},
		"required argument":       {lookup.Spec{Entries: daily, Args: []lookup.Param{{Name: "a"}, {Name: "b", Required: true}}}, "eTRG106"},
		"queue with an argument":  {lookup.Spec{Entries: mixed, Args: []lookup.Param{{Name: "b", Required: true}}}, ""},
		"auth":                    {lookup.Spec{Entries: daily, Auth: "check"}, "eTRG106"},
		"auth of the class":       {lookup.Spec{Entries: daily, Auth: "check", Inherited: []string{"auth"}}, "wTRG106"},
		"auth for its requests":   {lookup.Spec{Entries: mixed, Auth: "check"}, "wTRG106"},
		"middlewares":             {lookup.Spec{Entries: mixed, Middlewares: []string{"log"}}, "eTRG106"},
		"raw":                     {lookup.Spec{Entries: []lookup.Binding{bind("http", "request", "raw"), bind("queue", "name", "a")}}, "eTRG106"},
		"webhook":                 {lookup.Spec{Entries: hook, Args: []lookup.Param{{Name: "payload", Required: true}, {Name: "x"}}}, ""},
		"webhook, more arguments": {lookup.Spec{Entries: hook, Args: []lookup.Param{{Name: "ref", Required: true}}}, "eTRG106"},
		"webhook without secret":  {lookup.Spec{Entries: []lookup.Binding{bind("webhook", "provider", "github")}}, "eTRG103"},
		"unknown provider":        {lookup.Spec{Entries: []lookup.Binding{bind("webhook", "provider", "gitlab", "secret", "S")}}, "eTRG103"},
		"webhook with a {path}":   {lookup.Spec{Entries: []lookup.Binding{bind("webhook", "provider", "github", "secret", "S", "path", "/{id}")}}, "eTRG103"},
		"on_error for requests":   {lookup.Spec{Entries: mixed[:1], Retries: &one}, "wTRG104"},
		"on_error from the class": {lookup.Spec{Entries: mixed[:1], Retries: &one, Inherited: []string{"retries"}}, ""},
	} {
		if got := codes(Check(c.spec)); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestCheckProject(t *testing.T) {
	on := Platform{Language: "python", Scheduler: true}
	send := lookup.Spec{Name: "send", Entries: []lookup.Binding{bind("queue", "name", "mail")}}
	chat := lookup.Spec{Name: "chat", Entries: []lookup.Binding{bind("websocket", "path", "/")}}
	to := func(d ...lookup.Binding) lookup.Spec { return lookup.Spec{Name: "from", OnError: d} }
	for name, c := range map[string]struct {
		specs []lookup.Spec
		on    Platform
		want  string
	}{
		"fine":              {[]lookup.Spec{send, to(bind("queue", "name", "mail"), bind("function", "name", "send"))}, on, ""},
		"no scheduler":      {[]lookup.Spec{send, chat}, Platform{Language: "python"}, "eTRG107"},
		"other language":    {[]lookup.Spec{send}, Platform{Language: "cobol", Scheduler: true}, "eTRG102"},
		"two for one queue": {[]lookup.Spec{send, {Name: "b", Entries: send.Entries}}, on, "eTRG108"},
		"no such secret":    {[]lookup.Spec{{Name: "h", Entries: []lookup.Binding{bind("webhook", "provider", "github", "secret", "S")}}}, Platform{Language: "go", Scheduler: true, Variables: map[string]bool{"T": true}}, "eTRG110"},
		"no such queue":     {[]lookup.Spec{to(bind("queue", "name", "mail"))}, on, "eTRG109"},
		"no such function":  {[]lookup.Spec{to(bind("function", "name", "mail"))}, on, "eTRG109"},
		"a websocket":       {[]lookup.Spec{chat, to(bind("function", "name", "chat"))}, on, "eTRG109"},
		"with middlewares":  {[]lookup.Spec{{Name: "m", Middlewares: []string{"log"}}, to(bind("function", "name", "m"))}, on, "eTRG109"},
		"an http trigger":   {[]lookup.Spec{to(bind("http"))}, on, "eTRG109"},
	} {
		if got := codes(CheckProject(c.specs, c.on)); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

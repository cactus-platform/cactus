package main

import (
	"context"
	"fmt"
	"net/url"
	"text/tabwriter"

	"github.com/cactus-platform/cactus/cli/client"
)

func (a *app) settingsCmd(ctx context.Context, cl *client.Client, args []string) error {
	var project string
	var most bool
	at := func(key string) string {
		q := url.Values{}
		if project != "" {
			q.Set("project", project)
		}
		if most {
			q.Set("max", "true")
		}
		path := "/settings"
		if key != "" {
			path += "/" + url.PathEscape(key)
		}
		if len(q) > 0 {
			path += "?" + q.Encode()
		}
		return path
	}
	// what tells the outcome of a change: the value that applies now, and why.
	what := func(key string, list []client.Setting) {
		for _, s := range list {
			if s.Key != key {
				continue
			}
			if most {
				if s.Maximum == "" {
					fmt.Fprintf(a.out, "projects may set %s to anything it can be\n", key)
				} else {
					fmt.Fprintf(a.out, "projects may set %s to %s at most\n", key, s.Maximum)
				}
				return
			}
			fmt.Fprintf(a.out, "%s is %s (%s)\n", key, s.Value, s.From)
		}
	}
	change := func(method string) func([]string) error {
		return func(pos []string) error {
			var in any
			if method == "PUT" {
				in = map[string]string{"value": pos[1]}
			}
			var list []client.Setting
			if err := cl.Do(ctx, method, at(pos[0]), in, &list); err != nil {
				return err
			}
			what(pos[0], list)
			return nil
		}
	}
	return a.dispatch("settings", args, map[string]command{
		"list": {"", func([]string) error {
			var list []client.Setting
			if err := cl.Do(ctx, "GET", at(""), nil, &list); err != nil {
				return err
			}
			w := tabwriter.NewWriter(a.out, 0, 4, 2, ' ', 0)
			for _, s := range list {
				from := s.From
				if s.Maximum != "" {
					from += ", at most " + s.Maximum + " in cactus.yaml"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", s.Key, s.Value, from, s.About)
			}
			return w.Flush()
		}},
		"set":   {"<key> <value>", change("PUT")},
		"reset": {"<key>", change("DELETE")},
	}, func(sub string, fs flagSet) {
		fs.StringVar(&project, "project", "", "name or id of a project (default: the whole platform)")
		if sub != "list" {
			fs.BoolVar(&most, "max", false, "the most that projects may ask for in cactus.yaml")
		}
	})
}

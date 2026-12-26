package main

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/cactus-platform/cactus/cli/client"
)

// printXray writes a debug call for people to read, and the calls it made below it.
func printXray(w io.Writer, x *client.Xray, indent string) {
	took := func(us int64) string { return (time.Duration(us) * time.Microsecond).String() }
	say := func(format string, args ...any) { fmt.Fprintf(w, indent+format+"\n", args...) }
	say("%s in %s: status %d, %s", x.Function, x.Environment, x.Status, took(x.Total))
	start := x.Start
	if x.Why != "" {
		start += " (" + x.Why + ")"
	}
	if start != "" {
		say("  start    %s", start)
	}
	if x.Failed != "" {
		say("  refused  at %s: %s", x.Failed, x.ErrorCode)
	} else if x.ErrorCode != "" {
		say("  error    %s", x.ErrorCode)
	}
	if x.Decision != "" {
		say("  access   %s", x.Decision)
	}
	if x.Exit != "" {
		say("  instance %s", x.Exit)
	}
	for _, s := range x.Steps {
		name := s.Stage
		if s.Part {
			name = "  " + name
		}
		say("  %-14s %10s  at %s", name, took(s.Took), took(s.At))
	}
	for _, text := range []string{x.Error, x.Stack} {
		for l := range strings.Lines(text) {
			say("  | %s", strings.TrimRight(l, "\n"))
		}
	}
	for _, l := range x.Logs {
		say("  > %s", l.Message)
	}
	for _, c := range x.Calls {
		printXray(w, c, indent+"    ")
	}
}

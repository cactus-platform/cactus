package settings

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestKeysAreConsistent(t *testing.T) {
	seen := map[string]bool{}
	for _, k := range Keys {
		if seen[k.Name] || k.About == "" || k.Default < k.Min || k.Default > k.Max {
			t.Errorf("%s: repeated, without a description, or a default out of its range", k.Name)
		}
		seen[k.Name] = true
		for _, v := range []int64{k.Min, k.Default, k.Max} {
			if got, err := k.Parse(k.Format(v)); err != nil || got != v {
				t.Errorf("%s: %d is written %q and read as %d (%v)", k.Name, v, k.Format(v), got, err)
			}
		}
	}
}

func TestParse(t *testing.T) {
	for _, c := range []struct {
		key  Key
		text string
		want int64
	}{
		{CallTimeout, "2m", int64(2 * time.Minute)}, {CallMaxBody, "2MiB", 2 << 20}, {CallMaxBody, "2Mi", 2 << 20},
		{CallMaxBody, "4096", 4096}, {SessionProjectShare, "30%", 30}, {SessionProjectShare, "30", 30}, {StreamMaxOpen, "0", 0},
	} {
		if got, err := c.key.Parse(c.text); err != nil || got != c.want {
			t.Errorf("%s %q: %d %v", c.key.Name, c.text, got, err)
		}
	}
	for _, c := range []struct {
		key  Key
		text string
	}{
		{CallTimeout, "30"}, {CallTimeout, "0s"}, {CallMaxBody, "1TB"}, {CallMaxBody, "11MiB"}, {CallMaxBody, "9999999999999GiB"},
		{StreamMaxOpen, "-1"}, {StreamMaxOpen, "many"}, {SessionProjectShare, "101%"}, {StreamMaxOpen, ""},
	} {
		if v, err := c.key.Parse(c.text); err == nil {
			t.Errorf("%s accepts %q as %d", c.key.Name, c.text, v)
		}
	}
}

func TestLockedKeysNeedAnAdmin(t *testing.T) {
	platform, project := Rows{}, Rows{}
	project.Set(File, "telemetry.calls_keep", "24h")
	if got := Resolve(platform, project).Get(TelemetryCallsKeep); got != 0 {
		t.Fatalf("a project turned it on by itself: %d", got)
	}
	if problems, _ := CheckFile(map[string]string{"telemetry.calls_keep": "24h"}, platform, project); len(problems) != 1 {
		t.Fatalf("the deploy says nothing: %v", problems)
	}
	platform.Set(Maximum, "telemetry.calls_keep", "12h")
	if got := Resolve(platform, project).Duration(TelemetryCallsKeep); got != 12*time.Hour {
		t.Fatalf("%s", got)
	}
	project.Set(File, "telemetry.calls_keep", "1h")
	if problems, _ := CheckFile(map[string]string{"telemetry.calls_keep": "1h"}, platform, project); len(problems) != 0 {
		t.Fatal(problems)
	}
	if got := Resolve(platform, project).Duration(TelemetryCallsKeep); got != time.Hour {
		t.Fatalf("%s", got)
	}
}

func TestLayers(t *testing.T) {
	platform, project := Rows{}, Rows{}
	is := func(want int, from Layer) {
		t.Helper()
		if got := Resolve(platform, project).Int(StreamMaxOpen); got != want {
			t.Errorf("got %d, want %d", got, want)
		}
		for _, e := range Explain(platform, project) {
			if e.Key == StreamMaxOpen.Name && e.From != from {
				t.Errorf("from %s, want %s", e.From, from)
			}
		}
	}
	is(20, Default)
	platform.Set(Platform, "stream.max_open", "30")
	is(30, Platform)
	project.Set(File, "stream.max_open", "40")
	is(40, File)
	platform.Set(Maximum, "stream.max_open", "35") // lowered after the deploy
	is(35, File)
	project.Set(Project, "stream.max_open", "50")
	is(50, Project)
	project.Set(Project, "stream.max_open", "nonsense")
	is(35, File)

	project.Set(Project, "env.refresh", "1s")
	if got := Resolve(platform, project).Duration(EnvRefresh); got != 30*time.Second {
		t.Errorf("a project changed a platform setting: %s", got)
	}
}

func TestCheckFile(t *testing.T) {
	platform, project := Rows{}, Rows{}
	platform.Set(Maximum, "call.timeout", "10m")
	project.Set(Project, "pool.max_idle", "2")
	problems, replaced := CheckFile(map[string]string{
		"call.timeout": "1h", "env.refresh": "1s", "stream.max_opens": "3", "streams.max_open": "3", "session.max_size": "big", "pool.max_idle": "8",
	}, platform, project)
	all := strings.Join(slices.Collect(maps.Values(problems)), "\n")
	for _, want := range []string{"more than the 10m", "whole platform", "unknown setting \"stream.max_opens\"", "did you mean stream.max_open?", "is not a size"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in:\n%s", want, all)
		}
	}
	if len(problems) != 5 || len(replaced) != 1 || !strings.Contains(replaced[0], "replaces 8") {
		t.Errorf("%q %q", problems, replaced)
	}
}

func TestZeroSet(t *testing.T) {
	var s Set
	if s.Duration(CallTimeout) != 30*time.Second || s.Has(CallTimeout) || s.With(CallTimeout, 5).Get(CallTimeout) != 5 || s.Has(CallTimeout) {
		t.Error("the zero Set has the defaults, and With does not change it")
	}
}

func TestGuideListsEveryKey(t *testing.T) {
	guide, err := os.ReadFile("../docs/settings.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range Keys {
		if row := fmt.Sprintf("| `%s` | %s | %s |", k.Name, k.Format(k.Default), k.About); !strings.Contains(string(guide), row) {
			t.Errorf("docs/settings.md needs this row:\n%s", row)
		}
	}
}

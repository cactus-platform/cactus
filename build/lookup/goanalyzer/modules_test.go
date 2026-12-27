package goanalyzer

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"
)

func TestModules(t *testing.T) {
	fsys := fstest.MapFS{}
	for name, text := range map[string]string{
		"go.mod":           "module example.com/shop // the shop\n",
		"a/a.go":           "package a\nimport \"example.com/shop/b\"\nvar _ = b.B\n",
		"a/a_linux.go":     "package a\nimport _ \"example.com/shop/only\"\n",
		"a/a_test.go":      "package a\nimport _ \"example.com/shop/testing\"\n",
		"b/b.go":           "package b\nimport _ \"fmt\"\n",
		"b/sub/s.go":       "package sub\n",
		"only/o.go":        "package only\n",
		"testing/t.go":     "package testing\n",
		"root.go":          "package shop\n",
		"usesroot/u.go":    "package u\nimport _ \"example.com/shop\"\n",
		"embeds/e.go":      "package e\nimport \"embed\"\n//go:embed all\nvar f embed.FS\n",
		"embeds/all/x.go":  "package x\n",
		"vendor/v/v.go":    "package v\n",
		"other/go.mod":     "module other\n",
		"other/o.go":       "package other\n",
		"shopping/like.go": "package shopping\n",
	} {
		fsys[name] = &fstest.MapFile{Data: []byte(text)}
	}
	res, err := Analyzer{}.Analyze(context.Background(), fsys, ".")
	if err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{
		"a/a.go":        "a/a.go a/a_linux.go b/b.go only/o.go",
		"b/b.go":        "b/b.go",
		"usesroot/u.go": "root.go usesroot/u.go",
		"embeds/e.go":   "embeds/all/x.go embeds/e.go",
	} {
		if got, unknown := res.Files(file); strings.Join(got, " ") != want || unknown != "" {
			t.Errorf("%s: %v %q, want %s", file, got, unknown, want)
		}
	}
	for _, data := range []string{"vendor/v/v.go", "other/o.go", "go.mod"} {
		if _, module := res.Modules[data]; module {
			t.Errorf("%s belongs in every image", data)
		}
	}
}

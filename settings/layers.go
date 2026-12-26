package settings

import (
	"fmt"
	"slices"
	"strings"
)

// Layer is where a value comes from. A later one wins over an earlier one.
type Layer string

const (
	Default  Layer = "default"  // the code
	Platform Layer = "platform" // an admin, for every project
	File     Layer = "file"     // cactus.yaml of the project
	Project  Layer = "project"  // an admin, for one project
	// Maximum is no layer: it is the most that cactus.yaml may ask for. A project
	// value may exceed it, because an admin wrote that one.
	Maximum Layer = "max"
)

// Rows are the values of a scope by layer and key, as they are stored.
type Rows map[Layer]map[string]string

// Set stores one value.
func (r Rows) Set(l Layer, key, value string) {
	if r[l] == nil {
		r[l] = map[string]string{}
	}
	r[l][key] = value
}

// Resolve returns what applies to a project: the platform's rows, then its own.
// A stored value that no longer fits its key is skipped: a release that narrows
// a range must not stop the calls of a project.
func Resolve(platform, project Rows) Set {
	out := Set{values: map[string]int64{}}
	for _, k := range Keys {
		if v, _, ok := resolve(k, platform, project); ok {
			out.values[k.Name] = v
		}
	}
	return out
}

func resolve(k Key, platform, project Rows) (int64, Layer, bool) {
	try := func(rows Rows, l Layer) (int64, bool) {
		text, ok := rows[l][k.Name]
		if !ok {
			return 0, false
		}
		v, err := k.Parse(text)
		return v, err == nil
	}
	if !k.Platform {
		if v, ok := try(project, Project); ok {
			return v, Project, true
		}
		if v, ok := try(project, File); ok {
			// The maximum may have been lowered since the deploy.
			if most, ok := k.most(platform); ok && v > most {
				v = most
			}
			return v, File, true
		}
	}
	if v, ok := try(platform, Platform); ok {
		return v, Platform, true
	}
	return k.Default, Default, false
}

// most is the largest value that cactus.yaml may ask for, if there is one.
func (k Key) most(platform Rows) (int64, bool) {
	if v, err := k.Parse(platform[Maximum][k.Name]); err == nil {
		return v, true
	}
	return k.Default, k.Locked
}

// Effective is a key with the value that applies, for people.
type Effective struct {
	Key     string `json:"key"`
	Value   string `json:"value"`
	From    Layer  `json:"from"`
	Default string `json:"default"`
	Maximum string `json:"max,omitempty"`
	About   string `json:"about"`
}

// Explain lists every key with its value and where that comes from. Keys of the
// platform are left out for a project, whose rows are then not nil.
func Explain(platform, project Rows) []Effective {
	var out []Effective
	for _, k := range Keys {
		if k.Platform && project != nil {
			continue
		}
		v, from, _ := resolve(k, platform, project)
		maximum := platform[Maximum][k.Name]
		if most, ok := k.most(platform); ok && k.Locked {
			maximum = k.Format(most)
		}
		out = append(out, Effective{Key: k.Name, Value: k.Format(v), From: from, Default: k.Format(k.Default), Maximum: maximum, About: k.About})
	}
	return out
}

// CheckFile checks the settings of a cactus.yaml against what the platform
// allows. It returns the problem of each key that has one, and what replaces a
// value of the file.
func CheckFile(file map[string]string, platform, project Rows) (problems map[string]string, replaced []string) {
	problems = map[string]string{}
	names := make([]string, 0, len(file))
	for name := range file {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		k, ok := Find(name)
		switch {
		case !ok:
			problems[name] = fmt.Sprintf("unknown setting %q%s", name, similar(name))
			continue
		case k.Platform:
			problems[name] = name + " is about the whole platform: only an admin can set it"
			continue
		}
		v, err := k.Parse(file[name])
		if err != nil {
			problems[name] = err.Error()
			continue
		}
		if most, ok := k.most(platform); ok && v > most {
			problems[name] = fmt.Sprintf("%s: %s is more than the %s an admin allows", name, file[name], k.Format(most))
			continue
		}
		if own, ok := project[Project][name]; ok {
			replaced = append(replaced, fmt.Sprintf("%s: an admin set %s for this project, which replaces %s", name, own, file[name]))
		}
	}
	return problems, replaced
}

func similar(name string) string {
	_, last, _ := strings.Cut(name, ".")
	for _, k := range Keys {
		if last != "" && strings.HasSuffix(k.Name, "."+last) || strings.EqualFold(k.Name, name) {
			return fmt.Sprintf(" (did you mean %s?)", k.Name)
		}
	}
	return ""
}

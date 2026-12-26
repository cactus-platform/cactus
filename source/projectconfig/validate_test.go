package projectconfig

import "testing"

func TestReservedAndUnroutableEnvironmentNames(t *testing.T) {
	for _, name := range []string{"preview", "a/b", "my env"} {
		c, err := Parse([]byte("version: 1\nenvironments:\n  \"" + name + "\": {}\n"))
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, d := range c.Validate("cactus.yaml") {
			found = found || d.Code == "CFG111"
		}
		if !found {
			t.Errorf("%q must be refused", name)
		}
	}
	c, _ := Parse([]byte("version: 1\nenvironments:\n  prod: {}\n  staging: {}\n"))
	for _, d := range c.Validate("cactus.yaml") {
		if d.Code == "CFG111" {
			t.Fatal("ordinary names are fine")
		}
	}
}

func TestStagesAreDeclaredEnvironments(t *testing.T) {
	for stages, want := range map[string]string{"[dev, prod]": "", "[]": "", "[dev, qa]": "CFG112", "[dev, prod, dev]": "CFG113"} {
		c, err := Parse([]byte("version: 1\nenvironments: { dev: {}, prod: {} }\nstages: " + stages + "\n"))
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, d := range c.Validate("cactus.yaml") {
			got += d.Code
		}
		if got != want {
			t.Errorf("%s: %q, want %q", stages, got, want)
		}
	}
}

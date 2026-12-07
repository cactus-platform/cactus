package collection

import "testing"

func TestBaseImageFollowsTheRegistry(t *testing.T) {
	if got := baseImage(defaultRegistryEndpoint)("python3.12", "3.12"); got != "localhost:5001/cmaestro-python:3.12" {
		t.Fatalf("the local default must not change: %s", got)
	}
	if got := baseImage("localhost:30500")("python3.12", "3.12"); got != "localhost:30500/cmaestro-python:3.12" {
		t.Fatalf("%s", got)
	}
}

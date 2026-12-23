package pyanalyzer

import (
	"os/exec"
	"testing"

	"github.com/cactus-platform/cactus/build/lookup/conformance"
)

func TestConformance(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	conformance.Run(t, Analyzer{})
}

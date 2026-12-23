package goanalyzer

import (
	"testing"

	"github.com/cactus-platform/cactus/build/lookup/conformance"
)

func TestConformance(t *testing.T) { conformance.Run(t, Analyzer{}) }

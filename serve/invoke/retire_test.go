package invoke

import (
	"testing"

	"github.com/cactus-platform/cactus/id/crn"
)

type projectRetireRecorder struct {
	Runner
	match func(string) bool
}

func (r *projectRetireRecorder) RetireMatching(match func(string) bool) { r.match = match }

func TestRetireProjectMatchesOnlyThatProject(t *testing.T) {
	gone := crn.New(crn.ServiceProject, "", crn.UUID{}, crn.TypeProject)
	kept := crn.New(crn.ServiceProject, "", crn.UUID{}, crn.TypeProject)
	rec := &projectRetireRecorder{}
	i := &Invoker{Runner: rec, fps: map[string]fpState{gone.ID.String() + "/prod": {}, kept.ID.String() + "/prod": {}}}

	i.RetireProject(gone)

	if !rec.match("v1@"+gone.ID.String()+"/prod#abc") || rec.match("v1@"+kept.ID.String()+"/prod") {
		t.Fatal("wrong instances matched")
	}
	if _, ok := i.fps[kept.ID.String()+"/prod"]; !ok || len(i.fps) != 1 {
		t.Fatalf("fingerprints = %v", i.fps)
	}
}

package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/insight/telemetry"
)

func TestPoolMeasuresACall(t *testing.T) {
	p := &Pool{Provider: ProcessProvider{}}
	defer p.Close()
	s := spec(t, "C.echo", nil)
	call := func() telemetry.Observation {
		var o telemetry.Observation
		o.Begin()
		ev := event("1", `{"x":1}`, false)
		ev.Seen = &o
		if _, _, err := p.Invoke(context.Background(), "k", s, ev); err != nil {
			t.Fatal(err)
		}
		o.End()
		return o
	}
	cold, warm := call(), call()
	ready, instance := cold.Steps[telemetry.StageReady], cold.Steps[telemetry.StageInstance]
	if cold.Why != WhyFirst || ready.Took <= 0 || instance.Took < ready.Took || cold.Steps[telemetry.StageHandler].Took <= 0 {
		t.Errorf("cold: %q %+v", cold.Why, cold.Steps)
	}
	if warm.Why != "" || warm.Age <= 0 || warm.Steps[telemetry.StageReady].Took != 0 {
		t.Errorf("warm: %+v", warm)
	}
}

func TestExitReason(t *testing.T) {
	s := spec(t, "die", nil)
	os.WriteFile(filepath.Join(s.Dir, "mod.py"), []byte("import os\ndef die(**kw): os._exit(3)\n"), 0o600)
	inst, err := ProcessProvider{}.Launch(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	var o telemetry.Observation
	o.Begin()
	ev := event("1", `{}`, false)
	ev.Seen = &o
	start := time.Now()
	if _, err := inst.Invoke(context.Background(), ev); err == nil || o.Exit != "exit status 3" || !inst.Dead() {
		t.Errorf("%v %q after %s", err, o.Exit, time.Since(start))
	}
}

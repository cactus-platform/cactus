package trigger

import (
	"strings"
	"testing"

	"github.com/cactus-platform/cactus/build/lookup"
)

func TestCheck(t *testing.T) {
	bind := func(kind string, params ...string) lookup.Binding {
		b := lookup.Binding{Kind: kind, Params: map[string]string{}}
		for i := 0; i < len(params); i += 2 {
			b.Params[params[i]] = params[i+1]
		}
		return b
	}
	for name, tc := range map[string]struct {
		spec lookup.Spec
		want string // codes
	}{
		"http":         {lookup.Spec{Entries: []lookup.Binding{bind("http", "method", "GET", "path", "/", "request", "raw")}}, ""},
		"websocket":    {lookup.Spec{Entries: []lookup.Binding{bind("websocket", "path", "/")}}, ""},
		"kafka":        {lookup.Spec{Entries: []lookup.Binding{bind("kafka", "topic", "a")}}, CodeUnsupported},
		"next to http": {lookup.Spec{Entries: []lookup.Binding{bind("http"), bind("grpc", "method", "a")}}, CodeUnsupported},
		"unknown":      {lookup.Spec{Entries: []lookup.Binding{bind("carrier-pigeon")}}, CodeUnknown},
		"parameter":    {lookup.Spec{Entries: []lookup.Binding{bind("http", "verb", "GET")}}, CodeParams},
		"on_error":     {lookup.Spec{OnError: []lookup.Binding{bind("queue", "name", "alerts")}}, CodeNoEffect},
	} {
		tc.spec.Name, tc.spec.File, tc.spec.Line = "fn", "app.py", 7
		var codes []string
		for _, d := range Check(tc.spec) {
			codes = append(codes, d.Code)
			if d.Line != 7 || d.File != "app.py" || !strings.HasPrefix(d.Message, "fn: ") || d.Severity != lookup.SeverityError {
				t.Errorf("%s: %+v", name, d)
			}
		}
		if got := strings.Join(codes, ","); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

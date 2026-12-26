package otlp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/insight/telemetry"
)

func TestExport(t *testing.T) {
	var got struct {
		Resources []struct {
			Scopes []struct {
				Spans []map[string]any `json:"spans"`
			} `json:"scopeSpans"`
		} `json:"resourceSpans"`
	}
	answer := http.StatusOK
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/traces" || r.Header.Get("Authorization") != "Basic x=" {
			t.Errorf("%s %v", r.URL.Path, r.Header)
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(answer)
	}))
	defer s.Close()
	header, err := Headers("Authorization=Basic x=")
	if err != nil {
		t.Fatal(err)
	}
	e := &Exporter{URL: s.URL, Header: header}
	id := "0193f0c2-0000-7000-8000-00000000000a"
	spans := []telemetry.Span{
		{Trace: telemetry.TraceOf(id), ID: telemetry.SpanOf(id), Invocation: id, Function: "a", Name: "a", Time: time.Unix(1, 0), Took: 5, Error: "timeout"},
		{Trace: telemetry.TraceOf(id), ID: "1", Parent: telemetry.SpanOf(id), Invocation: id, Function: "a", Name: "handler", Time: time.Unix(1, 0), Took: 5},
		{Function: "b"},
	}
	if err := e.Export(context.Background(), spans); err != nil {
		t.Fatal(err)
	}
	if len(got.Resources) != 2 || len(got.Resources[0].Scopes[0].Spans) != 2 {
		t.Fatalf("%+v", got)
	}
	root := got.Resources[0].Scopes[0].Spans[0]
	if root["kind"] != 2.0 || root["startTimeUnixNano"] != "1000000000" || root["endTimeUnixNano"] != "1000005000" || root["status"].(map[string]any)["code"] != 2.0 {
		t.Errorf("%+v", root)
	}
	answer = http.StatusBadGateway
	if e.Export(context.Background(), spans) == nil {
		t.Error("a refused export must be an error")
	}
}

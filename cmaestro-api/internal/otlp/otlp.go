// Package otlp sends traces to any tool that speaks OpenTelemetry's protocol,
// as JSON over HTTP.
package otlp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/cactus-platform/cactus/insight/telemetry"
)

// Exporter sends spans to <URL>/v1/traces.
type Exporter struct {
	URL    string
	Header map[string]string
	Client *http.Client
}

// Headers reads "name=value,name=value".
func Headers(s string) (map[string]string, error) {
	out := map[string]string{}
	for one := range strings.SplitSeq(s, ",") {
		if one = strings.TrimSpace(one); one == "" {
			continue
		}
		name, value, ok := strings.Cut(one, "=")
		if !ok || name == "" {
			return nil, errors.New("otlp: headers are written name=value,name=value")
		}
		out[strings.TrimSpace(name)] = strings.TrimSpace(value)
	}
	return out, nil
}

type attribute struct {
	Key   string `json:"key"`
	Value struct {
		String string `json:"stringValue"`
	} `json:"value"`
}

func attributes(pairs ...string) (out []attribute) {
	for i := 0; i < len(pairs); i += 2 {
		a := attribute{Key: pairs[i]}
		a.Value.String = pairs[i+1]
		out = append(out, a)
	}
	return out
}

type status struct {
	Code    int    `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

type span struct {
	Trace      string      `json:"traceId"`
	ID         string      `json:"spanId"`
	Parent     string      `json:"parentSpanId,omitempty"`
	Name       string      `json:"name"`
	Kind       int         `json:"kind"`
	Start      string      `json:"startTimeUnixNano"`
	End        string      `json:"endTimeUnixNano"`
	Attributes []attribute `json:"attributes,omitempty"`
	Status     status      `json:"status"`
}

type scope struct {
	Scope struct {
		Name string `json:"name"`
	} `json:"scope"`
	Spans []span `json:"spans"`
}

type resource struct {
	Resource struct {
		Attributes []attribute `json:"attributes"`
	} `json:"resource"`
	Scopes []scope `json:"scopeSpans"`
}

const (
	kindInternal = 1
	kindServer   = 2
	codeError    = 2
)

func body(spans []telemetry.Span) map[string]any {
	type service struct{ project, environment, function string }
	at := map[service]int{}
	var out []resource
	for _, s := range spans {
		k := service{s.Project, s.Environment, s.Function}
		i, ok := at[k]
		if !ok {
			i = len(out)
			at[k] = i
			name := s.Function
			if name == "" {
				name = "cactus"
			}
			var r resource
			r.Resource.Attributes = attributes("service.name", name, "service.namespace", s.Project, "deployment.environment.name", s.Environment)
			r.Scopes = make([]scope, 1)
			r.Scopes[0].Scope.Name = "cactus"
			out = append(out, r)
		}
		one := span{Trace: s.Trace, ID: s.ID, Parent: s.Parent, Name: s.Name, Kind: kindInternal,
			Start: strconv.FormatInt(s.Time.UnixNano(), 10), End: strconv.FormatInt(s.Time.Add(time.Duration(s.Took)*time.Microsecond).UnixNano(), 10),
			Attributes: attributes("cactus.invocation", s.Invocation)}
		if s.ID == telemetry.SpanOf(s.Invocation) {
			one.Kind = kindServer
		}
		if s.Error != "" {
			one.Status = status{codeError, s.Error}
		}
		out[i].Scopes[0].Spans = append(out[i].Scopes[0].Spans, one)
	}
	return map[string]any{"resourceSpans": out}
}

// Export sends spans.
func (e *Exporter) Export(ctx context.Context, spans []telemetry.Span) error {
	b, err := json.Marshal(body(spans))
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(e.URL, "/")+"/v1/traces", bytes.NewReader(b))
	if err != nil {
		return errors.New("otlp: the address is not valid")
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range e.Header {
		req.Header.Set(k, v)
	}
	client := e.Client
	if client == nil {
		client = http.DefaultClient
	}
	res, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) { // the address may hold a password
			err = ue.Err
		}
		return fmt.Errorf("otlp: %w", err)
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("otlp: the collector answered %d", res.StatusCode)
	}
	return nil
}

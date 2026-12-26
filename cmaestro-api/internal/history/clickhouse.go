// Package history keeps calls, traces and logs in ClickHouse, and reads them.
//
// It speaks ClickHouse's HTTP interface: rows go in and come out as one JSON
// object per line. Values only reach a query as parameters.
package history

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ClickHouse is one database of a server.
type ClickHouse struct {
	URL      string // http://host:8123
	Database string // "cactus" when empty
	// Writer may insert and change tables, Reader may only read. With an empty
	// Reader the Writer does both.
	Writer, Reader User
	Client         *http.Client
}

// User is an account of ClickHouse.
type User struct{ Name, Password string }

func (c *ClickHouse) database() string {
	if c.Database == "" {
		return "cactus"
	}
	return c.Database
}

type params map[string]string

func (c *ClickHouse) do(ctx context.Context, u User, query string, p params, settings params, body io.Reader) (io.ReadCloser, error) {
	q := url.Values{"query": {query}}
	for k, v := range p {
		q.Set("param_"+k, escape(v))
	}
	for k, v := range settings {
		q.Set(k, v)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.URL, "/")+"/?"+q.Encode(), body)
	if err != nil {
		return nil, errors.New("history: the address of ClickHouse is not valid")
	}
	if u.Name != "" {
		req.Header.Set("X-ClickHouse-User", u.Name)
		req.Header.Set("X-ClickHouse-Key", u.Password)
	}
	client := c.Client
	if client == nil {
		client = http.DefaultClient
	}
	res, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) { // its text holds the whole query
			err = ue.Err
		}
		return nil, fmt.Errorf("history: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		defer res.Body.Close()
		text, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return nil, fmt.Errorf("history: ClickHouse answered %d: %s", res.StatusCode, bytes.TrimSpace(text))
	}
	return res.Body, nil
}

// escape writes a parameter the way ClickHouse reads it.
func escape(s string) string {
	return strings.NewReplacer("\\", "\\\\", "\t", "\\t", "\n", "\\n", "\r", "\\r").Replace(s)
}

func (c *ClickHouse) exec(ctx context.Context, query string, settings params) error {
	body, err := c.do(ctx, c.Writer, query, nil, settings, nil)
	if err != nil {
		return err
	}
	defer body.Close()
	_, err = io.Copy(io.Discard, body)
	return err
}

func insert[T any](ctx context.Context, c *ClickHouse, table string, rows []T) error {
	if len(rows) == 0 {
		return nil
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	for _, r := range rows {
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	body, err := c.do(ctx, c.Writer, "INSERT INTO "+c.database()+"."+table+" FORMAT JSONEachRow", nil, params{"date_time_input_format": "best_effort"}, &b)
	if err != nil {
		return err
	}
	return body.Close()
}

// Limits of one read, so that a wide question cannot starve the writes.
var readLimits = params{
	"max_execution_time": "15", "max_memory_usage": "1000000000",
	"output_format_json_quote_64bit_integers": "0", "date_time_output_format": "iso",
}

func query[T any](ctx context.Context, c *ClickHouse, q string, p params) ([]T, error) {
	u := c.Reader
	if u.Name == "" {
		u = c.Writer
	}
	body, err := c.do(ctx, u, q+" FORMAT JSONEachRow", p, readLimits, nil)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	out := []T{}
	dec := json.NewDecoder(bufio.NewReader(body))
	for {
		var row T
		if err := dec.Decode(&row); err == io.EOF {
			return out, nil
		} else if err != nil {
			return nil, fmt.Errorf("history: reading the answer: %w", err)
		}
		out = append(out, row)
	}
}

// tables are created in order. Every row carries the time it expires, because
// projects choose how long theirs are kept.
var tables = []string{
	`CREATE TABLE IF NOT EXISTS %[1]s.calls (
		invocation UUID, trace String, parent String, connection String,
		time DateTime64(6, 'UTC'), project UUID, environment LowCardinality(String), function LowCardinality(String),
		version String, release String, method LowCardinality(String), route LowCardinality(String), caller LowCardinality(String),
		start LowCardinality(String), why LowCardinality(String), container String, failed LowCardinality(String),
		status UInt16, error_code LowCardinality(String), exit String,
		total_us Int64, instance_us Int64, handler_us Int64, first_byte_us Int64, bytes_in Int64, bytes_out Int64, cpu_us Int64, memory Int64,
		expires DateTime('UTC'),
		INDEX by_invocation invocation TYPE bloom_filter GRANULARITY 4,
		INDEX by_trace trace TYPE bloom_filter GRANULARITY 4
	) ENGINE = MergeTree PARTITION BY toDate(time) ORDER BY (project, environment, function, time) TTL expires DELETE`,
	`CREATE TABLE IF NOT EXISTS %[1]s.spans (
		trace String, span String, parent String, invocation UUID, project UUID, environment LowCardinality(String), function LowCardinality(String),
		name LowCardinality(String), time DateTime64(6, 'UTC'), took_us Int64, error LowCardinality(String), expires DateTime('UTC')
	) ENGINE = MergeTree PARTITION BY toDate(time) ORDER BY (trace, time) TTL expires DELETE`,
	`CREATE TABLE IF NOT EXISTS %[1]s.logs (
		seq UInt64, time DateTime64(6, 'UTC'), project UUID, environment LowCardinality(String), function LowCardinality(String), version String,
		invocation String, level LowCardinality(String), message String, expires DateTime('UTC'),
		INDEX by_invocation invocation TYPE bloom_filter GRANULARITY 4
	) ENGINE = MergeTree PARTITION BY toDate(time) ORDER BY (project, environment, function, time, seq) TTL expires DELETE`,
	`CREATE TABLE IF NOT EXISTS %[1]s.usage (
		time DateTime64(3, 'UTC'), project UUID, environment LowCardinality(String), function LowCardinality(String), instance String,
		cpu_percent Float64, memory Int64, expires DateTime('UTC')
	) ENGINE = MergeTree PARTITION BY toDate(time) ORDER BY (project, environment, function, time) TTL expires DELETE`,
	`CREATE TABLE IF NOT EXISTS %[1]s.minutes (
		minute DateTime('UTC'), project UUID, environment LowCardinality(String), function LowCardinality(String),
		calls SimpleAggregateFunction(sum, UInt64), errors SimpleAggregateFunction(sum, UInt64), refused SimpleAggregateFunction(sum, UInt64),
		cold SimpleAggregateFunction(sum, UInt64), cached SimpleAggregateFunction(sum, UInt64),
		took AggregateFunction(quantilesTDigest(0.5, 0.95, 0.99), Int64)
	) ENGINE = AggregatingMergeTree PARTITION BY toYYYYMM(minute) ORDER BY (project, environment, function, minute) TTL minute + INTERVAL 90 DAY DELETE`,
	`CREATE MATERIALIZED VIEW IF NOT EXISTS %[1]s.minutes_from_calls TO %[1]s.minutes AS SELECT
		toStartOfMinute(time) AS minute, project, environment, function,
		toUInt64(count()) AS calls, countIf(status >= 500) AS errors, countIf(failed != '') AS refused, countIf(start = 'cold') AS cold, countIf(start = 'cache') AS cached,
		quantilesTDigestState(0.5, 0.95, 0.99)(total_us) AS took
	FROM %[1]s.calls GROUP BY minute, project, environment, function`,
}

// Create makes the database and its tables where they are missing.
func (c *ClickHouse) Create(ctx context.Context) error {
	if err := c.exec(ctx, "CREATE DATABASE IF NOT EXISTS "+c.database(), nil); err != nil {
		return err
	}
	for _, t := range tables {
		if err := c.exec(ctx, fmt.Sprintf(t, c.database()), nil); err != nil {
			return err
		}
	}
	return nil
}

// CreateSoon calls Create until it works. Calls must not wait for ClickHouse, nor
// the start of the API.
func (c *ClickHouse) CreateSoon(ctx context.Context, failed func(error)) {
	for wait := time.Second; ; wait = min(2*wait, time.Minute) {
		one, cancel := context.WithTimeout(ctx, 20*time.Second)
		err := c.Create(one)
		cancel()
		if err == nil || ctx.Err() != nil {
			return
		}
		failed(err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// Ping checks that the history can be read.
func (c *ClickHouse) Ping(ctx context.Context) error {
	_, err := query[struct{}](ctx, c, "SELECT 1 AS one FROM "+c.database()+".calls LIMIT 1", nil)
	return err
}

// Forget deletes everything about a project.
func (c *ClickHouse) Forget(ctx context.Context, project string) error {
	for _, t := range []string{"calls", "spans", "logs", "usage", "minutes"} {
		body, err := c.do(ctx, c.Writer, "DELETE FROM "+c.database()+"."+t+" WHERE project = {project:UUID}", params{"project": project}, nil, nil)
		if err != nil {
			return err
		}
		_ = body.Close()
	}
	return nil
}

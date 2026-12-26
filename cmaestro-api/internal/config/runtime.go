package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type RuntimeConfig struct {
	Artifact ArtifactRuntimeConfig
	SQL      SQLRuntimeConfig
	KeyVal   KeyValRuntimeConfig
	Store    StoreRuntimeConfig
	Insight  InsightRuntimeConfig
}

// InsightRuntimeConfig is where telemetry goes. Every part is optional, and being
// here does not turn anything on: that is what the telemetry settings are for.
type InsightRuntimeConfig struct {
	// ClickHouse keeps the history of calls, traces, logs and usage.
	ClickHouse     string // http(s)://host:8123
	Database       string
	Writer, Reader InsightUser
	// OTLP receives traces: the address of a collector, without /v1/traces.
	OTLP        string
	OTLPHeaders string // name=value,name=value
	// Metrics is the address on which Prometheus reads metrics, such as :9090. It
	// has no authentication, so it is not the port of the API.
	Metrics string
}

// InsightUser is an account of ClickHouse.
type InsightUser struct{ Name, Password string }

func insight() (InsightRuntimeConfig, error) {
	env := func(name string) string { return strings.TrimSpace(os.Getenv(name)) }
	c := InsightRuntimeConfig{
		ClickHouse: env("CMAESTRO_CLICKHOUSE_URL"), Database: env("CMAESTRO_CLICKHOUSE_DATABASE"),
		Writer: InsightUser{env("CMAESTRO_CLICKHOUSE_USER"), os.Getenv("CMAESTRO_CLICKHOUSE_PASSWORD")},
		Reader: InsightUser{env("CMAESTRO_CLICKHOUSE_READER"), os.Getenv("CMAESTRO_CLICKHOUSE_READER_PASSWORD")},
		OTLP:   env("CMAESTRO_OTLP_ENDPOINT"), OTLPHeaders: env("CMAESTRO_OTLP_HEADERS"), Metrics: env("CMAESTRO_METRICS_ADDR"),
	}
	for name, v := range map[string]string{"CMAESTRO_CLICKHOUSE_URL": c.ClickHouse, "CMAESTRO_OTLP_ENDPOINT": c.OTLP} {
		if v == "" {
			continue
		}
		if u, err := url.Parse(v); err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
			return c, fmt.Errorf("%s must be an address such as http://host:port", name)
		}
	}
	if c.Database != "" && !databaseNames.MatchString(c.Database) {
		return c, fmt.Errorf("CMAESTRO_CLICKHOUSE_DATABASE %q may only have letters, digits and _", c.Database)
	}
	return c, nil
}

// databaseNames are those that need no quotes: the name is part of the queries.
var databaseNames = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// StoreRuntimeConfig is the Redis of cached replies, sessions and settings. It is
// optional: without it nothing is cached, settings are read from the database,
// and WebSocket functions that are not stateful cannot be called.
type StoreRuntimeConfig struct {
	Endpoint string
	Password string
	Timeout  time.Duration
}

type ArtifactRuntimeConfig struct {
	Endpoint   string
	AccessKey  string
	SecretKey  string
	BucketName string
	RootPrefix string
}

type SQLRuntimeConfig struct {
	Endpoint string
	Username string
	Password string
	Database string
	Port     int
}

type KeyValRuntimeConfig struct {
	Endpoint string
	Username string
	Password string
}

// ResolveRuntime turns environment-variable names from Config into actual values.
func (c *StaticConfig) ResolveRuntime() (*RuntimeConfig, error) {
	if c == nil {
		return nil, errors.New("config is nil")
	}

	artifactComponent := c.Components.Artifact
	sqlComponent := c.Components.SQL
	keyvalComponent := c.Components.KeyVal

	// Artifact Database Env Configuration
	artifactEndpoint, err := requiredEnv(artifactComponent.EndpointEnvironmentVariable)
	if err != nil {
		return nil, err
	}

	artifactAccessKey, err := requiredEnv(artifactComponent.AccessKeyEnvironmentVariable)
	if err != nil {
		return nil, err
	}

	artifactSecretKey, err := requiredEnv(artifactComponent.SecretKeyEnvironmentVariable)
	if err != nil {
		return nil, err
	}

	// SQL Database Env Configuration
	sqlEndpoint, err := requiredEnv(sqlComponent.EndpointEnvironmentVariable)
	if err != nil {
		return nil, err
	}

	sqlUsername, err := requiredEnv(sqlComponent.UsernameEnvironmentVariable)
	if err != nil {
		return nil, err
	}

	sqlPassword, err := requiredEnv(sqlComponent.PasswordEnvironmentVariable)
	if err != nil {
		return nil, err
	}

	sqlPort, err := requiredEnv(sqlComponent.PortEnvironmentVariable)
	if err != nil {
		return nil, err
	}
	sqlPortInt, err := strconv.Atoi(sqlPort)
	if err != nil {
		return nil, err
	}

	// KeyVal Database Env Configuration
	keyValEndpoint, err := requiredEnv(keyvalComponent.EndpointEnvironemtnVariable)
	if err != nil {
		return nil, err
	}

	keyValUsername, err := requiredEnv(keyvalComponent.UserNameEnvironmentVariable)
	if err != nil {
		return nil, err
	}

	keyValPassword, err := requiredEnv(keyvalComponent.PasswordEnvironmentVariable)
	if err != nil {
		return nil, err
	}

	store := StoreRuntimeConfig{Endpoint: strings.TrimSpace(os.Getenv("CMAESTRO_STORE_ENDPOINT")), Password: os.Getenv("CMAESTRO_STORE_PASSWORD")}
	if v := os.Getenv("CMAESTRO_STORE_TIMEOUT"); v != "" {
		if store.Timeout, err = time.ParseDuration(v); err != nil || store.Timeout <= 0 {
			return nil, fmt.Errorf("CMAESTRO_STORE_TIMEOUT %q is not a positive duration such as 250ms", v)
		}
	}

	telemetry, err := insight()
	if err != nil {
		return nil, err
	}

	return &RuntimeConfig{
		Store:   store,
		Insight: telemetry,
		Artifact: ArtifactRuntimeConfig{
			Endpoint:   artifactEndpoint,
			AccessKey:  artifactAccessKey,
			SecretKey:  artifactSecretKey,
			BucketName: artifactComponent.BucketName,
			RootPrefix: artifactComponent.RootPrefix,
		},
		SQL: SQLRuntimeConfig{
			Endpoint: sqlEndpoint,
			Username: sqlUsername,
			Password: sqlPassword,
			Database: databaseName(sqlComponent.DatabaseName),
			Port:     sqlPortInt,
		},
		KeyVal: KeyValRuntimeConfig{
			Endpoint: keyValEndpoint,
			Username: keyValUsername,
			Password: keyValPassword,
		},
	}, nil
}

func requiredEnv(name string) (string, error) {
	name = strings.TrimSpace(name)

	if name == "" {
		return "", errors.New("environment variable name is empty")
	}

	value, exists := os.LookupEnv(name)
	if !exists || strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("required environment variable %q is not set", name)
	}

	return value, nil
}

// databaseName lets a deployment name its database (CMAESTRO_SQL_DATABASE); the
// default is the one the local stack uses.
func databaseName(fallback string) string {
	if v := strings.TrimSpace(os.Getenv("CMAESTRO_SQL_DATABASE")); v != "" {
		return v
	}
	return fallback
}

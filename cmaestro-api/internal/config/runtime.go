package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type RuntimeConfig struct {
	Artifact ArtifactRuntimeConfig
	SQL      SQLRuntimeConfig
	KeyVal   KeyValRuntimeConfig
	Store    StoreRuntimeConfig
}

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

	return &RuntimeConfig{
		Store: store,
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

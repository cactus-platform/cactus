package config

import "testing"

func setRequired(t *testing.T) {
	for k, v := range map[string]string{
		"CMAESTRO_ARTIFACT_ENDPOINT": "http://s3", "CMAESTRO_ARTIFACT_ACCESS_KEY": "a", "CMAESTRO_ARTIFACT_SECRET_KEY": "s",
		"CMAESTRO_SQL_ENDPOINT": "db", "CMAESTRO_SQL_USER": "u", "CMAESTRO_SQL_PASSWD": "p", "CMAESTRO_SQL_PORT": "5432",
		"CMAESTRO_KEYVAL_ENDPOINT": "redis:6379", "CMAESTRO_KEYVAL_USERNAME": "default", "CMAESTRO_KEYVAL_PASSWORD": "x",
	} {
		t.Setenv(k, v)
	}
}

func TestDatabaseNameDefaultsAndCanBeOverridden(t *testing.T) {
	setRequired(t)
	rc, err := Load().ResolveRuntime()
	if err != nil || rc.SQL.Database != "platform.cmaestro" {
		t.Fatalf("%+v %v", rc, err)
	}
	t.Setenv("CMAESTRO_SQL_DATABASE", " cmaestro ")
	if rc, err = Load().ResolveRuntime(); err != nil || rc.SQL.Database != "cmaestro" {
		t.Fatalf("%+v %v", rc, err)
	}
}

func TestStoreIsOptional(t *testing.T) {
	setRequired(t)
	rc, err := Load().ResolveRuntime()
	if err != nil || rc.Store.Endpoint != "" {
		t.Fatalf("%+v %v", rc, err)
	}
	t.Setenv("CMAESTRO_STORE_ENDPOINT", "store:6379")
	t.Setenv("CMAESTRO_STORE_TIMEOUT", "100ms")
	if rc, err = Load().ResolveRuntime(); err != nil || rc.Store.Endpoint != "store:6379" || rc.Store.Timeout.Milliseconds() != 100 {
		t.Fatalf("%+v %v", rc, err)
	}
	t.Setenv("CMAESTRO_STORE_TIMEOUT", "soon")
	if _, err = Load().ResolveRuntime(); err == nil {
		t.Fatal("a timeout that cannot be read must stop the API")
	}
}

func TestInsightIsOptional(t *testing.T) {
	setRequired(t)
	if rc, err := Load().ResolveRuntime(); err != nil || rc.Insight != (InsightRuntimeConfig{}) {
		t.Fatalf("%+v %v", rc, err)
	}
	t.Setenv("CMAESTRO_CLICKHOUSE_URL", "http://clickhouse:8123")
	if rc, err := Load().ResolveRuntime(); err != nil || rc.Insight.ClickHouse != "http://clickhouse:8123" {
		t.Fatalf("%+v %v", rc, err)
	}
	t.Setenv("CMAESTRO_CLICKHOUSE_DATABASE", "a; DROP")
	if _, err := Load().ResolveRuntime(); err == nil {
		t.Fatal("the name of the database is part of the queries")
	}
	t.Setenv("CMAESTRO_CLICKHOUSE_DATABASE", "")
	t.Setenv("CMAESTRO_OTLP_ENDPOINT", "collector:4318")
	if _, err := Load().ResolveRuntime(); err == nil {
		t.Fatal("an address needs a scheme")
	}
}

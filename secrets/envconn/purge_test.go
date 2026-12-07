package envconn

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"testing"
)

func TestKV2PurgeWalksTheSubtree(t *testing.T) {
	var deleted []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deleted = append(deleted, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		switch r.URL.Path {
		case "/v1/secret/metadata/p1":
			_, _ = w.Write([]byte(`{"data":{"keys":["prod/","sync/"]}}`))
		case "/v1/secret/metadata/p1/prod":
			_, _ = w.Write([]byte(`{"data":{"keys":["A","B"]}}`))
		case "/v1/secret/metadata/p1/sync":
			_, _ = w.Write([]byte(`{"data":{"keys":["token"]}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	k := &KV2{Address: srv.URL, Token: func(context.Context) (string, error) { return "t", nil }}

	n, err := k.Purge(context.Background(), "p1")
	if err != nil || n != 3 {
		t.Fatalf("Purge() = %d, %v", n, err)
	}
	sort.Strings(deleted)
	want := []string{"/v1/secret/metadata/p1/prod/A", "/v1/secret/metadata/p1/prod/B", "/v1/secret/metadata/p1/sync/token"}
	if !reflect.DeepEqual(deleted, want) {
		t.Fatalf("deleted %v", deleted)
	}
	if _, err := k.Purge(context.Background(), "/"); err == nil {
		t.Fatal("an empty prefix must be refused")
	}
}

func TestMemoryPurgeStaysInsideThePrefix(t *testing.T) {
	m := &Memory{}
	m.Set(Ref{Path: "p1/prod/A", Key: "value"}, "1")
	m.Set(Ref{Path: "p10/prod/A", Key: "value"}, "2")
	if n, err := m.Purge(context.Background(), "p1"); err != nil || n != 1 {
		t.Fatalf("Purge() = %d, %v", n, err)
	}
	if got, _ := m.List(context.Background(), "p10/prod"); len(got) != 1 {
		t.Fatalf("p10 must survive: %v", got)
	}
}

package tools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBraveAndSearXNG(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/brave":
			if r.Header.Get("X-Subscription-Token") != "k" || r.URL.Query().Get("q") != "go generics" {
				http.Error(w, "bad", 401)
				return
			}
			w.Write([]byte(`{"web":{"results":[{"title":"Go <strong>generics</strong>","url":"https://go.dev/doc","description":"Type &amp; params"}]}}`))
		case "/searx/search":
			if r.URL.Query().Get("format") != "json" {
				http.Error(w, "forbidden", 403)
				return
			}
			w.Write([]byte(`{"results":[{"title":"Searx hit","url":"https://example.org","content":"from searx"}]}`))
		}
	}))
	defer srv.Close()
	ctx := WithPrivateNetwork(context.Background()) // the test server is on loopback

	old := braveEndpoint
	braveEndpoint = srv.URL + "/brave"
	defer func() { braveEndpoint = old }()
	defer SetSearch(SearchSettings{})

	SetSearch(SearchSettings{BraveKey: "k"})
	if SearchBackend() != "brave" {
		t.Fatal(SearchBackend())
	}
	out, err := webSearch(ctx, "go generics")
	if err != nil || !strings.Contains(out, "1. **Go generics**\n   Type & params\n   https://go.dev/doc") {
		t.Fatalf("brave: %v\n%s", err, out)
	}

	SetSearch(SearchSettings{SearXNGURL: srv.URL + "/searx/"})
	if SearchBackend() != "searxng" {
		t.Fatal(SearchBackend())
	}
	out, err = webSearch(context.Background(), "x") // private URL allowed: it is configured
	if err != nil || !strings.Contains(out, "**Searx hit**") {
		t.Fatalf("searxng: %v\n%s", err, out)
	}

	SetSearch(SearchSettings{Provider: "duckduckgo", BraveKey: "k"})
	if SearchBackend() != "duckduckgo" {
		t.Fatal("explicit provider ignored")
	}
}

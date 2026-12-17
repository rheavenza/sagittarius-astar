package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// SearchSettings chooses web_search's backend. Provider is "brave",
// "searxng", "duckduckgo" or "" (auto: Brave with a key, else SearXNG with
// a URL, else DuckDuckGo). A failing API falls back to DuckDuckGo.
type SearchSettings struct {
	Provider   string
	BraveKey   string
	SearXNGURL string // e.g. "http://searx.lan:8080"; may be on a private network
}

var (
	searchMu  sync.RWMutex
	searchCfg SearchSettings
)

// SetSearch configures web_search (called once at startup).
func SetSearch(s SearchSettings) {
	searchMu.Lock()
	defer searchMu.Unlock()
	s.Provider = strings.ToLower(strings.TrimSpace(s.Provider))
	s.SearXNGURL = strings.TrimRight(strings.TrimSpace(s.SearXNGURL), "/")
	searchCfg = s
}

func searchSettings() SearchSettings {
	searchMu.RLock()
	defer searchMu.RUnlock()
	return searchCfg
}

// SearchBackend names the backend web_search will use first.
func SearchBackend() string {
	s := searchSettings()
	switch {
	case s.Provider == "brave" || (s.Provider == "" && s.BraveKey != ""):
		return "brave"
	case s.Provider == "searxng" || (s.Provider == "" && s.SearXNGURL != ""):
		return "searxng"
	}
	return "duckduckgo"
}

type searchResult struct {
	title, url, snippet string
}

const (
	maxSearchResults  = 8
	searchHTTPTimeout = 10 * time.Second
)

// webSearch runs a query on the configured backend.
func webSearch(ctx context.Context, query string) (string, error) {
	s := searchSettings()
	backend := SearchBackend()
	var results []searchResult
	var err error
	switch backend {
	case "brave":
		if s.BraveKey == "" {
			err = fmt.Errorf("no Brave API key (set BRAVE_API_KEY or `aig key set brave`)")
		} else {
			results, err = braveSearch(ctx, s.BraveKey, query)
		}
	case "searxng":
		if s.SearXNGURL == "" {
			err = fmt.Errorf("no SearXNG URL (search.searxng_url in config.json)")
		} else {
			results, err = searxngSearch(ctx, s.SearXNGURL, query)
		}
	default:
		results, err = duckDuckGo(ctx, query)
	}
	note := ""
	if err != nil && backend != "duckduckgo" {
		note = fmt.Sprintf("(%s search failed: %v; results from DuckDuckGo)\n", backend, err)
		backend = "duckduckgo"
		results, err = duckDuckGo(ctx, query)
	}
	if err != nil {
		return "", fmt.Errorf("web_search: %w", err)
	}
	if len(results) == 0 {
		return note + "No results found for: " + query, nil
	}
	var b strings.Builder
	b.WriteString(note)
	for i, r := range results {
		if i == maxSearchResults {
			break
		}
		fmt.Fprintf(&b, "%d. ", i+1)
		if r.title != "" {
			b.WriteString("**" + r.title + "**\n   ")
		}
		b.WriteString(r.snippet)
		if r.url != "" {
			b.WriteString("\n   " + r.url)
		}
		b.WriteString("\n\n")
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

func cleanText(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(reTag.ReplaceAllString(s, ""))), " ")
}

func getJSON(client *http.Client, req *http.Request, into any) error {
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxHTTPBodyBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 200 {
			msg = TruncateUTF8(msg, 200) + "…"
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
	}
	return json.Unmarshal(body, into)
}

// braveEndpoint is a variable for tests.
var braveEndpoint = "https://api.search.brave.com/res/v1/web/search"

func braveSearch(ctx context.Context, key, query string) ([]searchResult, error) {
	u := braveEndpoint + "?" + url.Values{"q": {query}, "count": {fmt.Sprint(maxSearchResults)}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Subscription-Token", key)
	var data struct {
		Web struct {
			Results []struct {
				Title         string   `json:"title"`
				URL           string   `json:"url"`
				Description   string   `json:"description"`
				ExtraSnippets []string `json:"extra_snippets"`
			} `json:"results"`
		} `json:"web"`
	}
	if err := getJSON(guardedClient(ctx, searchHTTPTimeout), req, &data); err != nil {
		return nil, err
	}
	var out []searchResult
	for _, r := range data.Web.Results {
		out = append(out, searchResult{title: cleanText(r.Title), url: r.URL, snippet: cleanText(r.Description)})
	}
	return out, nil
}

func searxngSearch(ctx context.Context, base, query string) ([]searchResult, error) {
	u := base + "/search?" + url.Values{"q": {query}, "format": {"json"}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	var data struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	// The user configured this URL: it may be on their LAN or tailnet.
	if err := getJSON(guardedClient(WithPrivateNetwork(ctx), searchHTTPTimeout), req, &data); err != nil {
		if strings.Contains(err.Error(), "HTTP 403") {
			err = fmt.Errorf("%w (enable the json format in SearXNG's settings.yml: search.formats)", err)
		}
		return nil, err
	}
	var out []searchResult
	for _, r := range data.Results {
		out = append(out, searchResult{title: cleanText(r.Title), url: r.URL, snippet: cleanText(r.Content)})
	}
	return out, nil
}

// duckDuckGo scrapes DuckDuckGo Lite: no key, but fragile and rate-limited.
func duckDuckGo(ctx context.Context, query string) ([]searchResult, error) {
	client := guardedClient(ctx, searchHTTPTimeout)
	req, err := http.NewRequestWithContext(ctx, "POST", "https://lite.duckduckgo.com/lite/",
		strings.NewReader("q="+url.QueryEscape(query)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxHTTPBodyBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("DuckDuckGo returned HTTP %d", resp.StatusCode)
	}
	page := string(body)
	titles := reDDGTitle.FindAllStringSubmatch(page, maxSearchResults)
	urls := reDDGURL.FindAllStringSubmatch(page, maxSearchResults)
	snippets := reDDGSnippet.FindAllStringSubmatch(page, maxSearchResults)
	n := max(len(titles), len(snippets))
	var out []searchResult
	for i := 0; i < n && i < 6; i++ {
		var r searchResult
		if i < len(titles) {
			r.title = cleanText(titles[i][1])
		}
		if i < len(snippets) {
			r.snippet = cleanText(snippets[i][1])
		}
		if i < len(urls) {
			r.url = strings.TrimSpace(urls[i][1])
		}
		out = append(out, r)
	}
	return out, nil
}

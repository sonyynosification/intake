package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type withToken string

func (t withToken) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(t))
	return http.DefaultTransport.RoundTrip(r)
}

func connect(t *testing.T, url, token string) (*mcp.ClientSession, error) {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	return client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   url + "/mcp",
		HTTPClient: &http.Client{Transport: withToken(token)},
	}, nil)
}

func TestMCPListRequests(t *testing.T) {
	h := newTestHandler(t)
	srv := httptest.NewServer(h)
	defer srv.Close()
	for i := range 3 {
		call(h, "POST", fmt.Sprintf("/requests?id=m%d&source=iphone", i), testWrite, fmt.Sprintf(`{"n":%d}`, i))
	}
	call(h, "POST", "/requests?id=other&source=mac", testWrite, `[1,"two"]`)

	session, err := connect(t, srv.URL, testRead)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	tools, err := session.ListTools(context.Background(), nil)
	if err != nil || len(tools.Tools) != 1 || tools.Tools[0].Name != "list_requests" {
		t.Fatalf("tools: %v %v", tools, err)
	}

	list := func(args map[string]any) (page, bool) {
		t.Helper()
		res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_requests", Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		var p page
		if !res.IsError {
			if err := json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &p); err != nil {
				t.Fatal(err)
			}
		}
		return p, res.IsError
	}

	if p, _ := list(map[string]any{}); len(p.Items) != 4 || string(p.Items[0].Payload) != `[1,"two"]` || p.NextBefore != nil {
		t.Fatalf("all: %+v", p)
	}
	first, _ := list(map[string]any{"source": "iphone", "limit": 2})
	if len(first.Items) != 2 || first.Items[0].ID != "m2" || first.NextBefore == nil {
		t.Fatalf("first page: %+v", first)
	}
	if p, _ := list(map[string]any{"source": "iphone", "limit": 2, "before": *first.NextBefore}); len(p.Items) != 1 || p.Items[0].ID != "m0" {
		t.Fatalf("second page: %+v", p)
	}
	if _, isErr := list(map[string]any{"limit": 101}); !isErr {
		t.Error("limit 101 was accepted")
	}
	if _, isErr := list(map[string]any{"before": "x"}); !isErr {
		t.Error("bad before was accepted")
	}
}

func TestMCPNeedsReadToken(t *testing.T) {
	h := newTestHandler(t)
	for _, token := range []string{"", testWrite} {
		if code, _ := call(h, "POST", "/mcp", token, `{}`); code != 401 {
			t.Errorf("token %q: got %d, want 401", token, code)
		}
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	if _, err := connect(t, srv.URL, testWrite); err == nil {
		t.Error("connected with the write token")
	}
}

func TestMCPURLToken(t *testing.T) {
	h := newTestHandler(t)
	srv := httptest.NewServer(h)
	defer srv.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: srv.URL + "/mcp?token=" + testRead}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_requests"})
	if err != nil || res.IsError {
		t.Fatalf("call: %v %v", res, err)
	}

	for _, tt := range []struct{ name, method, path string }{
		{"wrong token", "POST", "/mcp?token=nope"},
		{"empty token", "POST", "/mcp?token="},
		{"write token", "POST", "/mcp?token=" + testWrite},
		{"URL token outside /mcp", "GET", "/requests?token=" + testRead},
	} {
		if code, _ := call(h, tt.method, tt.path, "", `{}`); code != 401 {
			t.Errorf("%s: got %d, want 401", tt.name, code)
		}
	}
}

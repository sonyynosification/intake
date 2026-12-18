package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const (
	testWrite = "test-write-token-000"
	testRead  = "test-read-token-0000"
)

func newTestHandler(t *testing.T) http.Handler {
	t.Helper()
	s, err := openStore(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.close() })
	return newHandler(s, testWrite, testRead)
}

func call(h http.Handler, method, path, token, body string) (int, map[string]any) {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var out map[string]any
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func TestSaveAndGet(t *testing.T) {
	h := newTestHandler(t)
	code, saved := call(h, "POST", "/requests?source=iphone", testWrite, `{"note":"xin chào <3"}`)
	if code != 201 || saved["id"] == "" {
		t.Fatalf("save: %d %v", code, saved)
	}
	code, got := call(h, "GET", "/requests/"+saved["id"].(string), testRead, "")
	if code != 200 || got["source"] != "iphone" || got["received_at"] != saved["received_at"] {
		t.Fatalf("get: %d %v", code, got)
	}
	if note := got["payload"].(map[string]any)["note"]; note != "xin chào <3" {
		t.Fatalf("payload changed: %v", note)
	}
}

func TestStatusCodes(t *testing.T) {
	h := newTestHandler(t)
	big := `"` + strings.Repeat("a", maxBody) + `"`
	tests := []struct {
		name, method, path, token, body string
		want                            int
	}{
		{"save without token", "POST", "/requests", "", `{}`, 401},
		{"save with read token", "POST", "/requests", testRead, `{}`, 401},
		{"list with write token", "GET", "/requests", testWrite, "", 401},
		{"get with write token", "GET", "/requests/x", testWrite, "", 401},
		{"invalid JSON", "POST", "/requests", testWrite, `{oops`, 400},
		{"invalid UTF-8", "POST", "/requests", testWrite, "\"\xff\"", 400},
		{"empty body", "POST", "/requests", testWrite, "", 400},
		{"too big", "POST", "/requests", testWrite, big, 413},
		{"bad source", "POST", "/requests?source=a/b", testWrite, `{}`, 400},
		{"bad limit", "GET", "/requests?limit=101", testRead, "", 400},
		{"bad before", "GET", "/requests?before=x", testRead, "", 400},
		{"unknown id", "GET", "/requests/nope", testRead, "", 404},
		{"health needs no token", "GET", "/health", "", "", 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if code, out := call(h, tt.method, tt.path, tt.token, tt.body); code != tt.want {
				t.Errorf("got %d %v, want %d", code, out, tt.want)
			}
		})
	}
}

func TestSameIDIsStoredOnce(t *testing.T) {
	h := newTestHandler(t)
	_, first := call(h, "POST", "/requests?id=abc", testWrite, `{"n":1}`)
	code, again := call(h, "POST", "/requests?id=abc", testWrite, `{"n":2}`)
	if code != 200 || again["received_at"] != first["received_at"] {
		t.Fatalf("resend: %d %v", code, again)
	}
	_, got := call(h, "GET", "/requests/abc", testRead, "")
	if n := got["payload"].(map[string]any)["n"]; n != 1.0 {
		t.Fatalf("original was overwritten: %v", n)
	}
}

func TestPagingAndSourceFilter(t *testing.T) {
	h := newTestHandler(t)
	for i := range 6 {
		call(h, "POST", fmt.Sprintf("/requests?id=r%d&source=s%d", i, i%2), testWrite, `{}`)
	}
	var got []string
	path := "/requests?source=s1&limit=2"
	for next := ""; ; {
		_, page := call(h, "GET", path+next, testRead, "")
		for _, item := range page["items"].([]any) {
			got = append(got, item.(map[string]any)["id"].(string))
		}
		before, ok := page["next_before"].(string)
		if !ok {
			break
		}
		next = "&before=" + before
	}
	if s := strings.Join(got, ","); s != "r5,r3,r1" {
		t.Fatalf("got %s", s)
	}
}

// Sends every request twice, all at once, while reading at the same time.
func TestConcurrentSaves(t *testing.T) {
	h := newTestHandler(t)
	const n = 300
	var wg sync.WaitGroup
	var mu sync.Mutex
	created := 0
	for i := range n * 2 {
		wg.Go(func() {
			code, out := call(h, "POST", fmt.Sprintf("/requests?id=c%d", i%n), testWrite, `{"ok":true}`)
			if code != 200 && code != 201 {
				t.Errorf("save: %d %v", code, out)
			}
			if code == 201 {
				mu.Lock()
				created++
				mu.Unlock()
			}
			if code, out := call(h, "GET", "/requests?limit=5", testRead, ""); code != 200 {
				t.Errorf("list: %d %v", code, out)
			}
		})
	}
	wg.Wait()
	if created != n {
		t.Errorf("created %d, want %d", created, n)
	}
	for i := range n {
		if code, _ := call(h, "GET", fmt.Sprintf("/requests/c%d", i), testRead, ""); code != 200 {
			t.Errorf("c%d is missing", i)
		}
	}
}

func TestDataSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub dir", "test.db")
	s, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	call(newHandler(s, testWrite, testRead), "POST", "/requests?id=keep", testWrite, `[1]`)
	s.close()
	if s, err = openStore(path); err != nil {
		t.Fatal(err)
	}
	defer s.close()
	if code, _ := call(newHandler(s, testWrite, testRead), "GET", "/requests/keep", testRead, ""); code != 200 {
		t.Fatalf("got %d", code)
	}
}

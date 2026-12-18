package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"
)

const (
	maxBody      = 1 << 20 // 1 MB
	defaultLimit = 50
	maxLimit     = 100
	dbTimeout    = 10 * time.Second
)

// validName covers ids and sources: short, and safe to put in a URL.
var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

type api struct{ store *store }

func newHandler(s *store, writeToken, readToken string) http.Handler {
	a := &api{store: s}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /requests", requireToken(writeToken, a.create))
	mux.HandleFunc("GET /requests", requireToken(readToken, a.list))
	mux.HandleFunc("GET /requests/{id}", requireToken(readToken, a.get))
	mux.HandleFunc("/mcp", requireTokenOrURL(readToken, newMCPHandler(a).ServeHTTP))
	mux.HandleFunc("GET /health", a.health)
	return mux
}

func (a *api) create(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	source, id := q.Get("source"), q.Get("id")
	if source == "" {
		source = "unknown"
	}
	if id == "" {
		id = rand.Text()
	}
	if !validName.MatchString(source) || !validName.MatchString(id) {
		writeError(w, http.StatusBadRequest, "source and id may use letters, digits and . _ : - (128 characters at most)")
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, "body is larger than 1 MB")
			return
		}
		writeError(w, http.StatusBadRequest, "could not read the body")
		return
	}
	if !utf8.Valid(body) || !json.Valid(body) {
		writeError(w, http.StatusBadRequest, "body is not valid JSON")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	rec, created, err := a.store.save(ctx, id, source, body)
	if err != nil {
		serverError(w, "save", err)
		return
	}
	status := http.StatusCreated
	if !created {
		status = http.StatusOK
	}
	writeJSON(w, status, map[string]string{"id": rec.ID, "received_at": rec.ReceivedAt})
}

var (
	errBadLimit  = errors.New("limit must be from 1 to 100")
	errBadBefore = errors.New("before must be a next_before value from an earlier page")
)

type page struct {
	Items      []record `json:"items"`
	NextBefore *string  `json:"next_before"`
}

func (a *api) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := defaultLimit
	if v := q.Get("limit"); v != "" {
		// Text that is not a number becomes 0, which page rejects.
		limit, _ = strconv.Atoi(v)
	}
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	p, err := a.page(ctx, q.Get("source"), q.Get("before"), limit)
	if errors.Is(err, errBadLimit) || errors.Is(err, errBadBefore) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		serverError(w, "list", err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// page is the listing shared by the HTTP API and the MCP tool.
func (a *api) page(ctx context.Context, source, before string, limit int) (page, error) {
	if limit < 1 || limit > maxLimit {
		return page{}, errBadLimit
	}
	var seq int64
	if before != "" {
		n, err := strconv.ParseInt(before, 10, 64)
		if err != nil || n < 1 {
			return page{}, errBadBefore
		}
		seq = n
	}
	// One extra row tells us whether there is another page.
	recs, err := a.store.list(ctx, source, seq, limit+1)
	if err != nil {
		return page{}, err
	}
	p := page{Items: recs}
	if len(recs) > limit {
		p.Items = recs[:limit]
		next := strconv.FormatInt(recs[limit-1].seq, 10)
		p.NextBefore = &next
	}
	return p, nil
}

func (a *api) get(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	rec, err := a.store.get(ctx, r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		serverError(w, "get", err)
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (a *api) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := a.store.ping(ctx); err != nil {
		log.Printf("health: %v", err)
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func serverError(w http.ResponseWriter, action string, err error) {
	log.Printf("%s: %v", action, err)
	writeError(w, http.StatusInternalServerError, "something went wrong")
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		log.Printf("write response: %v", err)
	}
}

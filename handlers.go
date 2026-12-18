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

func (a *api) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, before := defaultLimit, int64(0)
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxLimit {
			writeError(w, http.StatusBadRequest, "limit must be from 1 to 100")
			return
		}
		limit = n
	}
	if v := q.Get("before"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "before must be a next_before value from an earlier page")
			return
		}
		before = n
	}

	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	// One extra row tells us whether there is another page.
	recs, err := a.store.list(ctx, q.Get("source"), before, limit+1)
	if err != nil {
		serverError(w, "list", err)
		return
	}
	var next *string
	if len(recs) > limit {
		recs = recs[:limit]
		s := strconv.FormatInt(recs[limit-1].seq, 10)
		next = &s
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": recs, "next_before": next})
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

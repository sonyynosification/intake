package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"strings"
)

// requireToken allows a request only if it carries "Authorization: Bearer <token>".
func requireToken(token string, next http.HandlerFunc) http.HandlerFunc {
	matches := tokenMatcher(token)
	return func(w http.ResponseWriter, r *http.Request) {
		scheme, given, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		if !strings.EqualFold(scheme, "Bearer") || !matches(strings.TrimSpace(given)) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "missing or wrong token")
			return
		}
		next(w, r)
	}
}

// requireTokenOrURL also accepts the token as ?token=<token>, for clients that
// cannot send headers.
func requireTokenOrURL(token string, next http.HandlerFunc) http.HandlerFunc {
	matches := tokenMatcher(token)
	header := requireToken(token, next)
	return func(w http.ResponseWriter, r *http.Request) {
		if matches(r.URL.Query().Get("token")) {
			next(w, r)
			return
		}
		header(w, r)
	}
}

// tokenMatcher compares hashes, which are always the same length, so the time
// it takes reveals nothing about the token.
func tokenMatcher(token string) func(string) bool {
	want := sha256.Sum256([]byte(token))
	return func(given string) bool {
		got := sha256.Sum256([]byte(given))
		return subtle.ConstantTimeCompare(got[:], want[:]) == 1
	}
}

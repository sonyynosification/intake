// Intake saves JSON sent to it and returns it through a small read API.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

const minTokenLength = 16

type config struct {
	writeToken string
	readToken  string
	port       string
	dbPath     string
}

func loadConfig() (config, error) {
	c := config{
		writeToken: os.Getenv("WRITE_TOKEN"),
		readToken:  os.Getenv("READ_TOKEN"),
		port:       envOr("PORT", "8080"),
		dbPath:     envOr("DB_PATH", "data/intake.db"),
	}
	if len(c.writeToken) < minTokenLength || len(c.readToken) < minTokenLength {
		return c, errors.New("WRITE_TOKEN and READ_TOKEN must each be at least 16 characters")
	}
	if c.writeToken == c.readToken {
		return c, errors.New("WRITE_TOKEN and READ_TOKEN must be different")
	}
	return c, nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	store, err := openStore(cfg.dbPath)
	if err != nil {
		return err
	}
	defer store.close()

	srv := &http.Server{
		Addr:              ":" + cfg.port,
		Handler:           newHandler(store, cfg.writeToken, cfg.readToken),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	log.Printf("listening on :%s", cfg.port)

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}

	// Let requests already in progress finish. This stays under Docker's
	// default 10-second grace period.
	log.Print("shutting down")
	shutdown, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}

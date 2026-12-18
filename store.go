package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS requests (
  seq         INTEGER PRIMARY KEY,
  id          TEXT NOT NULL UNIQUE,
  source      TEXT NOT NULL,
  payload     TEXT NOT NULL,
  received_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS requests_source ON requests (source, seq);`

var errNotFound = errors.New("not found")

type record struct {
	seq        int64
	ID         string          `json:"id"`
	Source     string          `json:"source"`
	ReceivedAt string          `json:"received_at"`
	Payload    json.RawMessage `json:"payload"`
}

// store keeps one connection for writes, because SQLite allows a single
// writer, and a small pool for reads, which WAL mode lets run alongside it.
type store struct {
	write *sql.DB
	read  *sql.DB
}

func openStore(path string) (*store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// synchronous=FULL: a saved request survives a power cut.
	write, err := openDB(path, "journal_mode(WAL)", "synchronous(FULL)")
	if err != nil {
		return nil, err
	}
	write.SetMaxOpenConns(1)
	if _, err := write.Exec(schema); err != nil {
		write.Close()
		return nil, fmt.Errorf("open database: %w", err)
	}
	read, err := openDB(path, "query_only(1)")
	if err != nil {
		write.Close()
		return nil, err
	}
	read.SetMaxOpenConns(8)
	read.SetMaxIdleConns(8)
	return &store{write: write, read: read}, nil
}

func openDB(path string, pragmas ...string) (*sql.DB, error) {
	q := url.Values{"_pragma": append([]string{"busy_timeout(5000)"}, pragmas...)}
	return sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?"+q.Encode())
}

func (s *store) close() error {
	return errors.Join(s.read.Close(), s.write.Close())
}

func (s *store) ping(ctx context.Context) error {
	var one int
	return s.read.QueryRowContext(ctx, "SELECT 1 FROM sqlite_master LIMIT 1").Scan(&one)
}

// save stores a request. If the id is already there it changes nothing and
// returns the original record, with created set to false.
func (s *store) save(ctx context.Context, id, source string, payload []byte) (rec record, created bool, err error) {
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z07:00")
	res, err := s.write.ExecContext(ctx,
		`INSERT INTO requests (id, source, payload, received_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT (id) DO NOTHING`, id, source, string(payload), now)
	if err != nil {
		return record{}, false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return record{}, false, err
	}
	if n == 0 {
		rec, err = s.get(ctx, id)
		return rec, false, err
	}
	return record{ID: id, Source: source, ReceivedAt: now}, true, nil
}

func (s *store) get(ctx context.Context, id string) (record, error) {
	rec, err := scan(s.read.QueryRowContext(ctx,
		`SELECT seq, id, source, received_at, payload FROM requests WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return rec, errNotFound
	}
	return rec, err
}

// list returns the newest requests first. An empty source means all sources,
// and before = 0 starts from the newest.
func (s *store) list(ctx context.Context, source string, before int64, limit int) ([]record, error) {
	query := `SELECT seq, id, source, received_at, payload FROM requests WHERE 1 = 1`
	var args []any
	if source != "" {
		query += ` AND source = ?`
		args = append(args, source)
	}
	if before > 0 {
		query += ` AND seq < ?`
		args = append(args, before)
	}
	query += ` ORDER BY seq DESC LIMIT ?`
	rows, err := s.read.QueryContext(ctx, query, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	recs := []record{}
	for rows.Next() {
		rec, err := scan(rows)
		if err != nil {
			return nil, err
		}
		recs = append(recs, rec)
	}
	return recs, rows.Err()
}

func scan(row interface{ Scan(...any) error }) (record, error) {
	var rec record
	var payload string
	err := row.Scan(&rec.seq, &rec.ID, &rec.Source, &rec.ReceivedAt, &payload)
	rec.Payload = json.RawMessage(payload)
	return rec, err
}

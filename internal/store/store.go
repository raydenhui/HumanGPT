// Package store keeps requests, answers, templates, models, and settings in
// SQLite. It uses one connection, so every write is serialized and the
// "only if still pending" updates are atomic.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go driver, so the binary needs no CGO
)

// Request states.
const (
	StatePending     = "pending"
	StateAnswered    = "answered"
	StateStreamed    = "streamed"
	StateTimedOut    = "timed_out"
	StateDiscarded   = "discarded"
	StateInterrupted = "interrupted"
	StateCancelled   = "cancelled"
	StateErrored     = "errored"
)

// ErrNotFound is returned for an unknown id.
var ErrNotFound = errors.New("not found")

// ErrNotPending is returned when a request already left the pending state.
var ErrNotPending = errors.New("request is not pending")

const schema = `
CREATE TABLE IF NOT EXISTS requests (
	id          TEXT PRIMARY KEY,
	endpoint    TEXT NOT NULL,
	model       TEXT NOT NULL,
	body        TEXT NOT NULL,
	summary     TEXT NOT NULL,
	state       TEXT NOT NULL,
	stream      INTEGER NOT NULL DEFAULT 0,
	stream_mode TEXT NOT NULL,
	created_at  REAL NOT NULL,
	updated_at  REAL NOT NULL,
	answered_at REAL,
	answered_by TEXT,
	claimed_by  TEXT,
	claimed_at  REAL
);
CREATE INDEX IF NOT EXISTS requests_state ON requests(state, created_at);
CREATE TABLE IF NOT EXISTS responses (
	request_id    TEXT PRIMARY KEY REFERENCES requests(id) ON DELETE CASCADE,
	body          TEXT NOT NULL,
	answer        TEXT NOT NULL,
	finish_reason TEXT NOT NULL,
	created_at    REAL NOT NULL
);
CREATE TABLE IF NOT EXISTS templates (
	name       TEXT PRIMARY KEY,
	body       TEXT NOT NULL,
	created_at REAL NOT NULL,
	updated_at REAL NOT NULL
);
CREATE TABLE IF NOT EXISTS models (
	id            TEXT PRIMARY KEY,
	description   TEXT NOT NULL DEFAULT '',
	pricing       TEXT NOT NULL DEFAULT '',
	vision        INTEGER,
	tool_use      INTEGER,
	max_model_len INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS settings (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
`

// Store is the SQLite database.
type Store struct {
	db *sql.DB
}

// Open opens (and creates) the database at path. ":memory:" works for tests.
func Open(path string) (*Store, error) {
	dsn := path
	if path != ":memory:" {
		if dir := filepath.Dir(path); dir != "" {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("create data dir: %w", err)
			}
		}
		dsn = "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create schema in %s: %w", path, err)
	}
	migrations := []string{
		`ALTER TABLE models ADD COLUMN vision INTEGER`,
		`ALTER TABLE models ADD COLUMN tool_use INTEGER`,
		`ALTER TABLE models ADD COLUMN max_model_len INTEGER NOT NULL DEFAULT 0`,
	}
	for _, stmt := range migrations {
		if _, err := db.Exec(stmt); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
			db.Close()
			return nil, fmt.Errorf("migrate schema in %s: %w", path, err)
		}
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func now() float64 { return float64(time.Now().UnixNano()) / 1e9 }

// Request is one row of the requests table.
type Request struct {
	ID         string          `json:"id"`
	Endpoint   string          `json:"endpoint"`
	Model      string          `json:"model"`
	Body       json.RawMessage `json:"-"`
	Summary    json.RawMessage `json:"-"`
	State      string          `json:"state"`
	Stream     bool            `json:"stream"`
	StreamMode string          `json:"stream_mode"`
	CreatedAt  float64         `json:"created_at"`
	UpdatedAt  float64         `json:"updated_at"`
	AnsweredAt *float64        `json:"answered_at"`
	AnsweredBy *string         `json:"answered_by"`
	ClaimedBy  *string         `json:"claimed_by"`
	ClaimedAt  *float64        `json:"claimed_at"`
}

const requestCols = `id, endpoint, model, body, summary, state, stream, stream_mode,
	created_at, updated_at, answered_at, answered_by, claimed_by, claimed_at`

func scanRequest(row interface{ Scan(...any) error }) (*Request, error) {
	var r Request
	var body, summary string
	err := row.Scan(&r.ID, &r.Endpoint, &r.Model, &body, &summary, &r.State, &r.Stream, &r.StreamMode,
		&r.CreatedAt, &r.UpdatedAt, &r.AnsweredAt, &r.AnsweredBy, &r.ClaimedBy, &r.ClaimedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.Body, r.Summary = json.RawMessage(body), json.RawMessage(summary)
	return &r, nil
}

// CreateRequest inserts a new pending request. CreatedAt is set when zero.
func (s *Store) CreateRequest(r *Request) error {
	if r.CreatedAt == 0 {
		r.CreatedAt = now()
	}
	r.UpdatedAt, r.State = r.CreatedAt, StatePending
	_, err := s.db.Exec(`INSERT INTO requests (id, endpoint, model, body, summary, state, stream, stream_mode, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.Endpoint, r.Model, string(r.Body), string(r.Summary), r.State, r.Stream, r.StreamMode, r.CreatedAt, r.UpdatedAt)
	return err
}

// GetRequest returns one request.
func (s *Store) GetRequest(id string) (*Request, error) {
	return scanRequest(s.db.QueryRow(`SELECT `+requestCols+` FROM requests WHERE id = ?`, id))
}

// ListFilter selects requests for ListRequests.
type ListFilter struct {
	Pending  bool // true: pending only, oldest first; false: finished, newest first
	Limit    int
	Offset   int
	Search   string // matched against model and summary text
	Status   string // optional exact state filter when Pending is false
	Endpoint string // optional exact endpoint filter
}

// ListRequests lists pending or finished requests.
func (s *Store) ListRequests(f ListFilter) ([]*Request, error) {
	if f.Limit <= 0 {
		f.Limit = 200
	}
	q := `SELECT ` + requestCols + ` FROM requests WHERE `
	var args []any
	if f.Pending {
		q += `state = 'pending'`
	} else {
		q += `state != 'pending'`
		if f.Status != "" {
			q += ` AND state = ?`
			args = append(args, f.Status)
		}
	}
	if f.Endpoint != "" {
		q += ` AND endpoint = ?`
		args = append(args, f.Endpoint)
	}
	if f.Search != "" {
		q += ` AND (model LIKE ? OR summary LIKE ? OR id LIKE ?)`
		like := "%" + f.Search + "%"
		args = append(args, like, like, like)
	}
	if f.Pending {
		q += ` ORDER BY created_at ASC`
	} else {
		q += ` ORDER BY updated_at DESC`
	}
	q += ` LIMIT ?`
	args = append(args, f.Limit)
	if f.Offset > 0 {
		q += ` OFFSET ?`
		args = append(args, f.Offset)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Request
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteFinishedRequests deletes every non-pending request and its stored response.
func (s *Store) DeleteFinishedRequests() (int64, error) {
	return s.PruneRequests(0, false)
}

// PruneRequests removes non-pending requests updated at or before now-olderThan
// (or all finished requests when olderThan <= 0). When vacuum is true, VACUUM
// runs after the transaction commits.
func (s *Store) PruneRequests(olderThan time.Duration, vacuum bool) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck

	var deleted int64
	if olderThan > 0 {
		cutoff := float64(time.Now().Add(-olderThan).UnixNano()) / 1e9
		if _, err := tx.Exec(`DELETE FROM responses WHERE request_id IN (SELECT id FROM requests WHERE state != 'pending' AND updated_at <= ?)`, cutoff); err != nil {
			return 0, err
		}
		res, err := tx.Exec(`DELETE FROM requests WHERE state != 'pending' AND updated_at <= ?`, cutoff)
		if err != nil {
			return 0, err
		}
		deleted, _ = res.RowsAffected()
	} else {
		if _, err := tx.Exec(`DELETE FROM responses WHERE request_id IN (SELECT id FROM requests WHERE state != 'pending')`); err != nil {
			return 0, err
		}
		res, err := tx.Exec(`DELETE FROM requests WHERE state != 'pending'`)
		if err != nil {
			return 0, err
		}
		deleted, _ = res.RowsAffected()
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if vacuum {
		if _, err := s.db.Exec(`VACUUM`); err != nil {
			return deleted, fmt.Errorf("vacuum: %w", err)
		}
	}
	return deleted, nil
}

// CountPending returns the number of pending requests.
func (s *Store) CountPending() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM requests WHERE state = 'pending'`).Scan(&n)
	return n, err
}

// Response is the stored answer to a request.
type Response struct {
	RequestID    string          `json:"request_id"`
	Body         json.RawMessage `json:"body"`
	Answer       json.RawMessage `json:"answer"`
	FinishReason string          `json:"finish_reason"`
	CreatedAt    float64         `json:"created_at"`
}

// Complete moves a pending request to state (answered or streamed) and stores
// its response, in one transaction. ErrNotPending means someone else won.
func (s *Store) Complete(id, state, operator string, resp *Response) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit
	t := now()
	res, err := tx.Exec(`UPDATE requests SET state = ?, answered_at = ?, answered_by = ?, updated_at = ?
		WHERE id = ? AND state = 'pending'`, state, t, operator, t, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return s.missingOr(tx, id)
	}
	resp.RequestID, resp.CreatedAt = id, t
	if _, err := tx.Exec(`INSERT OR REPLACE INTO responses (request_id, body, answer, finish_reason, created_at)
		VALUES (?, ?, ?, ?, ?)`, id, string(resp.Body), string(resp.Answer), resp.FinishReason, t); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) missingOr(tx *sql.Tx, id string) error {
	var state string
	if err := tx.QueryRow(`SELECT state FROM requests WHERE id = ?`, id).Scan(&state); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return ErrNotPending
}

// Release moves a pending request to a state with no answer (timed out,
// discarded, interrupted, cancelled).
func (s *Store) Release(id, state string) error {
	t := now()
	res, err := s.db.Exec(`UPDATE requests SET state = ?, updated_at = ? WHERE id = ? AND state = 'pending'`, state, t, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback() //nolint:errcheck
		return s.missingOr(tx, id)
	}
	return nil
}

// Requeue puts a finished request back to pending and drops its answer.
func (s *Store) Requeue(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	res, err := tx.Exec(`UPDATE requests SET state = 'pending', answered_at = NULL, answered_by = NULL,
		claimed_by = NULL, claimed_at = NULL, updated_at = ? WHERE id = ? AND state != 'pending'`, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var state string
		if err := tx.QueryRow(`SELECT state FROM requests WHERE id = ?`, id).Scan(&state); errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return errors.New("request is already pending")
	}
	if _, err := tx.Exec(`DELETE FROM responses WHERE request_id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// Claim records who is working on a pending request. Anyone can take it over.
func (s *Store) Claim(id, operator string) error {
	res, err := s.db.Exec(`UPDATE requests SET claimed_by = ?, claimed_at = ? WHERE id = ?`, operator, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// InterruptPending marks every pending request interrupted and returns their
// ids. It runs at start (rows left by a crash) and at shutdown.
func (s *Store) InterruptPending() ([]string, error) {
	rows, err := s.db.Query(`SELECT id FROM requests WHERE state = 'pending'`)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if _, err := s.db.Exec(`UPDATE requests SET state = 'interrupted', updated_at = ? WHERE state = 'pending'`, now()); err != nil {
		return nil, err
	}
	return ids, nil
}

// GetResponse returns the stored answer for a request.
func (s *Store) GetResponse(id string) (*Response, error) {
	var r Response
	var body, answer string
	err := s.db.QueryRow(`SELECT request_id, body, answer, finish_reason, created_at FROM responses WHERE request_id = ?`, id).
		Scan(&r.RequestID, &body, &answer, &r.FinishReason, &r.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.Body, r.Answer = json.RawMessage(body), json.RawMessage(answer)
	return &r, nil
}

// DeleteResponse removes the stored response for a request.
func (s *Store) DeleteResponse(requestID string) error {
	res, err := s.db.Exec(`DELETE FROM responses WHERE request_id = ?`, requestID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---------------------------------------------------------------- templates

// Template is a saved answer.
type Template struct {
	Name      string  `json:"name"`
	Body      string  `json:"body"`
	CreatedAt float64 `json:"created_at"`
	UpdatedAt float64 `json:"updated_at"`
}

// ListTemplates returns all templates by name.
func (s *Store) ListTemplates() ([]Template, error) {
	rows, err := s.db.Query(`SELECT name, body, created_at, updated_at FROM templates ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Template{}
	for rows.Next() {
		var t Template
		if err := rows.Scan(&t.Name, &t.Body, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SaveTemplate creates or replaces a template.
func (s *Store) SaveTemplate(name, body string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("template name is required")
	}
	t := now()
	_, err := s.db.Exec(`INSERT INTO templates (name, body, created_at, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET body = excluded.body, updated_at = excluded.updated_at`, name, body, t, t)
	return err
}

// DeleteTemplate removes a template.
func (s *Store) DeleteTemplate(name string) error {
	res, err := s.db.Exec(`DELETE FROM templates WHERE name = ?`, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---------------------------------------------------------------- models

// ModelMeta is a model added or described in the operator UI.
type ModelMeta struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	Pricing     string `json:"pricing"`
	Vision      *bool  `json:"vision,omitempty"`
	ToolUse     *bool  `json:"tool_use,omitempty"`
	MaxModelLen int    `json:"max_model_len,omitempty"`
}

func boolToNullInt(b *bool) sql.NullInt64 {
	if b == nil {
		return sql.NullInt64{}
	}
	if *b {
		return sql.NullInt64{Int64: 1, Valid: true}
	}
	return sql.NullInt64{Int64: 0, Valid: true}
}

func nullIntToBool(n sql.NullInt64) *bool {
	if !n.Valid {
		return nil
	}
	v := n.Int64 != 0
	return &v
}

// ListModelMeta returns every stored model entry.
func (s *Store) ListModelMeta() ([]ModelMeta, error) {
	rows, err := s.db.Query(`SELECT id, description, pricing, vision, tool_use, max_model_len FROM models ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ModelMeta
	for rows.Next() {
		var m ModelMeta
		var vision, toolUse sql.NullInt64
		if err := rows.Scan(&m.ID, &m.Description, &m.Pricing, &vision, &toolUse, &m.MaxModelLen); err != nil {
			return nil, err
		}
		m.Vision = nullIntToBool(vision)
		m.ToolUse = nullIntToBool(toolUse)
		out = append(out, m)
	}
	return out, rows.Err()
}

// SaveModelMeta creates or replaces a model entry.
func (s *Store) SaveModelMeta(m ModelMeta) error {
	if strings.TrimSpace(m.ID) == "" {
		return errors.New("model id is required")
	}
	if m.MaxModelLen < 0 {
		m.MaxModelLen = 0
	}
	_, err := s.db.Exec(`INSERT INTO models (id, description, pricing, vision, tool_use, max_model_len)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			description = excluded.description,
			pricing = excluded.pricing,
			vision = excluded.vision,
			tool_use = excluded.tool_use,
			max_model_len = excluded.max_model_len`,
		m.ID, m.Description, m.Pricing, boolToNullInt(m.Vision), boolToNullInt(m.ToolUse), m.MaxModelLen)
	return err
}

// DeleteModelMeta removes a model entry.
func (s *Store) DeleteModelMeta(id string) error {
	res, err := s.db.Exec(`DELETE FROM models WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---------------------------------------------------------------- settings

// GetSetting returns a setting, or def when it is not set.
func (s *Store) GetSetting(key, def string) string {
	var v string
	if err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&v); err != nil {
		return def
	}
	return v
}

// SetSetting stores a setting.
func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

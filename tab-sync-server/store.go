package main

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	_ "github.com/lib/pq"
)

//go:embed schema.sql
var schemaSQL string

var (
	ErrNotFound     = errors.New("not found")
	ErrInvalidToken = errors.New("invalid refresh token")
)

type User struct {
	ID    string `json:"id"`
	Email string `json:"email"`
}

type Device struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Platform  string          `json:"platform"`
	Tabs      json.RawMessage `json:"tabs"`
	UpdatedAt time.Time       `json:"updated_at"`
}

type Download struct {
	ID         string    `json:"id"`
	UserID     string    `json:"-"`
	DeviceID   string    `json:"device_id"`
	DeviceName string    `json:"device_name"`
	Name       string    `json:"name"`
	Size       int64     `json:"size"`
	Mime       string    `json:"mime"`
	StorageKey string    `json:"-"`
	Status     string    `json:"status"`
	Progress   int       `json:"progress"`
	Error      string    `json:"error,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	ExpiresAt  time.Time `json:"expires_at"`
}

type Store struct{ db *sql.DB }

func openStore(ctx context.Context, url string) (*Store, error) {
	db, err := sql.Open("postgres", url)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		if err = db.PingContext(ctx); err == nil {
			break
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return nil, fmt.Errorf("database not reachable: %w", err)
		}
		time.Sleep(time.Second)
	}
	db.SetMaxOpenConns(10)
	db.SetConnMaxLifetime(30 * time.Minute)
	if _, err := db.ExecContext(ctx, schemaSQL); err != nil {
		return nil, fmt.Errorf("applying schema: %w", err)
	}
	return &Store{db: db}, nil
}

func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// ---------- users & sessions ----------

func (s *Store) UpsertUser(ctx context.Context, sub, email string) (*User, error) {
	u := &User{}
	err := s.db.QueryRowContext(ctx, `
		INSERT INTO users (google_sub, email) VALUES ($1, $2)
		ON CONFLICT (google_sub) DO UPDATE SET email = EXCLUDED.email
		RETURNING id, email`, sub, email).Scan(&u.ID, &u.Email)
	return u, err
}

func (s *Store) GetUser(ctx context.Context, id string) (*User, error) {
	u := &User{}
	err := s.db.QueryRowContext(ctx, `SELECT id, email FROM users WHERE id = $1`, id).Scan(&u.ID, &u.Email)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

func (s *Store) CreateRefresh(ctx context.Context, userID, hash string, expires time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO refresh_tokens (token_hash, user_id, expires_at) VALUES ($1, $2, $3)`, hash, userID, expires)
	return err
}

// RotateRefresh atomically revokes oldHash and stores newHash. A reused or unknown token fails.
func (s *Store) RotateRefresh(ctx context.Context, oldHash, newHash string, newExpires time.Time) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var uid string
	err = tx.QueryRowContext(ctx, `
		UPDATE refresh_tokens SET revoked = true
		WHERE token_hash = $1 AND NOT revoked AND expires_at > now()
		RETURNING user_id`, oldHash).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrInvalidToken
	}
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO refresh_tokens (token_hash, user_id, expires_at) VALUES ($1, $2, $3)`,
		newHash, uid, newExpires); err != nil {
		return "", err
	}
	return uid, tx.Commit()
}

func (s *Store) RevokeRefresh(ctx context.Context, hash string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE refresh_tokens SET revoked = true WHERE token_hash = $1`, hash)
	return err
}

func (s *Store) DeleteExpiredRefresh(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM refresh_tokens WHERE expires_at < now() - interval '1 day'`)
	return err
}

// ---------- devices ----------

func (s *Store) PutDevice(ctx context.Context, userID string, d Device) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO devices (user_id, id, name, platform, tabs, updated_at)
		VALUES ($1, $2, $3, $4, $5::jsonb, now())
		ON CONFLICT (user_id, id) DO UPDATE
		SET name = EXCLUDED.name, platform = EXCLUDED.platform, tabs = EXCLUDED.tabs, updated_at = now()`,
		userID, d.ID, d.Name, d.Platform, string(d.Tabs))
	return err
}

func (s *Store) ListDevices(ctx context.Context, userID string) ([]Device, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, platform, tabs, updated_at FROM devices WHERE user_id = $1 ORDER BY updated_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Device{}
	for rows.Next() {
		var d Device
		var tabs []byte
		if err := rows.Scan(&d.ID, &d.Name, &d.Platform, &tabs, &d.UpdatedAt); err != nil {
			return nil, err
		}
		d.Tabs = json.RawMessage(tabs)
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) DeleteDevice(ctx context.Context, userID, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM devices WHERE user_id = $1 AND id = $2`, userID, id)
	return err
}

// ---------- downloads ----------

const dlCols = `id, user_id, device_id, device_name, name, size, mime, storage_key, status, progress, error, created_at, expires_at`

type rowScanner interface{ Scan(dest ...any) error }

func scanDownload(r rowScanner) (*Download, error) {
	d := &Download{}
	err := r.Scan(&d.ID, &d.UserID, &d.DeviceID, &d.DeviceName, &d.Name, &d.Size, &d.Mime,
		&d.StorageKey, &d.Status, &d.Progress, &d.Error, &d.CreatedAt, &d.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return d, err
}

func (s *Store) CreateDownload(ctx context.Context, d *Download) error {
	return s.db.QueryRowContext(ctx, `
		INSERT INTO downloads (id, user_id, device_id, device_name, name, size, mime, storage_key, status, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'uploading', $9)
		RETURNING created_at`,
		d.ID, d.UserID, d.DeviceID, d.DeviceName, d.Name, d.Size, d.Mime, d.StorageKey, d.ExpiresAt).Scan(&d.CreatedAt)
}

func (s *Store) GetDownload(ctx context.Context, userID, id string) (*Download, error) {
	return scanDownload(s.db.QueryRowContext(ctx,
		`SELECT `+dlCols+` FROM downloads WHERE user_id = $1 AND id = $2`, userID, id))
}

func (s *Store) ListDownloads(ctx context.Context, userID string, limit int) ([]Download, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+dlCols+` FROM downloads WHERE user_id = $1 ORDER BY created_at DESC LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Download{}
	for rows.Next() {
		d, err := scanDownload(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

func (s *Store) SetDownloadProgress(ctx context.Context, userID, id string, progress int) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE downloads SET progress = $3 WHERE user_id = $1 AND id = $2 AND status = 'uploading'`, userID, id, progress)
	return err
}

func (s *Store) FinishDownload(ctx context.Context, userID, id string, size int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE downloads SET status = 'ready', progress = 100, size = $3 WHERE user_id = $1 AND id = $2`, userID, id, size)
	return err
}

func (s *Store) FailDownload(ctx context.Context, userID, id, msg string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE downloads SET status = 'failed', error = $3 WHERE user_id = $1 AND id = $2`, userID, id, msg)
	return err
}

func (s *Store) DeleteDownloadRow(ctx context.Context, userID, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM downloads WHERE user_id = $1 AND id = $2`, userID, id)
	return err
}

func (s *Store) ExpiredDownloads(ctx context.Context, limit int) ([]Download, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+dlCols+` FROM downloads WHERE expires_at < now() ORDER BY expires_at LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Download
	for rows.Next() {
		d, err := scanDownload(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

// FailStaleUploads marks uploads that never completed (browser closed, network died) as failed.
// Returns the affected user ids so they can be notified.
func (s *Store) FailStaleUploads(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		UPDATE downloads SET status = 'failed', error = 'upload interrupted'
		WHERE status = 'uploading' AND created_at < now() - interval '1 hour'
		RETURNING user_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	var users []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		if !seen[u] {
			seen[u] = true
			users = append(users, u)
		}
	}
	return users, rows.Err()
}
package storage

import (
	"database/sql"
	"time"
)

// AuthSession represents one server-side panel login session.
type AuthSession struct {
	ID          int64
	TokenHash   string
	PasswordTag string
	CreatedAt   string
	ExpiresAt   string
}

const authSessionsSchema = `
CREATE TABLE IF NOT EXISTS auth_sessions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	token_hash TEXT NOT NULL UNIQUE,
	password_tag TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	expires_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_auth_sessions_expires ON auth_sessions(expires_at);`

// InsertAuthSession persists a new panel session.
func (s *Store) InsertAuthSession(tokenHash, passwordTag, createdAt, expiresAt string) error {
	_, err := s.db.Exec(
		`INSERT INTO auth_sessions(token_hash, password_tag, created_at, expires_at) VALUES(?, ?, ?, ?)`,
		tokenHash, passwordTag, createdAt, expiresAt,
	)
	return err
}

// GetAuthSessionByTokenHash looks up an active session by SHA-256 token hash.
func (s *Store) GetAuthSessionByTokenHash(tokenHash string) (AuthSession, bool, error) {
	var sess AuthSession
	err := s.db.QueryRow(
		`SELECT id, token_hash, password_tag, created_at, expires_at FROM auth_sessions WHERE token_hash = ?`,
		tokenHash,
	).Scan(&sess.ID, &sess.TokenHash, &sess.PasswordTag, &sess.CreatedAt, &sess.ExpiresAt)
	if err == sql.ErrNoRows {
		return AuthSession{}, false, nil
	}
	if err != nil {
		return AuthSession{}, false, err
	}
	return sess, true, nil
}

// DeleteAuthSessionByTokenHash revokes a single session (logout).
func (s *Store) DeleteAuthSessionByTokenHash(tokenHash string) error {
	_, err := s.db.Exec(`DELETE FROM auth_sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// DeleteAllAuthSessions revokes every panel session (password change/reset).
func (s *Store) DeleteAllAuthSessions() error {
	_, err := s.db.Exec(`DELETE FROM auth_sessions`)
	return err
}

// PruneExpiredAuthSessions removes sessions past their expiry; returns the number of rows removed.
func (s *Store) PruneExpiredAuthSessions(now time.Time) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM auth_sessions WHERE expires_at <= ?`, now.UTC().Format(time.RFC3339))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// CountActiveAuthSessions counts sessions whose expiry is still in the future.
func (s *Store) CountActiveAuthSessions(now time.Time) (int, error) {
	var n int
	err := s.db.QueryRow(
		`SELECT COUNT(*) FROM auth_sessions WHERE expires_at > ?`,
		now.UTC().Format(time.RFC3339),
	).Scan(&n)
	return n, err
}

// DeleteOldestAuthSession removes the oldest still-active session, used to
// enforce the per-user active-session cap.
func (s *Store) DeleteOldestAuthSession(now time.Time) error {
	_, err := s.db.Exec(
		`DELETE FROM auth_sessions WHERE id = (
			SELECT id FROM auth_sessions WHERE expires_at > ? ORDER BY created_at ASC LIMIT 1
		)`,
		now.UTC().Format(time.RFC3339),
	)
	return err
}

package sqlrepo

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"time"
)

// hashSessionToken returns the hex-encoded SHA-256 digest stored as the
// sessions key, never the raw token -- so DB-only access (a backup, a SQL
// injection) yields digests that can't be replayed as a cookie, like a
// password hash can't log in directly.
func hashSessionToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// CreateSession persists a login session so every process sharing this
// database recognizes it, not just the one that issued it. Opportunistically
// deletes expired sessions first, so the table doesn't grow unbounded.
func (r *Repository) CreateSession(ctx context.Context, token string, expiresAt time.Time, role, userID string) error {
	now := time.Now().UTC().Format(crawledAtLayout)
	if _, err := r.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, now); err != nil {
		return fmt.Errorf("pruning expired sessions: %w", err)
	}
	insert := `INSERT INTO sessions (token, expires_at, role, user_id) VALUES (?, ?, ?, ?)`
	if _, err := r.db.ExecContext(ctx, insert, hashSessionToken(token), expiresAt.UTC().Format(crawledAtLayout), role, userID); err != nil {
		return fmt.Errorf("creating session: %w", err)
	}
	return nil
}

// ValidSession reports whether token names an unexpired session and, if
// so, its role and userID. An expired session is deleted as a side effect
// of being found (same lazy cleanup the old in-memory store had).
func (r *Repository) ValidSession(ctx context.Context, token string) (bool, string, string, error) {
	hashed := hashSessionToken(token)
	var expiresAtStr, role, userID string
	err := r.db.QueryRowContext(ctx, `SELECT expires_at, role, user_id FROM sessions WHERE token = ?`, hashed).Scan(&expiresAtStr, &role, &userID)
	if err == sql.ErrNoRows {
		return false, "", "", nil
	}
	if err != nil {
		return false, "", "", fmt.Errorf("loading session: %w", err)
	}
	expiresAt, err := time.Parse(crawledAtLayout, expiresAtStr)
	if err != nil {
		return false, "", "", nil
	}
	if time.Now().After(expiresAt) {
		if _, err := r.db.ExecContext(ctx, `DELETE FROM sessions WHERE token = ?`, hashed); err != nil {
			return false, "", "", fmt.Errorf("deleting expired session: %w", err)
		}
		return false, "", "", nil
	}
	return true, role, userID, nil
}

// RevokeSession deletes a session outright (sign-out), expired or not.
// Deleting a nonexistent token isn't an error -- signing out twice, or of
// an already-expired session, is normal, not a fault.
func (r *Repository) RevokeSession(ctx context.Context, token string) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM sessions WHERE token = ?`, hashSessionToken(token)); err != nil {
		return fmt.Errorf("revoking session: %w", err)
	}
	return nil
}

// RevokeSessionsForUser deletes every session belonging to userID -- the
// admin-demote/admin-delete path's counterpart to RevokeSession. The
// sessions table has no foreign key on user_id (see dialect.go), so this
// is the only thing that kills a now-stale session's old role/identity;
// nothing cascades it automatically on any dialect. Revoking a user with
// no live sessions is not an error.
func (r *Repository) RevokeSessionsForUser(ctx context.Context, userID string) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
		return fmt.Errorf("revoking sessions for user: %w", err)
	}
	return nil
}

package sqlrepo

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

const userColumns = "id, username, password_hash, is_admin, custom_prompt, created_at, updated_at"

// ListUsers lists every regular-user account, ordered by username for a
// stable admin table order (mirrors ListMCPServers ordering by name).
func (r *Repository) ListUsers(ctx context.Context) ([]domain.User, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+userColumns+` FROM users ORDER BY username ASC`)
	if err != nil {
		return nil, fmt.Errorf("querying users: %w", err)
	}
	return collectRows(rows, func(s scanner) (domain.User, error) {
		u, err := scanUser(s)
		if err != nil {
			return domain.User{}, fmt.Errorf("scanning user: %w", err)
		}
		return u, nil
	})
}

// GetUser returns ports.ErrUserNotFound if no row with id exists.
func (r *Repository) GetUser(ctx context.Context, id string) (domain.User, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, id)
	u, err := scanUser(row)
	if err == sql.ErrNoRows {
		return domain.User{}, ports.ErrUserNotFound
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("loading user (%s): %w", id, err)
	}
	return u, nil
}

// GetUserByUsername returns ports.ErrUserNotFound if no row has that
// username -- used by the login path to check a submitted username.
func (r *Repository) GetUserByUsername(ctx context.Context, username string) (domain.User, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE username = ?`, username)
	u, err := scanUser(row)
	if err == sql.ErrNoRows {
		return domain.User{}, ports.ErrUserNotFound
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("loading user by username (%s): %w", username, err)
	}
	return u, nil
}

// CreateUser inserts a new regular-user account, returning
// ports.ErrUsernameTaken if u.Username is taken (UNIQUE at the DB layer --
// see dialect.go's users table -- a real constraint under concurrent
// creates, not a check-then-insert race).
func (r *Repository) CreateUser(ctx context.Context, u domain.User) error {
	insertSQL := `INSERT INTO users (` + userColumns + `) VALUES (?, ?, ?, ?, ?, ?, ?)`
	_, err := r.db.ExecContext(ctx, insertSQL, u.ID, u.Username, u.PasswordHash, u.IsAdmin, u.CustomPrompt,
		u.CreatedAt.UTC().Format(crawledAtLayout), u.UpdatedAt.UTC().Format(crawledAtLayout))
	if err != nil {
		if isUniqueViolationError(err) {
			return ports.ErrUsernameTaken
		}
		return fmt.Errorf("creating user: %w", err)
	}
	return nil
}

// UpdateUser replaces u's stored fields wholesale (ID never changes),
// returning ports.ErrUserNotFound if no row with u.ID exists. Used both
// for an admin password reset and a user's self-service password/prompt
// update -- both load-then-selectively-change (restapi.handleAdminUpdateUser
// / handleAccount).
func (r *Repository) UpdateUser(ctx context.Context, u domain.User) error {
	updateSQL := `UPDATE users SET username = ?, password_hash = ?, is_admin = ?, custom_prompt = ?, updated_at = ? WHERE id = ?`
	res, err := r.db.ExecContext(ctx, updateSQL, u.Username, u.PasswordHash, u.IsAdmin, u.CustomPrompt, u.UpdatedAt.UTC().Format(crawledAtLayout), u.ID)
	if err != nil {
		return fmt.Errorf("updating user (%s): %w", u.ID, err)
	}
	return requireRowsAffected(res, u.ID, ports.ErrUserNotFound)
}

// DeleteUser returns ports.ErrUserNotFound if no row with id exists.
// user_mcp_servers, uploaded_files, and chats all declare user_id
// REFERENCES users(id) ON DELETE CASCADE (see dialect.go), but this
// package never runs "PRAGMA foreign_keys = ON" for SQLite (the
// default local/CI dialect), so SQLite never enforces that cascade --
// only Postgres does (confirmed -- rows silently survived user deletion
// under sqlite without this). Explicit delete, in a transaction, keeps
// behavior identical across dialects -- same pattern as DeleteChat's own
// doc comment for uploaded_files. user_mcp_servers and uploaded_files are
// deleted directly by user_id (not via DeleteUserMCPServer/DeleteChat) so
// there's a single cleanup path here rather than two slightly different
// ones that could drift; the explicit deletes are harmless redundant
// no-ops on Postgres, where the FK cascade already handles them.
func (r *Repository) DeleteUser(ctx context.Context, id string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("beginning user delete transaction: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM user_mcp_servers WHERE user_id = ?`, id); err != nil {
		return fmt.Errorf("deleting user mcp servers for user (%s): %w", id, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM uploaded_files WHERE user_id = ?`, id); err != nil {
		return fmt.Errorf("deleting uploaded files for user (%s): %w", id, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM chats WHERE user_id = ?`, id); err != nil {
		return fmt.Errorf("deleting chats for user (%s): %w", id, err)
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("deleting user (%s): %w", id, err)
	}
	if err := requireRowsAffected(res, id, ports.ErrUserNotFound); err != nil {
		return err
	}
	return tx.Commit()
}

func scanUser(row scanner) (domain.User, error) {
	var u domain.User
	var createdAt, updatedAt string
	if err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.IsAdmin, &u.CustomPrompt, &createdAt, &updatedAt); err != nil {
		return domain.User{}, err
	}
	u.CreatedAt = parseCrawledAt(createdAt)
	u.UpdatedAt = parseCrawledAt(updatedAt)
	return u, nil
}

// isUniqueViolationError reports whether err is a unique-constraint
// violation on an INSERT, across all three dialects -- distinct from
// isAlreadyExistsError's benign migration race on CREATE TABLE/INDEX; this
// is a genuine conflict (CreateUser's username UNIQUE) that should surface
// as ports.ErrUsernameTaken, not a 500. Only ever called with non-nil err,
// so no nil check here.
func isUniqueViolationError(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") || // SQLite
		strings.Contains(msg, "duplicate key value violates unique constraint") || // Postgres
		strings.Contains(msg, "Duplicate entry") // MySQL
}

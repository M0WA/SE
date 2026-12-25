package sqlrepo

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

const chatColumns = "id, user_id, title, agent_id, history, thinking, sampling, created_at, updated_at, last_token_usage, web_search, tool_settings"

// ListChats lists ownerUserID's own pinned chats, most recently updated
// first -- the set reloaded automatically on the chat page.
func (r *Repository) ListChats(ctx context.Context, ownerUserID string) ([]domain.PersistedChat, error) {
	query := `SELECT ` + chatColumns + ` FROM chats WHERE user_id = ? ORDER BY updated_at DESC`
	rows, err := r.db.QueryContext(ctx, query, ownerUserID)
	if err != nil {
		return nil, fmt.Errorf("querying chats: %w", err)
	}
	return collectRows(rows, func(s scanner) (domain.PersistedChat, error) {
		c, err := scanChat(s)
		if err != nil {
			return domain.PersistedChat{}, fmt.Errorf("scanning chat: %w", err)
		}
		return c, nil
	})
}

// Every history write below (CreateChat, UpdateChat, SetChatHistory,
// AppendChatMessageIfHistoryUnchanged) passes the history through
// domain.SanitizeHistoryExtras, so the display-only thinking/tool-result
// extras on assistant messages are bounded (and dropped from any other role)
// whichever caller wrote them; the history column is TEXT (SQLite/Postgres) or
// LONGTEXT (MySQL), so only these limits bound it.

// CreateChat inserts a new pinned chat, minting its ID (see randomChatID)
// and CreatedAt/UpdatedAt itself -- the caller never picks any of these.
// last_token_usage is always written as NULL here -- a chat being created
// never carries a fresh server-computed token usage yet.
func (r *Repository) CreateChat(ctx context.Context, c domain.PersistedChat) (domain.PersistedChat, error) {
	history, err := json.Marshal(domain.SanitizeHistoryExtras(c.History))
	if err != nil {
		return domain.PersistedChat{}, fmt.Errorf("encoding history: %w", err)
	}
	now := time.Now()
	c.ID = randomChatID()
	c.CreatedAt, c.UpdatedAt = now, now
	sampling, err := encodeChatSampling(c.Sampling)
	if err != nil {
		return domain.PersistedChat{}, err
	}
	toolSettings, err := encodeChatToolSettings(c.ToolSettings)
	if err != nil {
		return domain.PersistedChat{}, err
	}
	insertSQL := `INSERT INTO chats (id, user_id, title, agent_id, history, thinking, sampling, created_at, updated_at, last_token_usage, web_search, tool_settings) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	if _, err := r.db.ExecContext(ctx, insertSQL, c.ID, c.OwnerUserID, c.Title, c.AgentID, string(history),
		nullBool(c.Thinking), sampling,
		now.UTC().Format(crawledAtLayout), now.UTC().Format(crawledAtLayout), sql.NullString{}, c.WebSearch, toolSettings); err != nil {
		return domain.PersistedChat{}, fmt.Errorf("creating chat: %w", err)
	}
	return c, nil
}

// UpdateChat replaces c's editable fields (Title/AgentID/History/Thinking/Sampling) and
// bumps UpdatedAt to now -- ports.ErrChatNotFound if no chat with
// (c.OwnerUserID, c.ID) exists. last_token_usage is always reset to NULL
// here, same as CreateChat -- a full replace of the editable fields from
// the client never carries a fresh server-computed token usage either.
func (r *Repository) UpdateChat(ctx context.Context, c domain.PersistedChat) error {
	history, err := json.Marshal(domain.SanitizeHistoryExtras(c.History))
	if err != nil {
		return fmt.Errorf("encoding history: %w", err)
	}
	sampling, err := encodeChatSampling(c.Sampling)
	if err != nil {
		return err
	}
	toolSettings, err := encodeChatToolSettings(c.ToolSettings)
	if err != nil {
		return err
	}
	updateSQL := `UPDATE chats SET title = ?, agent_id = ?, history = ?, thinking = ?, sampling = ?, updated_at = ?, last_token_usage = ?, web_search = ?, tool_settings = ? WHERE id = ? AND user_id = ?`
	res, err := r.db.ExecContext(ctx, updateSQL, c.Title, c.AgentID, string(history), nullBool(c.Thinking), sampling, time.Now().UTC().Format(crawledAtLayout), sql.NullString{}, c.WebSearch, toolSettings, c.ID, c.OwnerUserID)
	if err != nil {
		return fmt.Errorf("updating chat (%s): %w", c.ID, err)
	}
	return requireRowsAffected(res, c.ID, ports.ErrChatNotFound)
}

// DeleteChat returns ports.ErrChatNotFound if no chat with (ownerUserID,
// id) exists. Deletes every attached file FIRST, in the same transaction,
// rather than relying on uploaded_files.chat_id's ON DELETE CASCADE:
// SQLite only enforces foreign keys with "PRAGMA foreign_keys = ON", which
// this package never sets (confirmed -- files silently survived chat
// deletion under sqlite without this, while Postgres cascaded correctly).
// Explicit delete keeps behavior identical across dialects.
func (r *Repository) DeleteChat(ctx context.Context, ownerUserID, id string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("beginning chat delete transaction: %w", err)
	}
	defer tx.Rollback()

	deleteFilesSQL := `DELETE FROM uploaded_files WHERE user_id = ? AND chat_id = ?`
	if _, err := tx.ExecContext(ctx, deleteFilesSQL, ownerUserID, id); err != nil {
		return fmt.Errorf("deleting files for chat (%s): %w", id, err)
	}
	deleteChatSQL := `DELETE FROM chats WHERE user_id = ? AND id = ?`
	res, err := tx.ExecContext(ctx, deleteChatSQL, ownerUserID, id)
	if err != nil {
		return fmt.Errorf("deleting chat (%s): %w", id, err)
	}
	if err := requireRowsAffected(res, id, ports.ErrChatNotFound); err != nil {
		return err
	}
	return tx.Commit()
}

func scanChat(row scanner) (domain.PersistedChat, error) {
	var c domain.PersistedChat
	var history, sampling, lastTokenUsage, toolSettings sql.NullString
	var thinking sql.NullBool
	var createdAt, updatedAt string
	if err := row.Scan(&c.ID, &c.OwnerUserID, &c.Title, &c.AgentID, &history, &thinking, &sampling, &createdAt, &updatedAt, &lastTokenUsage, &c.WebSearch, &toolSettings); err != nil {
		return domain.PersistedChat{}, err
	}
	if history.Valid && history.String != "" {
		if err := json.Unmarshal([]byte(history.String), &c.History); err != nil {
			return domain.PersistedChat{}, fmt.Errorf("decoding history: %w", err)
		}
	}
	if thinking.Valid {
		v := thinking.Bool
		c.Thinking = &v
	}
	// An unparsable stored sampling value is treated as unset (and logged),
	// never a reason to fail listing every chat the user has.
	if sampling.Valid && sampling.String != "" {
		if err := json.Unmarshal([]byte(sampling.String), &c.Sampling); err != nil {
			log.Printf("chats: ignoring unparsable sampling for chat %s: %v", c.ID, err)
			c.Sampling = domain.ChatSampling{}
		}
	}
	// An unparsable stored last_token_usage value is treated as unset (and
	// logged), never a reason to fail listing every chat the user has --
	// same tolerance as sampling above.
	if lastTokenUsage.Valid && lastTokenUsage.String != "" {
		var tu domain.ChatTokenUsage
		if err := json.Unmarshal([]byte(lastTokenUsage.String), &tu); err != nil {
			log.Printf("chats: ignoring unparsable last_token_usage for chat %s: %v", c.ID, err)
		} else {
			c.LastTokenUsage = &tu
		}
	}
	// An unparsable stored tool_settings value is treated as unset (and
	// logged), same tolerance as sampling/last_token_usage above -- every
	// tool simply falls back to its implicit fully-enabled default.
	if toolSettings.Valid && toolSettings.String != "" {
		if err := json.Unmarshal([]byte(toolSettings.String), &c.ToolSettings); err != nil {
			log.Printf("chats: ignoring unparsable tool_settings for chat %s: %v", c.ID, err)
			c.ToolSettings = nil
		}
	}
	c.CreatedAt = parseCrawledAt(createdAt)
	c.UpdatedAt = parseCrawledAt(updatedAt)
	return c, nil
}

// nullBool maps a nil *bool to SQL NULL ("follow the model default").
func nullBool(v *bool) sql.NullBool {
	if v == nil {
		return sql.NullBool{}
	}
	return sql.NullBool{Bool: *v, Valid: true}
}

// encodeChatSampling is the chats.sampling column value: NULL when no
// override is set, else the JSON of domain.ChatSampling (nil fields omitted).
func encodeChatSampling(s domain.ChatSampling) (sql.NullString, error) {
	if s.IsZero() {
		return sql.NullString{}, nil
	}
	b, err := json.Marshal(s)
	if err != nil {
		return sql.NullString{}, fmt.Errorf("encoding sampling: %w", err)
	}
	return sql.NullString{String: string(b), Valid: true}, nil
}

// encodeChatToolSettings is the chats.tool_settings column value: NULL
// when settings is nil/empty (every tool stays at its implicit
// fully-enabled default, nothing worth persisting), else the JSON of
// settings -- same NULL-when-unset convention as encodeChatSampling.
func encodeChatToolSettings(settings map[string]domain.ChatToolSetting) (sql.NullString, error) {
	if len(settings) == 0 {
		return sql.NullString{}, nil
	}
	b, err := json.Marshal(settings)
	if err != nil {
		return sql.NullString{}, fmt.Errorf("encoding tool settings: %w", err)
	}
	return sql.NullString{String: string(b), Valid: true}, nil
}

// GetChat returns one of ownerUserID's own pinned chats, or
// ports.ErrChatNotFound.
func (r *Repository) GetChat(ctx context.Context, ownerUserID, id string) (domain.PersistedChat, error) {
	query := `SELECT ` + chatColumns + ` FROM chats WHERE id = ? AND user_id = ?`
	c, err := scanChat(r.db.QueryRowContext(ctx, query, id, ownerUserID))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.PersistedChat{}, ports.ErrChatNotFound
	}
	if err != nil {
		return domain.PersistedChat{}, fmt.Errorf("querying chat (%s): %w", id, err)
	}
	return c, nil
}

// SetChatHistory replaces only the history (and bumps updated_at) --
// title/agent/thinking/sampling are left alone.
func (r *Repository) SetChatHistory(ctx context.Context, ownerUserID, id string, history []domain.ChatMessage) error {
	encoded, err := json.Marshal(domain.SanitizeHistoryExtras(history))
	if err != nil {
		return fmt.Errorf("encoding history: %w", err)
	}
	updateSQL := `UPDATE chats SET history = ?, updated_at = ? WHERE id = ? AND user_id = ?`
	res, err := r.db.ExecContext(ctx, updateSQL, string(encoded), time.Now().UTC().Format(crawledAtLayout), id, ownerUserID)
	if err != nil {
		return fmt.Errorf("setting chat history (%s): %w", id, err)
	}
	return requireRowsAffected(res, id, ports.ErrChatNotFound)
}

// AppendChatMessageIfHistoryUnchanged is a compare-and-set append: it reads
// the stored history text, appends msg only when the decoded history still
// ends where expected does (same length, same last role+content), and writes
// back with the exact old text in the WHERE clause so a concurrent writer
// makes this a no-op (applied=false) instead of a lost update. The exact-text
// comparison keeps it dialect-neutral (no FOR UPDATE / transaction needed).
// tokenUsage is written to last_token_usage in the same UPDATE, so it lands
// atomically with the history append.
func (r *Repository) AppendChatMessageIfHistoryUnchanged(ctx context.Context, ownerUserID, id string, expected []domain.ChatMessage, msg domain.ChatMessage, tokenUsage domain.ChatTokenUsage) (bool, error) {
	selectSQL := `SELECT history FROM chats WHERE id = ? AND user_id = ?`
	var oldText sql.NullString
	if err := r.db.QueryRowContext(ctx, selectSQL, id, ownerUserID).Scan(&oldText); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, ports.ErrChatNotFound
		}
		return false, fmt.Errorf("reading chat history (%s): %w", id, err)
	}
	var stored []domain.ChatMessage
	if oldText.Valid && oldText.String != "" {
		if err := json.Unmarshal([]byte(oldText.String), &stored); err != nil {
			return false, fmt.Errorf("decoding history: %w", err)
		}
	}
	if len(expected) == 0 || len(stored) != len(expected) {
		return false, nil
	}
	if last, want := stored[len(stored)-1], expected[len(expected)-1]; last.Role != want.Role || last.Content != want.Content {
		return false, nil
	}
	encoded, err := json.Marshal(domain.SanitizeHistoryExtras(append(stored, msg)))
	if err != nil {
		return false, fmt.Errorf("encoding history: %w", err)
	}
	encodedTokenUsage, err := json.Marshal(tokenUsage)
	if err != nil {
		return false, fmt.Errorf("encoding token usage: %w", err)
	}
	updateSQL := `UPDATE chats SET history = ?, updated_at = ?, last_token_usage = ? WHERE id = ? AND user_id = ? AND history = ?`
	res, err := r.db.ExecContext(ctx, updateSQL, string(encoded), time.Now().UTC().Format(crawledAtLayout), string(encodedTokenUsage), id, ownerUserID, oldText.String)
	if err != nil {
		return false, fmt.Errorf("appending chat message (%s): %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("appending chat message (%s): %w", id, err)
	}
	return n > 0, nil
}

// randomChatID returns a 16-byte hex-encoded random token -- unguessable,
// since chat IDs appear directly in /account/api/chats/{id} URLs (see
// randomFileID's doc comment).
func randomChatID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand.Read practically never fails; a timestamp fallback
		// keeps IDs unique enough in that case rather than panicking a
		// chat creation (same tolerance randomFileID/dockersandbox.randomHex apply).
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

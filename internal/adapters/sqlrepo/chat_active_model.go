package sqlrepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"searchengine/internal/domain"
)

// chatActiveModelRowID is the fixed sentinel row id chat_active_model's
// single row always uses -- same reasoning as chatVisionRowID.
const chatActiveModelRowID = "default"

const chatActiveModelColumns = "model_id, target_id, switching_since, last_error, last_error_at, updated_at"

// GetActiveChatModel returns the single active-chat-model row, or the zero
// value (and a nil error) when none has been written yet.
func (r *Repository) GetActiveChatModel(ctx context.Context) (domain.ActiveChatModel, error) {
	query := r.ph(`SELECT `+chatActiveModelColumns+` FROM chat_active_model WHERE id = %s`, 1)
	var a domain.ActiveChatModel
	var since, errAt, updatedAt string
	err := r.db.QueryRowContext(ctx, query, chatActiveModelRowID).Scan(
		&a.ModelID, &a.TargetID, &since, &a.LastError, &errAt, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.ActiveChatModel{}, nil
	}
	if err != nil {
		return domain.ActiveChatModel{}, fmt.Errorf("querying active chat model: %w", err)
	}
	a.SwitchingSince = parseCrawledAt(since)
	a.LastErrorAt = parseCrawledAt(errAt)
	a.UpdatedAt = parseCrawledAt(updatedAt)
	return a, nil
}

// SetActiveChatModel upserts the single chat_active_model sentinel row. A
// zero time is stored as "" (parseCrawledAt reads it back as the zero time).
func (r *Repository) SetActiveChatModel(ctx context.Context, a domain.ActiveChatModel) error {
	_, err := r.db.ExecContext(ctx, r.dialect.UpsertActiveChatModelSQL(),
		chatActiveModelRowID, a.ModelID, a.TargetID, formatOptionalTime(a.SwitchingSince),
		a.LastError, formatOptionalTime(a.LastErrorAt), formatOptionalTime(a.UpdatedAt))
	if err != nil {
		return fmt.Errorf("setting active chat model: %w", err)
	}
	return nil
}

func formatOptionalTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(crawledAtLayout)
}

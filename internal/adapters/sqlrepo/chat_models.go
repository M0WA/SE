package sqlrepo

import (
	"context"
	"fmt"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

const chatModelColumns = "id, name, model, enabled, sort_order"

// ListChatModels lists every chat model row, ordered by position then name.
func (r *Repository) ListChatModels(ctx context.Context) ([]domain.ChatModel, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+chatModelColumns+` FROM chat_models ORDER BY sort_order ASC, name ASC`)
	if err != nil {
		return nil, fmt.Errorf("querying chat models: %w", err)
	}
	defer rows.Close()

	var out []domain.ChatModel
	for rows.Next() {
		var m domain.ChatModel
		if err := rows.Scan(&m.ID, &m.Name, &m.Model, &m.Enabled, &m.Position); err != nil {
			return nil, fmt.Errorf("scanning chat model: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// CreateChatModel inserts a new chat model row.
func (r *Repository) CreateChatModel(ctx context.Context, m domain.ChatModel) error {
	insertSQL := r.ph(`INSERT INTO chat_models (`+chatModelColumns+`) VALUES (%s, %s, %s, %s, %s)`, 1, 2, 3, 4, 5)
	if _, err := r.db.ExecContext(ctx, insertSQL, m.ID, m.Name, m.Model, m.Enabled, m.Position); err != nil {
		return fmt.Errorf("creating chat model: %w", err)
	}
	return nil
}

// UpdateChatModel replaces m's editable fields, returning
// ports.ErrChatModelNotFound if no row with m.ID exists.
func (r *Repository) UpdateChatModel(ctx context.Context, m domain.ChatModel) error {
	updateSQL := r.ph(`UPDATE chat_models SET name = %s, model = %s, enabled = %s, sort_order = %s WHERE id = %s`, 1, 2, 3, 4, 5)
	res, err := r.db.ExecContext(ctx, updateSQL, m.Name, m.Model, m.Enabled, m.Position, m.ID)
	if err != nil {
		return fmt.Errorf("updating chat model (%s): %w", m.ID, err)
	}
	return requireRowsAffected(res, m.ID, ports.ErrChatModelNotFound)
}

// DeleteChatModel returns ports.ErrChatModelNotFound if no row with id exists.
func (r *Repository) DeleteChatModel(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, r.ph(`DELETE FROM chat_models WHERE id = %s`, 1), id)
	if err != nil {
		return fmt.Errorf("deleting chat model (%s): %w", id, err)
	}
	return requireRowsAffected(res, id, ports.ErrChatModelNotFound)
}

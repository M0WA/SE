package sqlrepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"searchengine/internal/domain"
	"searchengine/internal/ports"
)

const chatModelColumns = "id, name, model, enabled, sort_order, is_default, base_url, api_key, web_search_enabled, web_search_base_url, web_search_result_count, system_prompt, default_agent_id, max_context_tokens, completion_timeout_seconds, system_prompt_addition, temperature, top_p, top_k, max_output_tokens, thinking_supported, thinking_default"

// nullFloat/nullInt turn an unset (nil) sampling value into SQL NULL, never 0:
// an explicit 0 (temperature 0, top_k 0) is a real value distinct from unset.
func nullFloat(v *float64) sql.NullFloat64 {
	if v == nil {
		return sql.NullFloat64{}
	}
	return sql.NullFloat64{Float64: *v, Valid: true}
}

func nullInt(v *int) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(*v), Valid: true}
}

// scanSampling is the inverse of nullFloat/nullInt for one scanned row.
func scanSampling(temperature, topP sql.NullFloat64, topK, maxOutput sql.NullInt64) domain.ChatSampling {
	var out domain.ChatSampling
	if temperature.Valid {
		v := temperature.Float64
		out.Temperature = &v
	}
	if topP.Valid {
		v := topP.Float64
		out.TopP = &v
	}
	if topK.Valid {
		v := int(topK.Int64)
		out.TopK = &v
	}
	if maxOutput.Valid {
		v := int(maxOutput.Int64)
		out.MaxOutputTokens = &v
	}
	return out
}

// ListChatModels lists every chat model row, ordered by position then name.
func (r *Repository) ListChatModels(ctx context.Context) ([]domain.ChatModel, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+chatModelColumns+` FROM chat_models ORDER BY sort_order ASC, name ASC`)
	if err != nil {
		return nil, fmt.Errorf("querying chat models: %w", err)
	}
	return collectRows(rows, scanChatModel)
}

// GetDefaultChatModel returns the one row with is_default = true, or
// ports.ErrNoDefaultChatModel if none is flagged yet (see that error's own
// doc comment for why this is a normal state, not a bug). A dedicated query
// rather than ListChatModels+filter -- see ports.ChatModelStore's own doc
// comment on GetDefaultChatModel for why.
func (r *Repository) GetDefaultChatModel(ctx context.Context) (domain.ChatModel, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+chatModelColumns+` FROM chat_models WHERE is_default = ?`, true)
	m, err := scanChatModel(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.ChatModel{}, ports.ErrNoDefaultChatModel
	}
	if err != nil {
		return domain.ChatModel{}, fmt.Errorf("querying default chat model: %w", err)
	}
	return m, nil
}

// scanChatModel scans one chatModelColumns-shaped row (a *sql.Row or one
// *sql.Rows row via the scanner interface) into a domain.ChatModel.
func scanChatModel(row scanner) (domain.ChatModel, error) {
	var m domain.ChatModel
	var temperature, topP sql.NullFloat64
	var topK, maxOutput sql.NullInt64
	if err := row.Scan(&m.ID, &m.Name, &m.Model, &m.Enabled, &m.Position,
		&m.IsDefault, &m.BaseURL, &m.APIKey, &m.WebSearchEnabled, &m.WebSearchBaseURL, &m.WebSearchResultCount,
		&m.SystemPrompt, &m.DefaultAgentID,
		&m.MaxContextTokens, &m.CompletionTimeoutSeconds, &m.SystemPromptAddition,
		&temperature, &topP, &topK, &maxOutput, &m.ThinkingSupported, &m.ThinkingDefault); err != nil {
		return domain.ChatModel{}, err
	}
	m.Sampling = scanSampling(temperature, topP, topK, maxOutput)
	return m, nil
}

// CreateChatModel inserts a new chat model row.
func (r *Repository) CreateChatModel(ctx context.Context, m domain.ChatModel) error {
	insertSQL := `INSERT INTO chat_models (` + chatModelColumns + `) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	if _, err := r.db.ExecContext(ctx, insertSQL, m.ID, m.Name, m.Model, m.Enabled, m.Position,
		m.IsDefault, m.BaseURL, m.APIKey, m.WebSearchEnabled, m.WebSearchBaseURL, m.WebSearchResultCount,
		m.SystemPrompt, m.DefaultAgentID,
		m.MaxContextTokens, m.CompletionTimeoutSeconds, m.SystemPromptAddition,
		nullFloat(m.Sampling.Temperature), nullFloat(m.Sampling.TopP),
		nullInt(m.Sampling.TopK), nullInt(m.Sampling.MaxOutputTokens),
		m.ThinkingSupported, m.ThinkingDefault); err != nil {
		return fmt.Errorf("creating chat model: %w", err)
	}
	return nil
}

// UpdateChatModel replaces m's editable fields, returning
// ports.ErrChatModelNotFound if no row with m.ID exists.
func (r *Repository) UpdateChatModel(ctx context.Context, m domain.ChatModel) error {
	updateSQL := `UPDATE chat_models SET name = ?, model = ?, enabled = ?, sort_order = ?, is_default = ?, base_url = ?, api_key = ?, web_search_enabled = ?, web_search_base_url = ?, web_search_result_count = ?, system_prompt = ?, default_agent_id = ?, max_context_tokens = ?, completion_timeout_seconds = ?, system_prompt_addition = ?, temperature = ?, top_p = ?, top_k = ?, max_output_tokens = ?, thinking_supported = ?, thinking_default = ? WHERE id = ?`
	res, err := r.db.ExecContext(ctx, updateSQL, m.Name, m.Model, m.Enabled, m.Position,
		m.IsDefault, m.BaseURL, m.APIKey, m.WebSearchEnabled, m.WebSearchBaseURL, m.WebSearchResultCount,
		m.SystemPrompt, m.DefaultAgentID,
		m.MaxContextTokens, m.CompletionTimeoutSeconds, m.SystemPromptAddition,
		nullFloat(m.Sampling.Temperature), nullFloat(m.Sampling.TopP),
		nullInt(m.Sampling.TopK), nullInt(m.Sampling.MaxOutputTokens),
		m.ThinkingSupported, m.ThinkingDefault, m.ID)
	if err != nil {
		return fmt.Errorf("updating chat model (%s): %w", m.ID, err)
	}
	return requireRowsAffected(res, m.ID, ports.ErrChatModelNotFound)
}

// DeleteChatModel returns ports.ErrChatModelNotFound if no row with id exists.
func (r *Repository) DeleteChatModel(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM chat_models WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("deleting chat model (%s): %w", id, err)
	}
	return requireRowsAffected(res, id, ports.ErrChatModelNotFound)
}

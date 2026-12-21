package domain

import "time"

// PersistedChat is one chat conversation a user has pinned to persist --
// unlike an ordinary session-only chat tab, its full history is saved
// server-side and reloaded automatically. Scoped to OwnerUserID. Only a
// pinned chat may have files attached (UploadedFile.ChatID); deleting it
// cascades to delete those files.
type PersistedChat struct {
	ID          string
	OwnerUserID string
	Title       string
	AgentID     string
	History     []ChatMessage
	// Thinking is the chat's own thinking-toggle value; nil follows the
	// active model's default. Sampling holds the chat's own sampling
	// overrides (unset fields follow the model).
	Thinking  *bool
	Sampling  ChatSampling
	CreatedAt time.Time
	UpdatedAt time.Time
}

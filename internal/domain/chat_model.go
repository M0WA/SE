package domain

// ChatModel is one entry in the admin-configured allow-list of upstream chat
// model ids a user may pick per chat turn. All entries share the single
// ChatEndpoint's BaseURL/APIKey; only the model id sent upstream differs.
type ChatModel struct {
	ID      string
	Name    string // display label, shown in the chat model picker
	Model   string // upstream model id sent to the chat backend; unique among rows
	Enabled bool
	// Position orders the list ascending (ties broken by Name).
	Position int
}

// NewChatModelID derives an ID from a display name like NewAgentID does,
// appending the shortest numeric suffix that avoids colliding with existing.
func NewChatModelID(name string, existing map[string]bool) string {
	return mintSlugID(name, existing, "model")
}

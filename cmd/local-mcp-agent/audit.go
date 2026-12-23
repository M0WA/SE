package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// AuditEntry is one logged tool execution -- the audit trail required
// independent of whatever the systemd journal captures, since the journal
// has no retention/format guarantee an operator can rely on for "what did
// this agent actually run on my machine".
type AuditEntry struct {
	Time   time.Time      `json:"time"`
	JobID  string         `json:"job_id,omitempty"`
	Tool   string         `json:"tool"`
	Args   map[string]any `json:"args,omitempty"`
	Status string         `json:"status"` // "executed", "error", "rejected" (e.g. a path outside the allowlist)
	Detail string         `json:"detail,omitempty"`
}

// AuditLogger appends one JSON line per AuditEntry to a local file,
// independent of the systemd journal. Safe for concurrent use.
type AuditLogger struct {
	mu sync.Mutex
	f  *os.File
}

// NewAuditLogger opens (creating if needed) the audit log file at path,
// mode 0600, append-only.
func NewAuditLogger(path string) (*AuditLogger, error) {
	if path == "" {
		return nil, fmt.Errorf("no audit log file path configured")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, fmt.Errorf("creating audit log directory: %w", err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening audit log file %s: %w", path, err)
	}
	return &AuditLogger{f: f}, nil
}

// Log appends entry as one JSON line, stamping Time with the current time
// (any value the caller set is overwritten, so every entry's timestamp is
// this call's own, not whenever the caller happened to construct the
// struct).
func (a *AuditLogger) Log(entry AuditEntry) {
	entry.Time = time.Now().UTC()
	line, err := json.Marshal(entry)
	if err != nil {
		// json.Marshal on this plain struct (string/map[string]any/time.Time
		// fields) cannot actually fail in practice -- handled anyway rather
		// than silently dropping the audit record.
		line = []byte(fmt.Sprintf(`{"time":%q,"tool":%q,"status":"error","detail":"marshaling audit entry: %s"}`,
			entry.Time.Format(time.RFC3339), entry.Tool, err))
	}
	line = append(line, '\n')

	a.mu.Lock()
	defer a.mu.Unlock()
	// A write failure here has nowhere safe to go (this is the audit log
	// itself) -- the tool execution it describes already completed
	// regardless, so it's deliberately not propagated as an error to the
	// caller.
	_, _ = a.f.Write(line)
}

// Close closes the underlying file.
func (a *AuditLogger) Close() error {
	return a.f.Close()
}

package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuditLoggerLogsOneJSONLinePerEntry(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "audit.log")

	logger, err := NewAuditLogger(path)
	if err != nil {
		t.Fatalf("NewAuditLogger: %v", err)
	}
	logger.Log(AuditEntry{Tool: "run_shell", Args: map[string]any{"command": "ls"}, Status: "executed"})
	logger.Log(AuditEntry{Tool: "read_file", Status: "denied", Detail: "nope"})
	if err := logger.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("audit log mode = %o, want 0600", perm)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading audit log: %v", err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2:\n%s", len(lines), data)
	}
	var first AuditEntry
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("unmarshaling first line: %v", err)
	}
	if first.Tool != "run_shell" || first.Status != "executed" {
		t.Errorf("first entry = %+v", first)
	}
	if first.Time.IsZero() {
		t.Error("expected Log to stamp a non-zero Time")
	}
}

func TestAuditLoggerAppends(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")

	l1, err := NewAuditLogger(path)
	if err != nil {
		t.Fatalf("NewAuditLogger: %v", err)
	}
	l1.Log(AuditEntry{Tool: "a", Status: "executed"})
	l1.Close()

	l2, err := NewAuditLogger(path)
	if err != nil {
		t.Fatalf("NewAuditLogger (reopen): %v", err)
	}
	l2.Log(AuditEntry{Tool: "b", Status: "executed"})
	l2.Close()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2 (append, not truncate):\n%s", len(lines), data)
	}
}

func TestNewAuditLoggerEmptyPath(t *testing.T) {
	if _, err := NewAuditLogger(""); err == nil {
		t.Fatal("expected error for empty audit log path")
	}
}

func TestNewAuditLoggerBadDir(t *testing.T) {
	dir := t.TempDir()
	// A file where a directory component is expected makes MkdirAll fail.
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := NewAuditLogger(filepath.Join(blocker, "audit.log"))
	if err == nil {
		t.Fatal("expected error when the audit log's directory can't be created")
	}
}

func TestNewAuditLoggerPathIsADirectory(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "audit.log")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	// The parent directory exists (MkdirAll succeeds trivially), but
	// opening the path itself for writing fails because it's a directory.
	if _, err := NewAuditLogger(sub); err == nil {
		t.Fatal("expected error opening a path that is actually a directory")
	}
}

func TestAuditLoggerMarshalFailureFallsBackToPlainLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	logger, err := NewAuditLogger(path)
	if err != nil {
		t.Fatalf("NewAuditLogger: %v", err)
	}
	defer logger.Close()

	// A NaN in Args (map[string]any, so nothing stops it being put there)
	// makes json.Marshal fail -- exercising Log's own fallback encoding
	// rather than silently dropping the audit record.
	logger.Log(AuditEntry{Tool: "run_shell", Args: map[string]any{"bad": math.NaN()}, Status: "error"})

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "marshaling audit entry") {
		t.Errorf("expected the fallback line to mention the marshal failure, got %q", data)
	}
}

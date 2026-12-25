package mcpshared_test

import (
	"errors"
	"testing"

	"searchengine/internal/adapters/mcpshared"
)

func TestToolResult_Success(t *testing.T) {
	result, data, err := mcpshared.ToolResult("hello", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if data != nil {
		t.Errorf("expected nil data, got %+v", data)
	}
	if result.IsError {
		t.Errorf("expected IsError false, got true")
	}
	if len(result.Content) != 1 {
		t.Fatalf("expected one content block, got %d", len(result.Content))
	}
}

func TestToolResult_Error(t *testing.T) {
	result, data, err := mcpshared.ToolResult("", errors.New("boom"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if data != nil {
		t.Errorf("expected nil data, got %+v", data)
	}
	if !result.IsError {
		t.Errorf("expected IsError true, got false")
	}
}

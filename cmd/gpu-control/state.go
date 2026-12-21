package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// stateStore persists the selected chat model id across restarts and
// chat<->vision switches. Load returns "" with no error when nothing has
// been saved yet.
type stateStore interface {
	Load() (string, error)
	Save(id string) error
}

type stateFile struct {
	ChatModel string `json:"chat_model"`
}

// fileStateStore keeps the state as {"chat_model":"<id>"} at path,
// written atomically with mode 0600.
type fileStateStore struct {
	path string
}

func (f fileStateStore) Load() (string, error) {
	data, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var sf stateFile
	if err := json.Unmarshal(data, &sf); err != nil {
		return "", fmt.Errorf("parsing %s: %w", f.path, err)
	}
	return sf.ChatModel, nil
}

func (f fileStateStore) Save(id string) error {
	data, _ := json.Marshal(stateFile{ChatModel: id}) // a struct of one string cannot fail
	dir := filepath.Dir(f.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".state-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	err = writeAndClose(tmp, data)
	if err == nil {
		err = os.Rename(tmpName, f.path)
	}
	if err != nil {
		_ = os.Remove(tmpName)
	}
	return err
}

func writeAndClose(f *os.File, data []byte) error {
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// parseChatModels parses "id=unit,id2=unit2". Whitespace is trimmed and
// blank segments skipped. An empty id or unit, a missing "=", a duplicate
// id or an invalid unit name is an error.
func parseChatModels(s string) ([]ChatModelEntry, error) {
	var out []ChatModelEntry
	seen := map[string]bool{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		i := strings.LastIndex(part, "=")
		if i < 0 {
			return nil, fmt.Errorf("chat model %q: want id=unit.service", part)
		}
		id, unit := strings.TrimSpace(part[:i]), strings.TrimSpace(part[i+1:])
		if id == "" || unit == "" {
			return nil, fmt.Errorf("chat model %q: empty id or unit", part)
		}
		if !validUnitName(unit) {
			return nil, fmt.Errorf("chat model %q: invalid unit name %q", id, unit)
		}
		if seen[id] {
			return nil, fmt.Errorf("duplicate chat model id %q", id)
		}
		seen[id] = true
		out = append(out, ChatModelEntry{ID: id, Unit: unit})
	}
	return out, nil
}

func validUnitName(u string) bool {
	return strings.HasSuffix(u, ".service") &&
		!strings.HasPrefix(u, "-") &&
		!strings.ContainsAny(u, "/ \t") &&
		!strings.Contains(u, "..")
}

// buildRegistry assembles the chat model registry from the two env
// values: empty/empty means switching is not configured (nil registry);
// models without a default is an error; otherwise the default id maps to
// the built-in vllm-chat unit and comes first.
func buildRegistry(models, defaultID string) ([]ChatModelEntry, error) {
	defaultID = strings.TrimSpace(defaultID)
	parsed, err := parseChatModels(models)
	if err != nil {
		return nil, err
	}
	if defaultID == "" {
		if len(parsed) > 0 {
			return nil, errors.New("GPU_CONTROL_CHAT_MODELS is set but GPU_CONTROL_DEFAULT_CHAT_MODEL is empty")
		}
		return nil, nil
	}
	reg := []ChatModelEntry{{ID: defaultID, Unit: chatUnit}}
	for _, e := range parsed {
		if e.ID == defaultID {
			return nil, fmt.Errorf("duplicate chat model id %q (equals the default)", defaultID)
		}
		reg = append(reg, e)
	}
	return reg, nil
}

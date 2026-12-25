package sqlrepo

import (
	"context"
	"sort"
	"strings"
	"testing"
)

// keptTables are the tables neither ClearContent nor ClearSettings touches,
// each for a stated reason. A table added to the schema must be classified
// here, in contentTables or in settingsTables -- this test fails otherwise,
// so a new content-derived table cannot be silently left behind as orphans.
var keptTables = map[string]string{
	"crawl_jobs":         "crawl history and live job state; crawl_job_pages (its page log) is cleared",
	"document_jobs":      "upload queue: finished jobs are cleared by ClearContent, queued/running ones kept",
	"content_dedup_lock": "single sentinel row for the dedup job lock, not content",
	"pagerank_lock":      "single sentinel row for the pagerank recompute job lock, not content",
	"chat_active_model":  "chat model selection, configuration of the chat feature",
	"chat_models":        "admin allow-list of chat models",
	"chats":              "users' saved chats, not indexed content",
	"uploaded_files":     "users' chat attachments, not indexed content",
	"agents":             "admin-defined agents",
	"mcp_servers":        "admin-defined MCP servers",
	"user_mcp_servers":   "users' own MCP servers",
	"sessions":           "login sessions",
	"users":              "accounts",
}

func TestEveryTableIsClassifiedForClearing(t *testing.T) {
	repo := newSessionInternalTestRepo(t)
	rows, err := repo.db.QueryContext(context.Background(), `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	classified := buildClassifiedTables(t)
	var unclassified, present []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		present = append(present, name)
		if _, ok := classified[name]; !ok {
			unclassified = append(unclassified, name)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(unclassified)
	if len(unclassified) > 0 {
		t.Errorf("tables with no clearing classification (add to contentTables, settingsTables or keptTables): %s", strings.Join(unclassified, ", "))
	}
	assertClassifiedTablesExist(t, classified, present)
}

// buildClassifiedTables merges contentTables/settingsTables/keptTables into
// one name->category map, failing t if any table is listed in more than one
// of them -- split out of TestEveryTableIsClassifiedForClearing to keep that
// test's own cognitive complexity down.
func buildClassifiedTables(t *testing.T) map[string]string {
	t.Helper()
	classified := map[string]string{}
	for _, tb := range contentTables {
		classified[tb] = "content"
	}
	for _, tb := range settingsTables {
		if prev, dup := classified[tb]; dup {
			t.Errorf("%s is listed as both %s and settings", tb, prev)
		}
		classified[tb] = "settings"
	}
	for tb := range keptTables {
		if prev, dup := classified[tb]; dup {
			t.Errorf("%s is listed as both %s and kept", tb, prev)
		}
		classified[tb] = "kept"
	}
	return classified
}

// assertClassifiedTablesExist fails t for any table named in classified but
// absent from present -- i.e. the lists have rotted against a schema change.
func assertClassifiedTablesExist(t *testing.T, classified map[string]string, present []string) {
	t.Helper()
	have := map[string]bool{}
	for _, n := range present {
		have[n] = true
	}
	for tb := range classified {
		if !have[tb] {
			t.Errorf("classified table %q does not exist in the schema", tb)
		}
	}
}

// ClearContent's status-key DELETE has a fixed list of placeholders.
func TestContentDerivedSettingKeysMatchTheDeleteStatement(t *testing.T) {
	if len(contentDerivedSettingKeys) != 5 {
		t.Fatalf("ClearContent's DELETE ... IN (?, ?, ?, ?, ?) needs exactly 5 keys, have %d", len(contentDerivedSettingKeys))
	}
}

// A provider id that is not a well-formed endpoint id must never reach the
// column name built into the ANN query.
func TestTopSemanticMatchesQuery_RejectsAMalformedProviderID(t *testing.T) {
	for _, bad := range []string{"", "Hash", "a-b", "x; DROP TABLE documents", strings.Repeat("a", 21), "a b"} {
		if _, _, err := topSemanticMatchesQuery(bad, 1, []float32{1}, 5); err == nil {
			t.Errorf("provider %q: expected an error", bad)
		}
	}
	if _, _, err := topSemanticMatchesQuery("hash", 1, []float32{1}, 5); err != nil {
		t.Errorf("a well-formed provider id must be accepted: %v", err)
	}
}

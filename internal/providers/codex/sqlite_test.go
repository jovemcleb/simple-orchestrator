package codex

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveOrSyncCodexDesktop_PureGoSQLite(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(t.TempDir(), "projeto loja")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatalf("MkdirAll ws: %v", err)
	}
	t.Setenv("CODEX_HOME", home)

	dbPath := filepath.Join(home, "state_5.sqlite")
	db, err := sql.Open("sqlite", SQLiteDSN(dbPath, false))
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer db.Close()

	schema := `
		CREATE TABLE projects (id TEXT PRIMARY KEY, name TEXT);
		CREATE TABLE project_roots (project_id TEXT, path TEXT);
		CREATE TABLE threads (
			id TEXT PRIMARY KEY,
			cwd TEXT,
			title TEXT,
			name TEXT,
			archived INTEGER,
			updated_at INTEGER,
			source TEXT,
			originator TEXT,
			rollout_path TEXT
		);
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO projects (id, name) VALUES ('p1', 'Loja')`); err != nil {
		t.Fatalf("insert project: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO project_roots (project_id, path) VALUES ('p1', ?)`, ws); err != nil {
		t.Fatalf("insert project_root: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO threads (id, cwd, title, name, archived, updated_at, source, originator, rollout_path) VALUES ('tid-1', ?, 'Revisão da API', 'Revisão da API', 0, 100, 'exec', 'cli', '')`, ws); err != nil {
		t.Fatalf("insert thread: %v", err)
	}

	// Resolve matches ignoring accents.
	res, err := resolveOrSyncCodexDesktop(context.Background(), map[string]any{
		"mode":    "resolve",
		"project": "loja",
		"chat":    "revisao api",
	})
	if err != nil {
		t.Fatalf("resolve error = %v", err)
	}
	if res["session_id"] != "tid-1" {
		t.Fatalf("expected session_id=tid-1, got %v", res["session_id"])
	}

	// Sync updates threads table and writes session_index.jsonl.
	if _, err := resolveOrSyncCodexDesktop(context.Background(), map[string]any{
		"mode":        "sync",
		"workspace":   ws,
		"session_id":  "tid-1",
		"chat_title":  "Novo Título",
		"is_new":      true,
		"write_index": true,
	}); err != nil {
		t.Fatalf("sync error = %v", err)
	}

	var src, orig, name, title string
	if err := db.QueryRow(`SELECT source, originator, name, title FROM threads WHERE id = 'tid-1'`).Scan(&src, &orig, &name, &title); err != nil {
		t.Fatalf("query updated thread: %v", err)
	}
	if src != "vscode" || orig != "Codex Desktop" || name != "Novo Título" || title != "Novo Título" {
		t.Fatalf("unexpected updated thread: source=%q orig=%q name=%q title=%q", src, orig, name, title)
	}
	idxBytes, err := os.ReadFile(filepath.Join(home, "session_index.jsonl"))
	if err != nil || !strings.Contains(string(idxBytes), `"id":"tid-1"`) || !strings.Contains(string(idxBytes), `"thread_name":"Novo Título"`) {
		t.Fatalf("unexpected session_index.jsonl: %q err=%v", string(idxBytes), err)
	}
}

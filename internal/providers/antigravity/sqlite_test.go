package antigravity

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/jovemcleb/simple-orchestrator/internal/providers/codex"
)

func TestAntigravitySQLite_PureGo(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	ideDir := filepath.Join(root, "antigravity")
	cliDir := filepath.Join(root, "antigravity-cli")
	ws := filepath.Join(root, "workspace app")
	for _, d := range []string{ideDir, cliDir, ws} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("MkdirAll %s: %v", d, err)
		}
	}

	const (
		ideTime = "2026-12-23 18:10:01.1234567+00:00"
		cliTime = "2026-12-23 18:55:52.9840762+00:00"
	)
	const schema = `CREATE TABLE conversation_summaries (
		conversation_id TEXT PRIMARY KEY,
		title TEXT,
		workspace_uris TEXT,
		project_id TEXT,
		last_modified_time DATETIME,
		last_user_input_time DATETIME,
		status TEXT,
		not_fully_idle INTEGER,
		killed INTEGER,
		source TEXT,
		app_data_dir TEXT
	)`
	ideDB := filepath.Join(ideDir, "conversation_summaries.db")
	cliDB := filepath.Join(cliDir, "conversation_summaries.db")
	for _, p := range []string{ideDB, cliDB} {
		db, err := sql.Open("sqlite", codex.SQLiteDSN(p, false))
		if err != nil {
			t.Fatalf("open %s: %v", p, err)
		}
		if _, err := db.Exec(schema); err != nil {
			_ = db.Close()
			t.Fatalf("schema %s: %v", p, err)
		}
		_ = db.Close()
	}

	// Seed IDE db with an existing conversation and CLI db with a new delegated one.
	if db, err := sql.Open("sqlite", codex.SQLiteDSN(ideDB, false)); err == nil {
		_, err = db.Exec(`INSERT INTO conversation_summaries VALUES ('conv-ide', 'Revisão Arquitetura', ?, 'proj-123', ?, ?, 'CASCADE_RUN_STATUS_IDLE', 0, 0, '', 'antigravity')`, pathToIDEURI(ws), ideTime, ideTime)
		_ = db.Close()
		if err != nil {
			t.Fatalf("seed ide: %v", err)
		}
	}
	if db, err := sql.Open("sqlite", codex.SQLiteDSN(cliDB, false)); err == nil {
		_, err = db.Exec(`INSERT INTO conversation_summaries VALUES ('conv-cli', '', ?, 'default-cli-project', ?, ?, 'CASCADE_RUN_STATUS_IDLE', 0, 0, 'cli', 'antigravity-cli')`, pathToIDEURI(ws), cliTime, cliTime)
		_ = db.Close()
		if err != nil {
			t.Fatalf("seed cli: %v", err)
		}
	}

	// Seed CLI conversation db and brain files to verify copy on sync.
	cliConv := filepath.Join(cliDir, "conversations", "conv-cli.db")
	if err := os.MkdirAll(filepath.Dir(cliConv), 0o755); err != nil {
		t.Fatalf("mkdir cli conv: %v", err)
	}
	if err := os.WriteFile(cliConv, []byte("conv-bytes"), 0o644); err != nil {
		t.Fatalf("write cli conv: %v", err)
	}
	cliBrainFile := filepath.Join(cliDir, "brain", "conv-cli", "note.txt")
	if err := os.MkdirAll(filepath.Dir(cliBrainFile), 0o755); err != nil {
		t.Fatalf("mkdir cli brain: %v", err)
	}
	if err := os.WriteFile(cliBrainFile, []byte("brain-bytes"), 0o644); err != nil {
		t.Fatalf("write cli brain: %v", err)
	}

	// 1. querySummaryStatus reads status in pure Go.
	st, notIdle, killed := querySummaryStatus(context.Background(), ideDB, "conv-ide")
	if st != "CASCADE_RUN_STATUS_IDLE" || notIdle || killed {
		t.Fatalf("querySummaryStatus got st=%q notIdle=%v killed=%v", st, notIdle, killed)
	}

	// 2. resolve finds conversation ignoring accents and resolves project_id.
	res, err := resolveOrSyncAntigravityIDE(context.Background(), map[string]any{
		"mode":      "resolve",
		"ide_dir":   ideDir,
		"cli_dir":   cliDir,
		"workspace": ws,
		"chat":      "revisao arquitetura",
	})
	if err != nil {
		t.Fatalf("resolve error = %v", err)
	}
	if res["session_id"] != "conv-ide" || res["project_id"] != "proj-123" {
		t.Fatalf("unexpected resolve result: %+v", res)
	}

	// 3. sync copies files and inserts row into IDE db with resolved project_id and title.
	if _, err := resolveOrSyncAntigravityIDE(context.Background(), map[string]any{
		"mode":       "sync",
		"ide_dir":    ideDir,
		"cli_dir":    cliDir,
		"workspace":  ws,
		"session_id": "conv-cli",
		"chat_title": "Tarefa Delegada",
		"is_new":     true,
		"notify_ui":  false,
	}); err != nil {
		t.Fatalf("sync error = %v", err)
	}

	if got, err := os.ReadFile(filepath.Join(ideDir, "conversations", "conv-cli.db")); err != nil || string(got) != "conv-bytes" {
		t.Fatalf("expected copied conv file, got %q err=%v", string(got), err)
	}
	if got, err := os.ReadFile(filepath.Join(ideDir, "brain", "conv-cli", "note.txt")); err != nil || string(got) != "brain-bytes" {
		t.Fatalf("expected copied brain file, got %q err=%v", string(got), err)
	}
	db, err := sql.Open("sqlite", codex.SQLiteDSN(ideDB, true))
	if err != nil {
		t.Fatalf("reopen ide db: %v", err)
	}
	defer db.Close()
	var title, pid, appDir, modTime, inputTime string
	if err := db.QueryRow(`SELECT title, project_id, app_data_dir, CAST(last_modified_time AS TEXT), CAST(last_user_input_time AS TEXT) FROM conversation_summaries WHERE conversation_id = 'conv-cli'`).Scan(&title, &pid, &appDir, &modTime, &inputTime); err != nil {
		t.Fatalf("query synced row: %v", err)
	}
	if title != "Tarefa Delegada" || pid != "proj-123" || appDir != "antigravity" {
		t.Fatalf("unexpected synced row: title=%q pid=%q app_data_dir=%q", title, pid, appDir)
	}
	if modTime != cliTime || inputTime != cliTime {
		t.Fatalf("datetime format altered during sync: last_modified_time=%q last_user_input_time=%q, want %q", modTime, inputTime, cliTime)
	}
}

func TestPathToIDEURI_EscapesReservedChars(t *testing.T) {
	t.Parallel()
	cases := []struct {
		seg  string
		want string
	}{
		{"C++", "C%2B%2B"},
		{"a&b", "a%26b"},
		{"foo@bar=1", "foo%40bar%3D1"},
		{"$x:y", "%24x%3Ay"},
		{"my app", "my%20app"},
		{"a-b.c_d~e", "a-b.c_d~e"},
	}
	for _, tc := range cases {
		if got := escapeURISegment(tc.seg); got != tc.want {
			t.Errorf("escapeURISegment(%q) = %q, want %q", tc.seg, got, tc.want)
		}
	}
}

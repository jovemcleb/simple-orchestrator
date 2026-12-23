package antigravity

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jovemcleb/simple-orchestrator/internal/providers/codex"
	_ "modernc.org/sqlite"
)

type ideEndpoint struct {
	Port  string
	Token string
}

func payloadStr(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return strings.TrimSpace(v)
}

func payloadBoolVal(m map[string]any, key string, def bool) bool {
	v, ok := m[key]
	if !ok {
		return def
	}
	b, ok := v.(bool)
	if !ok {
		return def
	}
	return b
}

func uriToPath(urisJSON string) string {
	var arr []string
	if json.Unmarshal([]byte(urisJSON), &arr) != nil || len(arr) == 0 {
		return ""
	}
	u, err := url.PathUnescape(arr[0])
	if err != nil {
		u = arr[0]
	}
	if strings.HasPrefix(u, "file:///") {
		u = strings.TrimPrefix(u, "file:///")
		if len(u) < 2 || u[1] != ':' {
			u = "/" + u
		}
	}
	return filepath.Clean(filepath.FromSlash(u))
}

func escapeURISegment(seg string) string {
	const hexDigits = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(seg))
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '.' || c == '_' || c == '~' {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&0x0f])
		}
	}
	return b.String()
}

func pathToIDEURI(p string) string {
	if p == "" {
		return ""
	}
	abs := p
	if a, err := filepath.Abs(p); err == nil {
		abs = a
	}
	norm := filepath.ToSlash(abs)
	if len(norm) >= 2 && norm[1] == ':' {
		drive := strings.ToLower(norm[:1])
		rest := strings.TrimPrefix(norm[2:], "/")
		segs := strings.Split(rest, "/")
		for i, s := range segs {
			segs[i] = escapeURISegment(s)
		}
		b, _ := json.Marshal([]string{fmt.Sprintf("file:///%s%%3A/%s", drive, strings.Join(segs, "/"))})
		return string(b)
	}
	segs := strings.Split(strings.TrimPrefix(norm, "/"), "/")
	for i, s := range segs {
		segs[i] = escapeURISegment(s)
	}
	b, _ := json.Marshal([]string{"file:///" + strings.Join(segs, "/")})
	return string(b)
}

func copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	srcInfo, err := os.Stat(src)
	if err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	_ = os.Chtimes(dst, srcInfo.ModTime(), srcInfo.ModTime())
	return nil
}

func copyDir(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		return copyFile(path, target)
	})
}

func ideRPC(ctx context.Context, ep ideEndpoint, method string, payload map[string]any) (map[string]any, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	endpointURL := fmt.Sprintf("http://127.0.0.1:%s/exa.language_server_pb.LanguageServerService/%s", ep.Port, method)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpointURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set("x-codeium-csrf-token", ep.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("ide rpc %s: HTTP %d", method, resp.StatusCode)
	}
	var out map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil && err != io.EOF {
		return nil, err
	}
	return out, nil
}

func notifyIDE(ctx context.Context, sid, title string) bool {
	// The IDE keeps summaries in memory; LoadTrajectory makes it pick up a conversation written by the CLI.
	for _, ep := range ideLanguageServers(ctx) {
		if _, err := ideRPC(ctx, ep, "LoadTrajectory", map[string]any{"cascadeId": sid}); err != nil {
			continue
		}
		resp, err := ideRPC(ctx, ep, "GetAllCascadeTrajectories", map[string]any{})
		if err != nil {
			continue
		}
		summaries, _ := resp["trajectorySummaries"].(map[string]any)
		summary, ok := summaries[sid].(map[string]any)
		if !ok || summary == nil {
			continue
		}
		ann := map[string]any{}
		if existing, ok := summary["annotations"].(map[string]any); ok {
			for k, v := range existing {
				ann[k] = v
			}
		}
		curTitle, _ := ann["title"].(string)
		if title != "" && strings.TrimSpace(curTitle) == "" {
			ann["title"] = title
			_, _ = ideRPC(ctx, ep, "UpdateConversationAnnotations", map[string]any{"cascadeId": sid, "annotations": ann})
		}
		return true
	}
	return false
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func resolveOrSyncAntigravityIDE(ctx context.Context, payload map[string]any) (map[string]any, error) {
	mode := payloadStr(payload, "mode")
	home, _ := os.UserHomeDir()
	ideDir := payloadStr(payload, "ide_dir")
	if ideDir == "" {
		ideDir = filepath.Join(home, ".gemini", "antigravity")
	}
	cliDir := payloadStr(payload, "cli_dir")
	if cliDir == "" {
		cliDir = filepath.Join(home, ".gemini", "antigravity-cli")
	}
	ideDB := filepath.Join(ideDir, "conversation_summaries.db")
	cliDB := filepath.Join(cliDir, "conversation_summaries.db")

	workspace := payloadStr(payload, "workspace")
	projectQ := payloadStr(payload, "project")
	chatQ := payloadStr(payload, "chat")

	if _, err := os.Stat(ideDB); err != nil {
		return map[string]any{"ok": true, "project_id": "", "workspace_uris": "", "session_id": ""}, nil
	}

	db, err := sql.Open("sqlite", codex.SQLiteDSN(ideDB, mode == "resolve"))
	if err != nil {
		return nil, fmt.Errorf("antigravity ide sqlite open failed: %w", err)
	}
	defer db.Close()

	type summaryRow struct {
		ConversationID string
		Title          string
		WorkspaceURIs  string
		ProjectID      string
	}
	var rows []summaryRow
	qRows, err := db.QueryContext(ctx, `SELECT conversation_id, title, workspace_uris, project_id FROM conversation_summaries ORDER BY last_modified_time DESC`)
	if err != nil {
		return nil, fmt.Errorf("antigravity ide sqlite query failed: %w", err)
	}
	for qRows.Next() {
		var cid, title, uris, pid sql.NullString
		if qRows.Scan(&cid, &title, &uris, &pid) != nil {
			continue
		}
		rows = append(rows, summaryRow{
			ConversationID: cid.String,
			Title:          title.String,
			WorkspaceURIs:  uris.String,
			ProjectID:      pid.String,
		})
	}
	_ = qRows.Close()

	var resolvedProjectID, resolvedURIs string
	for _, r := range rows {
		p := uriToPath(r.WorkspaceURIs)
		pid := strings.TrimSpace(r.ProjectID)
		if pid != "" && pid != "default-cli-project" && pid != "outside-of-project" {
			if (workspace != "" && codex.SameDir(workspace, p)) || (projectQ != "" && codex.MatchText(projectQ, filepath.Base(p))) {
				resolvedProjectID = pid
				resolvedURIs = r.WorkspaceURIs
				break
			}
		}
	}
	if workspace != "" {
		resolvedURIs = pathToIDEURI(workspace)
	}

	if mode == "resolve" {
		sid := payloadStr(payload, "session_id")
		if sid == "" && chatQ != "" {
			for _, r := range rows {
				p := uriToPath(r.WorkspaceURIs)
				if !codex.MatchText(chatQ, r.Title) {
					continue
				}
				if projectQ != "" && !(codex.MatchText(projectQ, filepath.Base(p)) || codex.MatchText(projectQ, r.ProjectID)) {
					continue
				}
				if workspace != "" && projectQ == "" && p != "" && !codex.SameDir(workspace, p) {
					continue
				}
				sid = r.ConversationID
				if resolvedProjectID == "" && r.ProjectID != "" {
					resolvedProjectID = r.ProjectID
					resolvedURIs = r.WorkspaceURIs
				}
				break
			}
			if sid == "" {
				scope := projectQ
				if scope == "" {
					scope = workspace
				}
				return nil, fmt.Errorf("antigravity chat %q not found in project %q", chatQ, scope)
			}
		}
		if sid != "" {
			for _, ext := range []string{"", "-wal", "-shm"} {
				ideConv := filepath.Join(ideDir, "conversations", sid+".db"+ext)
				cliConv := filepath.Join(cliDir, "conversations", sid+".db"+ext)
				srcInfo, serr := os.Stat(ideConv)
				if serr != nil {
					if ext != "" {
						_ = os.Remove(cliConv)
					}
					continue
				}
				if dstInfo, derr := os.Stat(cliConv); derr != nil || srcInfo.ModTime().After(dstInfo.ModTime()) {
					_ = copyFile(ideConv, cliConv)
				}
			}
			ideBrain := filepath.Join(ideDir, "brain", sid)
			cliBrain := filepath.Join(cliDir, "brain", sid)
			if _, err := os.Stat(ideBrain); err == nil {
				_ = copyDir(ideBrain, cliBrain)
			}
		}
		return map[string]any{
			"ok":             true,
			"project_id":     resolvedProjectID,
			"workspace_uris": resolvedURIs,
			"session_id":     sid,
		}, nil
	}

	if mode == "sync" {
		sid := payloadStr(payload, "session_id")
		title := payloadStr(payload, "chat_title")
		isNew := payloadBoolVal(payload, "is_new", false)
		var uiTitle string

		if sid != "" {
			for _, ext := range []string{"", "-wal", "-shm"} {
				cliConv := filepath.Join(cliDir, "conversations", sid+".db"+ext)
				ideConv := filepath.Join(ideDir, "conversations", sid+".db"+ext)
				if _, err := os.Stat(cliConv); err == nil {
					_ = copyFile(cliConv, ideConv)
				} else if ext != "" {
					_ = os.Remove(ideConv)
				}
			}
			cliBrain := filepath.Join(cliDir, "brain", sid)
			ideBrain := filepath.Join(ideDir, "brain", sid)
			if _, err := os.Stat(cliBrain); err == nil {
				_ = copyDir(cliBrain, ideBrain)
			}
			if _, err := os.Stat(cliDB); err == nil {
				if cdb, err := sql.Open("sqlite", codex.SQLiteDSN(cliDB, true)); err == nil {
					defer cdb.Close()
					cRows, err := cdb.QueryContext(ctx, `SELECT * FROM conversation_summaries WHERE conversation_id = ?`, sid)
					if err == nil {
						cols, cerr := cRows.Columns()
						if cerr == nil && cRows.Next() {
							vals := make([]any, len(cols))
							ptrs := make([]any, len(cols))
							for i := range vals {
								ptrs[i] = &vals[i]
							}
							if cRows.Scan(ptrs...) == nil {
								rowMap := make(map[string]any, len(cols))
								for i, c := range cols {
									rowMap[c] = vals[i]
								}
								var existingTitle sql.NullString
								_ = db.QueryRowContext(ctx, `SELECT title FROM conversation_summaries WHERE conversation_id = ?`, sid).Scan(&existingTitle)
								curTitle, _ := rowMap["title"].(string)
								switch {
								case isNew && strings.TrimSpace(existingTitle.String) == "":
									if title != "" {
										rowMap["title"] = title
									} else if strings.TrimSpace(curTitle) == "" {
										rowMap["title"] = "Delegated Task"
									}
								case strings.TrimSpace(existingTitle.String) != "":
									rowMap["title"] = existingTitle.String
								case strings.TrimSpace(curTitle) == "":
									if title != "" {
										rowMap["title"] = title
									} else {
										rowMap["title"] = "Delegated Task"
									}
								}
								if resolvedProjectID != "" {
									rowMap["project_id"] = resolvedProjectID
								}
								if resolvedURIs != "" {
									rowMap["workspace_uris"] = resolvedURIs
								}
								rowMap["source"] = ""
								rowMap["app_data_dir"] = "antigravity"

								quotedCols := make([]string, len(cols))
								placeholders := make([]string, len(cols))
								args := make([]any, len(cols))
								for i, c := range cols {
									quotedCols[i] = quoteIdent(c)
									placeholders[i] = "?"
									args[i] = rowMap[c]
								}
								stmt := fmt.Sprintf(`INSERT OR REPLACE INTO conversation_summaries (%s) VALUES (%s)`,
									strings.Join(quotedCols, ","), strings.Join(placeholders, ","))
								if _, eerr := db.ExecContext(ctx, stmt, args...); eerr != nil {
									_ = cRows.Close()
									return nil, fmt.Errorf("antigravity ide sync insert failed: %w", eerr)
								}
								uiTitle, _ = rowMap["title"].(string)
							}
						}
						_ = cRows.Close()
					}
				}
			}
		}

		notified := false
		if sid != "" && payloadBoolVal(payload, "notify_ui", false) {
			notified = notifyIDE(ctx, sid, uiTitle)
		}
		return map[string]any{"ok": true, "ui_notified": notified}, nil
	}

	return map[string]any{"ok": true}, nil
}

// querySummaryStatus reads the single row for cid from conversation_summaries.db in pure Go.
func querySummaryStatus(ctx context.Context, dbPath, cid string) (status string, notFullyIdle, killed bool) {
	if cid == "" || dbPath == "" {
		return "", true, false
	}
	if _, err := os.Stat(dbPath); err != nil {
		return "", true, false
	}
	db, err := sql.Open("sqlite", codex.SQLiteDSN(dbPath, true))
	if err != nil {
		return "", true, false
	}
	defer db.Close()

	qctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var st sql.NullString
	var nfi, k sql.NullInt64
	if err := db.QueryRowContext(qctx, `SELECT status, not_fully_idle, killed FROM conversation_summaries WHERE conversation_id = ?`, cid).Scan(&st, &nfi, &k); err != nil {
		return "", true, false
	}
	return st.String, nfi.Valid && nfi.Int64 != 0, k.Valid && k.Int64 != 0
}

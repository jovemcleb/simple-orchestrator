package codex

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"time"
	"unicode"

	_ "modernc.org/sqlite"
)

// SQLiteDSN builds a file: URI DSN for modernc.org/sqlite with busy_timeout.
func SQLiteDSN(path string, readOnly bool) string {
	slashed := filepath.ToSlash(path)
	if len(slashed) >= 2 && slashed[1] == ':' {
		slashed = "/" + slashed
	}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Set("_time_format", "sqlite")
	if readOnly {
		q.Set("mode", "ro")
	}
	u := url.URL{Scheme: "file", Path: slashed, RawQuery: q.Encode()}
	return u.String()
}

func foldLatinDiacritic(r rune) rune {
	switch r {
	case 'á', 'à', 'â', 'ã', 'ä', 'å', 'Á', 'À', 'Â', 'Ã', 'Ä', 'Å':
		return 'a'
	case 'é', 'è', 'ê', 'ë', 'É', 'È', 'Ê', 'Ë':
		return 'e'
	case 'í', 'ì', 'î', 'ï', 'Í', 'Ì', 'Î', 'Ï':
		return 'i'
	case 'ó', 'ò', 'ô', 'õ', 'ö', 'Ó', 'Ò', 'Ô', 'Õ', 'Ö':
		return 'o'
	case 'ú', 'ù', 'û', 'ü', 'Ú', 'Ù', 'Û', 'Ü':
		return 'u'
	case 'ç', 'Ç':
		return 'c'
	case 'ñ', 'Ñ':
		return 'n'
	case 'ý', 'ÿ', 'Ý', 'Ÿ':
		return 'y'
	}
	return r
}

func normTokens(s string) []string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		r = foldLatinDiacritic(r)
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		r = unicode.ToLower(r)
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || unicode.IsSpace(r) {
			b.WriteRune(r)
		}
	}
	return strings.Fields(b.String())
}

// MatchText checks whether query tokens loosely match candidate tokens.
func MatchText(query, candidate string) bool {
	qt := normTokens(query)
	ct := normTokens(candidate)
	if len(qt) == 0 || len(ct) == 0 {
		return false
	}
	qj := strings.Join(qt, " ")
	cj := strings.Join(ct, " ")
	if strings.Contains(cj, qj) || strings.Contains(qj, cj) {
		return true
	}
	matched := 0
	for _, q := range qt {
		p := q
		if len(p) > 5 {
			p = p[:5]
		}
		for _, c := range ct {
			if len(c) < 2 {
				continue
			}
			cp := c
			if len(cp) > 5 {
				cp = cp[:5]
			}
			if strings.HasPrefix(c, p) || strings.HasPrefix(q, cp) {
				matched++
				break
			}
		}
	}
	return matched == len(qt)
}

// SameDir reports whether two paths refer to the same existing directory or file.
func SameDir(a, b string) bool {
	ca := strings.ReplaceAll(strings.TrimSpace(a), `\\?\`, "")
	cb := strings.ReplaceAll(strings.TrimSpace(b), `\\?\`, "")
	if ca == "" || cb == "" {
		return false
	}
	ia, err := os.Stat(ca)
	if err != nil {
		return false
	}
	ib, err := os.Stat(cb)
	if err != nil {
		return false
	}
	return os.SameFile(ia, ib)
}

func payloadString(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return strings.TrimSpace(v)
}

func payloadBool(m map[string]any, key string, def bool) bool {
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

func codexHomeDir() string {
	if h := strings.TrimSpace(os.Getenv("CODEX_HOME")); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".codex")
}

func desktopCWD(ctx context.Context, db *sql.DB, ws string) string {
	if ws == "" {
		return ""
	}
	if goruntime.GOOS != "windows" {
		if real, err := resolveRealPath(ws); err == nil {
			return real
		}
		return ws
	}
	// Codex Desktop stores cwd as an extended-length real path (\\?\C:\...); junction aliases hide threads.
	rows, err := db.QueryContext(ctx, `SELECT cwd FROM threads WHERE originator = 'Codex Desktop' AND source = 'vscode' AND cwd LIKE '\\?\%' ORDER BY updated_at DESC LIMIT 200`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var cwd sql.NullString
			if rows.Scan(&cwd) == nil && cwd.Valid && SameDir(ws, cwd.String) {
				return cwd.String
			}
		}
	}
	clean := strings.ReplaceAll(ws, `\\?\`, "")
	real := clean
	if r, err := resolveRealPath(clean); err == nil {
		real = r
	} else if abs, err := filepath.Abs(clean); err == nil {
		real = abs
	}
	if strings.HasPrefix(real, `\\?\`) {
		return real
	}
	return `\\?\` + real
}

func updateRolloutHeader(rolloutPath, workspace string) {
	if rolloutPath == "" {
		return
	}
	data, err := os.ReadFile(rolloutPath)
	if err != nil {
		return
	}
	lines := strings.SplitAfter(string(data), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) == "" {
		return
	}
	var first map[string]any
	dec := json.NewDecoder(strings.NewReader(lines[0]))
	dec.UseNumber()
	if dec.Decode(&first) != nil {
		return
	}
	payload, ok := first["payload"].(map[string]any)
	if !ok {
		payload = map[string]any{}
	}
	changed := false
	if payload["source"] != "vscode" || payload["originator"] != "Codex Desktop" {
		payload["source"] = "vscode"
		payload["originator"] = "Codex Desktop"
		changed = true
	}
	if workspace != "" && payload["cwd"] != workspace {
		payload["cwd"] = workspace
		payload["runtime_workspace_roots"] = []string{workspace}
		changed = true
	}
	if !changed {
		return
	}
	first["payload"] = payload
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(first) != nil {
		return
	}
	lines[0] = buf.String()
	_ = os.WriteFile(rolloutPath, []byte(strings.Join(lines, "")), 0o644)
}

func resolveOrSyncCodexDesktop(ctx context.Context, payload map[string]any) (map[string]any, error) {
	mode := payloadString(payload, "mode")
	home := codexHomeDir()
	dbPath := filepath.Join(home, "state_5.sqlite")
	idxPath := filepath.Join(home, "session_index.jsonl")

	workspace := payloadString(payload, "workspace")
	projectQ := payloadString(payload, "project")
	chatQ := payloadString(payload, "chat")

	if _, err := os.Stat(dbPath); err != nil {
		return map[string]any{"ok": true, "workspace": workspace, "session_id": ""}, nil
	}

	db, err := sql.Open("sqlite", SQLiteDSN(dbPath, mode == "resolve"))
	if err != nil {
		return nil, fmt.Errorf("codex desktop sqlite open failed: %w", err)
	}
	defer db.Close()

	var projectRoots []string
	if rows, err := db.QueryContext(ctx, `SELECT p.name, pr.path FROM projects p JOIN project_roots pr ON p.id = pr.project_id`); err == nil {
		for rows.Next() {
			var pName, pPath sql.NullString
			if rows.Scan(&pName, &pPath) != nil || !pPath.Valid {
				continue
			}
			if workspace != "" && SameDir(workspace, pPath.String) {
				workspace = pPath.String
			}
			if projectQ != "" && (MatchText(projectQ, pName.String) || MatchText(projectQ, filepath.Base(pPath.String))) {
				projectRoots = append(projectRoots, pPath.String)
				if workspace == "" || SameDir(workspace, pPath.String) {
					workspace = pPath.String
				}
			}
		}
		_ = rows.Close()
	}

	if mode == "resolve" {
		if chatQ == "" {
			return map[string]any{"ok": true, "workspace": workspace, "session_id": ""}, nil
		}
		idxNames := map[string]string{}
		if data, err := os.ReadFile(idxPath); err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				var obj struct {
					ID         string `json:"id"`
					ThreadName string `json:"thread_name"`
				}
				if json.Unmarshal([]byte(line), &obj) == nil && obj.ID != "" && obj.ThreadName != "" {
					idxNames[obj.ID] = obj.ThreadName
				}
			}
		}
		rows, err := db.QueryContext(ctx, `SELECT id, cwd, title, name FROM threads WHERE archived = 0 ORDER BY updated_at DESC`)
		if err != nil {
			return nil, fmt.Errorf("codex desktop threads query failed: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var id, cwd, title, name sql.NullString
			if rows.Scan(&id, &cwd, &title, &name) != nil || !id.Valid {
				continue
			}
			candName := name.String
			if candName == "" {
				candName = idxNames[id.String]
			}
			if !MatchText(chatQ, candName) && !MatchText(chatQ, title.String) {
				continue
			}
			if len(projectRoots) > 0 {
				matched := false
				for _, rt := range projectRoots {
					if SameDir(rt, cwd.String) {
						matched = true
						break
					}
				}
				if !matched {
					continue
				}
			} else if workspace != "" && !SameDir(workspace, cwd.String) {
				continue
			}
			return map[string]any{"ok": true, "workspace": workspace, "session_id": id.String}, nil
		}
		scope := projectQ
		if scope == "" {
			scope = workspace
		}
		return nil, fmt.Errorf("codex chat %q not found in project %q", chatQ, scope)
	}

	if mode == "sync" {
		tid := payloadString(payload, "session_id")
		title := payloadString(payload, "chat_title")
		isNew := payloadBool(payload, "is_new", false)
		writeIndex := payloadBool(payload, "write_index", true)

		var rolloutRaw, nameRaw, titleRaw, cwdRaw sql.NullString
		err := db.QueryRowContext(ctx, `SELECT rollout_path, name, title, cwd FROM threads WHERE id = ?`, tid).Scan(&rolloutRaw, &nameRaw, &titleRaw, &cwdRaw)
		if err == nil {
			rolloutPath := strings.ReplaceAll(rolloutRaw.String, `\\?\`, "")
			updateRolloutHeader(rolloutPath, workspace)

			existingName := strings.TrimSpace(nameRaw.String)
			finalName := existingName
			if existingName == "" || isNew {
				if title != "" {
					finalName = title
				} else if existingName == "" {
					finalName = "Delegated Task"
				}
			}
			finalCWD := cwdRaw.String
			if workspace != "" {
				finalCWD = desktopCWD(ctx, db, workspace)
			}
			rolloutOut := rolloutPath
			if rolloutOut == "" {
				rolloutOut = rolloutRaw.String
			}
			isNewInt := 0
			if isNew {
				isNewInt = 1
			}
			_, err = db.ExecContext(ctx, `
				UPDATE threads
				SET source = 'vscode',
				    originator = 'Codex Desktop',
				    cwd = CASE WHEN ? != '' THEN ? ELSE cwd END,
				    rollout_path = ?,
				    name = ?,
				    title = CASE WHEN ? THEN ? ELSE title END
				WHERE id = ?`,
				finalCWD, finalCWD, rolloutOut, finalName, isNewInt, finalName, tid,
			)
			if err != nil {
				return nil, fmt.Errorf("codex desktop update thread failed: %w", err)
			}
			if writeIndex && (isNew || existingName == "") {
				entry, _ := json.Marshal(map[string]string{
					"id":          tid,
					"thread_name": finalName,
					"updated_at":  time.Now().UTC().Format(time.RFC3339Nano),
				})
				f, ferr := os.OpenFile(idxPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
				if ferr == nil {
					_, _ = f.Write(append(entry, '\n'))
					_ = f.Close()
				}
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("codex desktop lookup thread failed: %w", err)
		}
		return map[string]any{"ok": true}, nil
	}

	return map[string]any{"ok": true}, nil
}

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jovemcleb/simple-orchestrator/internal/protocol"
	"github.com/jovemcleb/simple-orchestrator/internal/providers/codex"
	"github.com/jovemcleb/simple-orchestrator/internal/store"
)

// exitStillRunning is returned by collect while the detached delegate runs.
const exitStillRunning = 3

// Platform hooks; tests replace them so no real process or toast is created.
var (
	detachedStarter func(exe string, args []string, dir string) (pid int, method string, err error) = startDetachedProcess
	processAlive    func(pid int) bool                                                              = isProcessAlive
	notifier        func(title, body string) error                                                  = showNotification
	chatWaker       func(codexCLI, threadID, message string) error                                  = codex.QueueMessage
)

type detachedPending struct {
	PID       int       `json:"pid"`
	Method    string    `json:"method"`
	StartedAt time.Time `json:"started_at"`
}

type detachedResult struct {
	ExitCode   int             `json:"exit_code"`
	FinishedAt time.Time       `json:"finished_at"`
	Output     json.RawMessage `json:"output"`
}

func detachedKey(runKey, runID, taskID, attemptID string) string {
	key := runKey
	if key == "" {
		key = runID
	}
	clean := func(s string) string {
		return strings.Map(func(r rune) rune {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
				return r
			}
			return '_'
		}, s)
	}
	return clean(key) + "__" + clean(taskID) + "__" + clean(attemptID)
}

func detachedPaths(baseDir, key string) (result, pending string) {
	dir := filepath.Join(baseDir, "detached")
	return filepath.Join(dir, key+".result.json"), filepath.Join(dir, key+".pending.json")
}

func summaryFilePath(resultPath string) string {
	return strings.TrimSuffix(resultPath, ".result.json") + ".summary.md"
}

func extractDetachedInfo(raw json.RawMessage) (ok bool, summary, errMsg string) {
	var v struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
		Event struct {
			Summary string `json:"summary"`
		} `json:"event"`
	}
	_ = json.Unmarshal(raw, &v)
	return v.OK, v.Event.Summary, v.Error
}

func writeSummaryFile(summaryPath, summary, errMsg string) error {
	text := summary
	if strings.TrimSpace(text) == "" {
		text = errMsg
	}
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return writeFileAtomic(summaryPath, []byte(text))
}

func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readPending(path string) (*detachedPending, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var p detachedPending
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// spawnDetached starts this same delegate in a hidden background process and
// returns at once, so the calling chat can end its turn instead of polling.
func spawnDetached(args []string, baseDir, key, collectCmd string, wakes bool, stdout, stderr io.Writer) int {
	resultPath, pendingPath := detachedPaths(baseDir, key)
	if p, err := readPending(pendingPath); err == nil && processAlive(p.PID) {
		if _, err := os.Stat(resultPath); err != nil {
			writeErrorJSON(stderr, fmt.Errorf("já existe uma delegação desacoplada em execução para esta chave (pid %d); use %q para acompanhar", p.PID, collectCmd))
			return 1
		}
	}
	_ = os.Remove(resultPath)
	_ = os.Remove(pendingPath)

	exe, err := os.Executable()
	if err != nil {
		writeErrorJSON(stderr, err)
		return 1
	}
	child := append(append([]string{"delegate"}, args...), "--detach=false", "--result-file", resultPath, "--notify=true")
	wd, _ := os.Getwd()
	pid, method, err := detachedStarter(exe, child, wd)
	if err != nil {
		writeErrorJSON(stderr, fmt.Errorf("não foi possível iniciar a delegação em segundo plano: %w", err))
		return 1
	}
	pb, _ := json.Marshal(detachedPending{PID: pid, Method: method, StartedAt: time.Now().UTC()})
	if err := writeFileAtomic(pendingPath, pb); err != nil {
		writeErrorJSON(stderr, err)
		return 1
	}
	message := "Delegação iniciada em segundo plano. Uma notificação avisa quando o worker terminar; então rode o comando de collect."
	if wakes {
		message = "Delegação iniciada em segundo plano. Encerre o turno: este chat recebe uma mensagem quando o worker terminar, e só então rode o comando de collect."
	}
	_ = writeJSON(stdout, map[string]any{
		"ok":           true,
		"status":       "dispatched",
		"wakes_chat":   wakes,
		"detached":     true,
		"pid":          pid,
		"method":       method,
		"result_file":  resultPath,
		"summary_file": summaryFilePath(resultPath),
		"collect":      collectCmd,
		"message":      message,
	})
	return 0
}

// canWakeChat reports whether the calling chat can receive a message from outside.
// Codex also accepts session names, so only a real ID is used: a made-up label
// could match another conversation.
func canWakeChat(provider protocol.Provider, session string) bool {
	return provider == protocol.ProviderCodex && sessionUUID.MatchString(session)
}

var sessionUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// wakeMessage points to the result instead of carrying it: the worker's text must
// not arrive in the chat as if the user had written it.
func wakeMessage(taskID, collectCmd string) string {
	return fmt.Sprintf("[Simple Orchestrator] Aviso automático: a delegação %s terminou. Leia o resultado uma única vez com o comando abaixo e apresente-o ao usuário. Se já o apresentou, apenas diga isso.\n\n%s", taskID, collectCmd)
}

// finishDetached persists the child's output for collect, wakes the calling chat
// when wake is not nil and notifies the user.
func finishDetached(resultPath string, code int, out, errOut []byte, notify bool, taskID string, wake func() error) int {
	raw := json.RawMessage(strings.TrimSpace(string(out)))
	if !json.Valid(raw) || len(raw) == 0 {
		raw = json.RawMessage(strings.TrimSpace(string(errOut)))
	}
	if !json.Valid(raw) || len(raw) == 0 {
		msg, _ := json.Marshal(map[string]any{"ok": false, "error": "a delegação terminou sem saída JSON", "exit_code": code})
		raw = msg
	}
	b, _ := json.MarshalIndent(detachedResult{ExitCode: code, FinishedAt: time.Now().UTC(), Output: raw}, "", "  ")
	writeErr := writeFileAtomic(resultPath, b)
	_, summary, errMsg := extractDetachedInfo(raw)
	_ = writeSummaryFile(summaryFilePath(resultPath), summary, errMsg)
	_ = os.Remove(strings.TrimSuffix(resultPath, ".result.json") + ".pending.json")
	woke := writeErr == nil && wake != nil && wake() == nil
	if notify {
		title, body := notificationText(taskID, code, raw, woke)
		if writeErr != nil {
			body = "Não foi possível gravar o resultado: " + writeErr.Error()
		}
		_ = notifier(title, body)
	}
	if writeErr != nil {
		return 1
	}
	return code
}

func notificationText(taskID string, code int, raw json.RawMessage, woke bool) (string, string) {
	ok, summary, errMsg := extractDetachedInfo(raw)
	title := fmt.Sprintf("Simple Orchestrator: %s concluída", taskID)
	detail := summary
	if code != 0 || !ok {
		title = fmt.Sprintf("Simple Orchestrator: %s falhou", taskID)
		if detail == "" {
			detail = errMsg
		}
	}
	detail = strings.Join(strings.Fields(detail), " ")
	if utf8.RuneCountInString(detail) > 160 {
		detail = string([]rune(detail)[:160]) + "…"
	}
	body := "Peça no chat: \"pegue o resultado da delegação\"."
	if woke {
		body = "O chat do Codex foi avisado e deve responder em instantes. Se ele estiver fechado, abra-o."
	}
	if detail != "" {
		body = detail + "\n" + body
	}
	return title, body
}

func runCollect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("collect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	stateDir := fs.String("state-dir", "", "Override state directory")
	runKey := fs.String("run-key", "", "Run key used with delegate --detach")
	runID := fs.String("run-id", "", "Run ID used with delegate --detach (when no run key was given)")
	taskID := fs.String("task-id", "task-1", "Task ID")
	attemptID := fs.String("attempt-id", "att-1", "Attempt ID")
	summaryOnly := fs.Bool("summary-only", false, "Print only the raw untruncated event summary (plain text/Markdown)")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if strings.TrimSpace(*runKey) == "" && strings.TrimSpace(*runID) == "" {
		writeErrorJSON(stderr, errors.New("--run-key or --run-id is required"))
		return 2
	}
	st, err := store.New(*stateDir)
	if err != nil {
		writeErrorJSON(stderr, err)
		return 1
	}
	key := detachedKey(strings.TrimSpace(*runKey), strings.TrimSpace(*runID), strings.TrimSpace(*taskID), strings.TrimSpace(*attemptID))
	resultPath, pendingPath := detachedPaths(st.BaseDir(), key)
	summaryPath := summaryFilePath(resultPath)

	if b, err := os.ReadFile(resultPath); err == nil {
		var r detachedResult
		if err := json.Unmarshal(b, &r); err != nil {
			writeErrorJSON(stderr, fmt.Errorf("resultado ilegível em %s: %w", resultPath, err))
			return 1
		}
		_, summary, errMsg := extractDetachedInfo(r.Output)
		if *summaryOnly {
			text := summary
			if strings.TrimSpace(text) == "" {
				text = errMsg
			}
			if strings.TrimSpace(text) == "" {
				text = string(r.Output)
			}
			if text != "" && !strings.HasSuffix(text, "\n") {
				text += "\n"
			}
			_, _ = io.WriteString(stdout, text)
			return r.ExitCode
		}
		if _, statErr := os.Stat(summaryPath); os.IsNotExist(statErr) {
			_ = writeSummaryFile(summaryPath, summary, errMsg)
		}
		var outMap map[string]any
		if json.Unmarshal(r.Output, &outMap) == nil && outMap != nil {
			outMap["summary_file"] = summaryPath
			if event, ok := outMap["event"].(map[string]any); ok && len(summary) > maxInlineSummaryBytes {
				if short, cut := inlineSummary(summaryPath, summary); cut {
					event["summary"] = short
					outMap["summary_truncated"] = true
					outMap["summary_bytes"] = len(summary)
				}
			}
			_ = writeJSON(stdout, outMap)
		} else {
			_ = writeJSON(stdout, r.Output)
		}
		return r.ExitCode
	}
	p, err := readPending(pendingPath)
	if err != nil {
		writeErrorJSON(stderr, fmt.Errorf("nenhuma delegação desacoplada encontrada para esta chave (%s) em %s", key, filepath.Dir(resultPath)))
		return 1
	}
	if processAlive(p.PID) {
		_ = writeJSON(stdout, map[string]any{
			"ok":         false,
			"done":       false,
			"status":     "running",
			"pid":        p.PID,
			"started_at": p.StartedAt,
			"message":    "A tarefa ainda está na fila ou em execução. Não fique consultando: encerre o turno e aguarde a notificação.",
		})
		return exitStillRunning
	}
	writeErrorJSON(stderr, fmt.Errorf("o processo da delegação (pid %d) terminou sem gravar resultado; use status --run-id <id> --recover", p.PID))
	return 1
}

// collectCommand always names the state folder: in the Codex Desktop sandbox
// %LOCALAPPDATA% points to a private folder, where the result does not exist.
func collectCommand(runKey, runID, taskID, attemptID, stateDir string) string {
	parts := []string{"simple-orchestrator", "collect"}
	if runKey != "" {
		parts = append(parts, "--run-key", quoteArg(runKey))
	} else {
		parts = append(parts, "--run-id", quoteArg(runID))
	}
	parts = append(parts, "--task-id", quoteArg(taskID), "--attempt-id", quoteArg(attemptID))
	if stateDir != "" {
		parts = append(parts, "--state-dir", quoteArg(stateDir))
	}
	return strings.Join(parts, " ")
}

func quoteArg(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\"'`$;&|") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

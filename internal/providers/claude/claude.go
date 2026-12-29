// Package claude runs Claude Code CLI workers in headless stream-json mode or
// interactive terminal mode (--watch-native). It enforces explicit session IDs,
// verifiable turn-completion signals (R07), and strict model validation (R04).
package claude

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jovemcleb/simple-orchestrator/internal/monitor"
	"github.com/jovemcleb/simple-orchestrator/internal/protocol"
	"github.com/jovemcleb/simple-orchestrator/internal/providers/codex"
	"github.com/jovemcleb/simple-orchestrator/internal/runtime"
)

// Adapter runs Claude Code CLI tasks.
type Adapter struct {
	CLIPath string
	// NativeWatch opens the interactive Claude Code TUI in its own window
	// (--watch-native) instead of the headless stream-json print mode.
	NativeWatch  bool
	Launch       codex.NativeLauncher
	ClaudeDir    string // defaults to ~/.claude
	PollInterval time.Duration
	SessionOpen  func(sessionID string) bool
	ProcessAlive func(pid int) bool
}

// NewAdapter creates a Claude Code worker adapter using cliPath or looking up "claude" on PATH.
func NewAdapter(cliPath string) *Adapter {
	if strings.TrimSpace(cliPath) == "" {
		if p, err := exec.LookPath("claude"); err == nil {
			cliPath = p
		} else {
			cliPath = "claude"
		}
	}
	return &Adapter{CLIPath: cliPath}
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func (a *Adapter) claudeDir() string {
	if strings.TrimSpace(a.ClaudeDir) != "" {
		return a.ClaudeDir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

func (a *Adapter) isProcessAlive(pid int) bool {
	if a.ProcessAlive != nil {
		return a.ProcessAlive(pid)
	}
	return defaultProcessAlive(pid)
}

// isSessionOpen checks ~/.claude/sessions/*.json for a live process owning sessionID.
func (a *Adapter) isSessionOpen(sessionID string) bool {
	if a.SessionOpen != nil {
		return a.SessionOpen(sessionID)
	}
	sessionsDir := filepath.Join(a.claudeDir(), "sessions")
	entries, err := os.ReadDir(sessionsDir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(sessionsDir, entry.Name()))
		if err != nil {
			continue
		}
		var meta struct {
			PID       int    `json:"pid"`
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(b, &meta) != nil {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(meta.SessionID), strings.TrimSpace(sessionID)) && a.isProcessAlive(meta.PID) {
			return true
		}
	}
	return false
}

// encodeProjectDir matches Claude Code's project folder naming on Windows/POSIX:
// ":", "\", "/", and spaces become "-".
func encodeProjectDir(workspace string) string {
	cleaned := filepath.Clean(strings.TrimSpace(workspace))
	if cleaned == "." || cleaned == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(cleaned))
	for _, r := range cleaned {
		switch r {
		case ':', '\\', '/', ' ':
			b.WriteByte('-')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (a *Adapter) findSessionJSONL(workspace, sessionID string) string {
	projectsDir := filepath.Join(a.claudeDir(), "projects")
	if enc := encodeProjectDir(workspace); enc != "" {
		candidate := filepath.Join(projectsDir, enc, sessionID+".jsonl")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	matches, _ := filepath.Glob(filepath.Join(projectsDir, "*", sessionID+".jsonl"))
	if len(matches) > 0 {
		return matches[0]
	}
	if enc := encodeProjectDir(workspace); enc != "" {
		return filepath.Join(projectsDir, enc, sessionID+".jsonl")
	}
	return ""
}

func buildArgs(cmd protocol.CommandEnvelope, model, effort, sid string, resume bool) []string {
	args := make([]string, 0, 12)
	if model != "" && model != "default" {
		args = append(args, "--model", model)
	}
	if effort != "" {
		args = append(args, "--effort", effort)
	}
	if cmd.Profile.ReadOnly {
		args = append(args, "--permission-mode", "plan")
	} else {
		args = append(args, "--permission-mode", "bypassPermissions")
	}
	if resume {
		args = append(args, "--resume", sid)
	} else {
		args = append(args, "--session-id", sid)
		if title := strings.TrimSpace(cmd.EffectiveChatTitle()); title != "" {
			args = append(args, "-n", title)
		}
	}
	return args
}

// RunTask executes a Claude Code worker task and waits for verifiable turn completion.
func (a *Adapter) RunTask(ctx context.Context, cmd protocol.CommandEnvelope) (runtime.WorkerResult, error) {
	live := monitor.FromContext(ctx)
	fail := func(sid, msg string) (runtime.WorkerResult, error) {
		live.Line("FALHA: " + msg)
		return runtime.WorkerResult{
			WorkerSessionID: sid,
			ObservedModel:   "unknown",
			Status:          protocol.StatusFailed,
			Summary:         msg,
		}, errors.New(msg)
	}

	sid := strings.TrimSpace(cmd.WorkerSessionID)
	if strings.TrimSpace(cmd.WorkerChat) != "" && sid == "" {
		return fail("", "Claude: continuar por nome de chat ainda não é suportado; use --worker-session com o ID da sessão")
	}

	model, effort := protocol.ResolveModelAndEffort(protocol.ProviderClaude, cmd.Profile.RequestedModel, cmd.Profile.Effort)

	resume := sid != ""
	if resume {
		if a.isSessionOpen(sid) {
			return fail(sid, fmt.Sprintf("a sessão Claude %s já está aberta em outra janela ou processo; feche-a antes de continuar por aqui", sid))
		}
	} else {
		sid = newUUID()
	}

	runCtx := ctx
	if cmd.Profile.TimeoutSeconds > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, time.Duration(cmd.Profile.TimeoutSeconds)*time.Second)
		defer cancel()
	}

	cli := strings.TrimSpace(cmd.Profile.CLIPath)
	if cli == "" {
		cli = a.CLIPath
	}

	live.Line(fmt.Sprintf("Sessão Claude: %s | modelo %s | esforço %s", sid, model, effort))
	prompt := codex.BuildPrompt(cmd.Spec)
	base := buildArgs(cmd, model, effort, sid, resume)

	var (
		res runtime.WorkerResult
		err error
	)
	if a.NativeWatch {
		argv := append(append([]string{cli}, base...), "--", prompt)
		res, err = a.runNative(runCtx, cmd, argv, sid, model, resume)
	} else {
		argv := append(append([]string{cli}, base...), "-p", "--output-format", "stream-json", "--verbose")
		res, err = a.runHeadless(runCtx, cmd, argv, prompt, sid, model)
	}
	if err == nil {
		live.Line("Turno concluído.")
	}
	return res, err
}

func (a *Adapter) runHeadless(ctx context.Context, cmd protocol.CommandEnvelope, argv []string, prompt, sid, requestedModel string) (runtime.WorkerResult, error) {
	live := monitor.FromContext(ctx)
	proc := exec.CommandContext(ctx, argv[0], argv[1:]...)
	proc.Dir = cmd.Workspace
	proc.Env = append(os.Environ(), "CI=true")
	// Send prompt over stdin and close it immediately so Claude does not wait 3s for stdin EOF.
	proc.Stdin = strings.NewReader(prompt)

	var stderr bytes.Buffer
	proc.Stderr = &stderr
	out, err := proc.StdoutPipe()
	if err != nil {
		return failResult(live, sid, "unknown", err.Error())
	}
	if err := proc.Start(); err != nil {
		return failResult(live, sid, "unknown", err.Error())
	}

	tr := newTracker(requestedModel)
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 64*1024), 64*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		live.Raw(line)
		tr.feedHeadless(line)
	}
	scanErr := sc.Err()
	waitErr := proc.Wait()

	if tr.failure == "" && scanErr != nil {
		tr.failure = "erro lendo stream do Claude: " + scanErr.Error()
	}
	if tr.failure == "" && waitErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = waitErr.Error()
		}
		tr.failure = msg
	}
	return tr.result(sid)
}

func (a *Adapter) runNative(ctx context.Context, cmd protocol.CommandEnvelope, argv []string, sid, requestedModel string, resume bool) (runtime.WorkerResult, error) {
	live := monitor.FromContext(ctx)

	var startOffset int64
	if resume {
		if existingPath := a.findSessionJSONL(cmd.Workspace, sid); existingPath != "" {
			if st, err := os.Stat(existingPath); err == nil {
				startOffset = st.Size()
			}
		}
	}

	launch := a.Launch
	if launch == nil {
		launch = codex.DefaultNativeLauncher
	}
	exited, kill, err := launch(cmd.Workspace, argv)
	if err != nil {
		return failResult(live, sid, "unknown", "não foi possível abrir a janela interativa do Claude: "+err.Error())
	}
	live.Line("Janela interativa do Claude aberta; aguardando o primeiro turno terminar.")

	poll := a.PollInterval
	if poll <= 0 {
		poll = 700 * time.Millisecond
	}

	tr := newTracker(requestedModel)
	var sessionFile string
	readFrom := startOffset

	check := func() bool {
		if sessionFile == "" {
			sessionFile = a.findSessionJSONL(cmd.Workspace, sid)
		}
		if sessionFile == "" {
			return false
		}
		f, err := os.Open(sessionFile)
		if err != nil {
			return false
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || st.Size() <= readFrom {
			return tr.decided()
		}
		b := make([]byte, st.Size()-readFrom)
		n, err := f.ReadAt(b, readFrom)
		if n > 0 {
			chunk := b[:n]
			// Process only complete lines so a half-flushed JSONL line is not skipped.
			if idx := bytes.LastIndexByte(chunk, '\n'); idx >= 0 {
				complete := chunk[:idx+1]
				readFrom += int64(len(complete))
				for _, line := range bytes.Split(complete, []byte("\n")) {
					tr.feedSessionLine(line)
				}
			}
		}
		_ = err
		return tr.decided()
	}

	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			kill()
			return failResult(live, sid, tr.observedOrUnknown(), "execução cancelada ou expirada antes do turno terminar; janela do Claude encerrada: "+ctx.Err().Error())
		case <-exited:
			if check() {
				return tr.result(sid)
			}
			return failResult(live, sid, tr.observedOrUnknown(), "a janela do Claude foi fechada antes do turno terminar; a tarefa foi interrompida")
		case <-ticker.C:
			if check() {
				if tr.modelSwitched {
					kill()
					live.Line("Janela do Claude encerrada: o modelo pedido não foi usado.")
				}
				return tr.result(sid)
			}
		}
	}
}

func failResult(live *monitor.Log, sid, observed, msg string) (runtime.WorkerResult, error) {
	live.Line("FALHA: " + msg)
	if strings.TrimSpace(observed) == "" {
		observed = "unknown"
	}
	return runtime.WorkerResult{
		WorkerSessionID: sid,
		ObservedModel:   observed,
		Status:          protocol.StatusFailed,
		Summary:         msg,
	}, errors.New(msg)
}

func claudeModelMatches(requested, observed string) bool {
	obs := strings.ToLower(strings.TrimSpace(observed))
	req := strings.ToLower(strings.TrimSpace(requested))
	if obs == "" || obs == "<synthetic>" {
		return false
	}
	if req == "" || req == "default" {
		return true
	}
	if obs == req || strings.HasPrefix(obs, req+"-") {
		return true
	}
	switch req {
	case "sonnet", "opus", "fable", "haiku":
		return strings.Contains(obs, req)
	default:
		return false
	}
}

type tracker struct {
	requestedModel string

	observedModel string
	modelSwitched bool
	final         string
	done          bool
	failure       string
	usage         protocol.Usage
	hasUsage      bool
	countedUsage  map[string]protocol.Usage // by message ID, from the session file
}

func newTracker(requestedModel string) *tracker {
	return &tracker{requestedModel: requestedModel, countedUsage: map[string]protocol.Usage{}}
}

func (t *tracker) decided() bool {
	return t.done || t.failure != ""
}

func (t *tracker) observedOrUnknown() string {
	if strings.TrimSpace(t.observedModel) == "" {
		return "unknown"
	}
	return t.observedModel
}

func (t *tracker) checkModel(observed string) {
	obs := strings.TrimSpace(observed)
	if obs == "" {
		return
	}
	t.observedModel = obs
	if !claudeModelMatches(t.requestedModel, obs) && t.failure == "" {
		t.modelSwitched = true
		t.failure = fmt.Sprintf("o Claude respondeu com o modelo %q, diferente do pedido (%s); substituição silenciosa recusada (R04)", obs, t.requestedModel)
	}
}

func extractClaudeTextAndTools(content []struct {
	Type string `json:"type"`
	Text string `json:"text"`
}) (text string, hasToolUse bool) {
	var parts []string
	for _, c := range content {
		switch c.Type {
		case "tool_use":
			hasToolUse = true
		case "text":
			if s := strings.TrimSpace(c.Text); s != "" {
				parts = append(parts, s)
			}
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n")), hasToolUse
}

type claudeUsagePayload struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	OutputTokensDetails      *struct {
		ThinkingTokens int `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
}

func (u *claudeUsagePayload) toProtocol() protocol.Usage {
	thinking := 0
	if u.OutputTokensDetails != nil {
		thinking = u.OutputTokensDetails.ThinkingTokens
	}
	in := u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
	return protocol.Usage{
		InputTokens:     in,
		OutputTokens:    u.OutputTokens,
		ThinkingTokens:  thinking,
		CacheReadTokens: u.CacheReadInputTokens,
		TotalTokens:     in + u.OutputTokens,
	}
}

func (t *tracker) feedHeadless(line []byte) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || t.decided() {
		return
	}
	var ev struct {
		Type              string `json:"type"`
		Subtype           string `json:"subtype"`
		Model             string `json:"model"`
		IsError           bool   `json:"is_error"`
		IsAPIErrorMessage bool   `json:"is_api_error_message"`
		Error             string `json:"error"`
		APIErrorStatus    int    `json:"api_error_status"`
		TerminalReason    string `json:"terminal_reason"`
		StopReason        string `json:"stop_reason"`
		Result            string `json:"result"`
		Message           *struct {
			Model      string `json:"model"`
			StopReason string `json:"stop_reason"`
			Content    []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Usage *claudeUsagePayload `json:"usage"`
		} `json:"message"`
		Usage                *claudeUsagePayload `json:"usage"`
		ModelUsageSinceReset map[string]struct {
			InputTokens              int `json:"inputTokens"`
			OutputTokens             int `json:"outputTokens"`
			CacheReadInputTokens     int `json:"cacheReadInputTokens"`
			CacheCreationInputTokens int `json:"cacheCreationInputTokens"`
			ThinkingTokens           int `json:"thinkingTokens"`
		} `json:"model_usage_since_last_result"`
	}
	if json.Unmarshal(line, &ev) != nil {
		return
	}

	switch ev.Type {
	case "system":
		if ev.Subtype == "init" && ev.Model != "" {
			t.checkModel(ev.Model)
		}
	case "assistant":
		if ev.Message != nil {
			text, _ := extractClaudeTextAndTools(ev.Message.Content)
			if ev.IsAPIErrorMessage || ev.Error != "" || ev.APIErrorStatus >= 400 {
				if ev.Message.Model != "" {
					t.observedModel = ev.Message.Model
				}
				if text == "" {
					text = ev.Error
				}
				t.failure = "erro do Claude: " + text
				return
			}
			if ev.Message.Model != "" {
				t.checkModel(ev.Message.Model)
			}
			if text != "" {
				t.final = text
			}
			if ev.Message.Usage != nil {
				t.usage = ev.Message.Usage.toProtocol()
				t.hasUsage = true
			}
		}
	case "result":
		if len(ev.ModelUsageSinceReset) > 0 {
			var u protocol.Usage
			for mod, mu := range ev.ModelUsageSinceReset {
				if t.observedModel == "" || t.observedModel == "<synthetic>" {
					t.checkModel(mod)
				}
				in := mu.InputTokens + mu.CacheReadInputTokens + mu.CacheCreationInputTokens
				u.InputTokens += in
				u.OutputTokens += mu.OutputTokens
				u.ThinkingTokens += mu.ThinkingTokens
				u.CacheReadTokens += mu.CacheReadInputTokens
				u.TotalTokens += in + mu.OutputTokens
			}
			t.usage = u
			t.hasUsage = true
		} else if ev.Usage != nil {
			t.usage = ev.Usage.toProtocol()
			t.hasUsage = true
		}

		// Claude may emit subtype:"success" even when is_error is true (e.g. 404 model_not_found).
		if ev.IsError || ev.APIErrorStatus >= 400 || (ev.TerminalReason != "" && ev.TerminalReason != "completed") {
			msg := strings.TrimSpace(ev.Result)
			if msg == "" {
				msg = fmt.Sprintf("erro do Claude (terminal_reason=%s, status=%d)", ev.TerminalReason, ev.APIErrorStatus)
			}
			t.failure = msg
			return
		}
		summary := strings.TrimSpace(ev.Result)
		if summary == "" {
			summary = t.final
		}
		if summary == "" {
			t.failure = "o Claude concluiu o turno com resposta vazia (R07)"
			return
		}
		t.final = summary
		t.done = true
	}
}

func (t *tracker) feedSessionLine(line []byte) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || t.decided() {
		return
	}
	var ev struct {
		Type              string `json:"type"`
		IsAPIErrorMessage bool   `json:"is_api_error_message"`
		Error             string `json:"error"`
		APIErrorStatus    int    `json:"api_error_status"`
		Message           *struct {
			ID         string `json:"id"`
			Model      string `json:"model"`
			StopReason string `json:"stop_reason"`
			Content    []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Usage *claudeUsagePayload `json:"usage"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &ev) != nil {
		return
	}

	if ev.Type != "assistant" || ev.Message == nil {
		return
	}

	text, hasToolUse := extractClaudeTextAndTools(ev.Message.Content)
	if ev.IsAPIErrorMessage || ev.Error != "" || ev.APIErrorStatus >= 400 {
		if ev.Message.Model != "" {
			t.observedModel = ev.Message.Model
		}
		if text == "" {
			text = ev.Error
		}
		t.failure = "erro do Claude: " + text
		return
	}

	if ev.Message.Model != "" {
		t.checkModel(ev.Message.Model)
		if t.decided() {
			return
		}
	}

	if ev.Message.Usage != nil {
		u := ev.Message.Usage.toProtocol()
		// Each content block is its own line and repeats the message usage, so a
		// repeated message only adds what changed.
		counted := t.countedUsage[ev.Message.ID]
		if ev.Message.ID != "" {
			t.countedUsage[ev.Message.ID] = u
		}
		t.usage.InputTokens += u.InputTokens - counted.InputTokens
		t.usage.OutputTokens += u.OutputTokens - counted.OutputTokens
		t.usage.ThinkingTokens += u.ThinkingTokens - counted.ThinkingTokens
		t.usage.CacheReadTokens += u.CacheReadTokens - counted.CacheReadTokens
		t.usage.TotalTokens += u.TotalTokens - counted.TotalTokens
		t.hasUsage = true
	}

	// Only treat an assistant message as final turn completion when stop_reason is "end_turn"
	// (or non-tool_use) with no tool_use blocks and non-empty text.
	if hasToolUse || ev.Message.StopReason == "tool_use" {
		return
	}
	if ev.Message.StopReason == "end_turn" && text != "" {
		t.final = text
		t.done = true
	}
}

func (t *tracker) result(sid string) (runtime.WorkerResult, error) {
	res := runtime.WorkerResult{
		WorkerSessionID: sid,
		ObservedModel:   t.observedOrUnknown(),
	}
	if t.hasUsage {
		u := t.usage
		res.Usage = &u
	}
	switch {
	case t.failure != "":
		res.Status = protocol.StatusFailed
		res.Summary = t.failure
	case !t.done:
		res.Status = protocol.StatusFailed
		res.Summary = "o Claude terminou sem resposta final verificável (R07)"
	default:
		res.Status = protocol.StatusSucceeded
		res.Summary = t.final
		return res, nil
	}
	return res, errors.New(res.Summary)
}

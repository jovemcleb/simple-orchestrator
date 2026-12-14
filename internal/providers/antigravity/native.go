package antigravity

import (
	"bufio"
	"bytes"
	"context"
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

// querySummaryDBPy reads only the single row from conversation_summaries.db.
// Transcript parsing runs in pure Go to avoid spawning Python on every poll tick.
const querySummaryDBPy = `
import sqlite3, json, sys
req = json.loads(sys.stdin.read())
out = {"status": "", "not_fully_idle": True, "killed": False}
try:
    c = sqlite3.connect(f"file:{req['db']}?mode=ro", uri=True, timeout=2)
    r = c.execute("SELECT status, not_fully_idle, killed FROM conversation_summaries WHERE conversation_id = ?", (req["cid"],)).fetchone()
    if r:
        out["status"], out["not_fully_idle"], out["killed"] = r[0], bool(r[1]), bool(r[2])
except Exception:
    pass
print(json.dumps(out))
`

type agyStep struct {
	Type            string `json:"type"`
	Status          string `json:"status"`
	Content         string `json:"content"`
	Model           string `json:"model"`
	InputTokens     int    `json:"input_tokens"`
	OutputTokens    int    `json:"output_tokens"`
	CacheReadTokens int    `json:"cache_read_tokens"`
	ToolCalls       int    `json:"tool_calls"`
}

type agyTurnState struct {
	ConversationID string    `json:"conversation_id"`
	FoundInput     bool      `json:"found_input"`
	Steps          []agyStep `json:"steps"`
	Status         string    `json:"status"`
	NotFullyIdle   bool      `json:"not_fully_idle"`
	Killed         bool      `json:"killed"`
}

// TurnProbe returns the current state of the delegated turn; tests replace it.
type TurnProbe func(ctx context.Context, nonce string, since time.Time, conversationID string) (agyTurnState, error)

func defaultAGYBaseDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".gemini", "antigravity-cli")
}

func transcriptPath(base, cid, name string) string {
	return filepath.Join(base, "brain", cid, ".system_generated", "logs", name)
}

func findConversationIDGo(base, nonce string, since time.Time) string {
	if nonce == "" {
		return ""
	}
	cutoff := since.Add(-2 * time.Second)
	for _, name := range []string{"transcript.jsonl", "transcript_full.jsonl"} {
		matches, _ := filepath.Glob(filepath.Join(base, "brain", "*", ".system_generated", "logs", name))
		for _, p := range matches {
			st, err := os.Stat(p)
			if err != nil || (!since.IsZero() && st.ModTime().Before(cutoff)) {
				continue
			}
			b, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			if bytes.Contains(b, []byte(nonce)) {
				// .../<base>/brain/<cid>/.system_generated/logs/<name>
				return filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(p))))
			}
		}
	}
	return ""
}

func readTranscriptStepsGo(base, cid, nonce string) (bool, []agyStep) {
	if cid == "" {
		return false, nil
	}
	tpath := transcriptPath(base, cid, "transcript_full.jsonl")
	if _, err := os.Stat(tpath); err != nil {
		tpath = transcriptPath(base, cid, "transcript.jsonl")
	}
	f, err := os.Open(tpath)
	if err != nil {
		return false, nil
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 64*1024*1024)
	seen := false
	var steps []agyStep
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var raw struct {
			Type            string            `json:"type"`
			Status          string            `json:"status"`
			Content         string            `json:"content"`
			Model           string            `json:"model"`
			InputTokens     int               `json:"input_tokens"`
			OutputTokens    int               `json:"output_tokens"`
			CacheReadTokens int               `json:"cache_read_tokens"`
			ToolCalls       []json.RawMessage `json:"tool_calls"`
		}
		if json.Unmarshal(line, &raw) != nil {
			continue
		}
		if !seen {
			if raw.Type == "USER_INPUT" && strings.Contains(raw.Content, nonce) {
				seen = true
			}
			continue
		}
		steps = append(steps, agyStep{
			Type:            raw.Type,
			Status:          raw.Status,
			Content:         raw.Content,
			Model:           raw.Model,
			InputTokens:     raw.InputTokens,
			OutputTokens:    raw.OutputTokens,
			CacheReadTokens: raw.CacheReadTokens,
			ToolCalls:       len(raw.ToolCalls),
		})
	}
	return seen, steps
}

func hasCandidateFinalOrError(steps []agyStep) bool {
	if len(steps) == 0 {
		return false
	}
	if steps[len(steps)-1].Status == "ERROR" {
		return true
	}
	for i := len(steps) - 1; i >= 0; i-- {
		s := steps[i]
		if s.Type == "PLANNER_RESPONSE" && s.ToolCalls == 0 && s.Status == "DONE" && strings.TrimSpace(s.Content) != "" {
			return true
		}
	}
	return false
}

func querySummaryStatusPy(ctx context.Context, dbPath, cid string) (status string, notFullyIdle, killed bool) {
	if cid == "" || dbPath == "" {
		return "", true, false
	}
	if _, err := os.Stat(dbPath); err != nil {
		return "", true, false
	}
	in, _ := json.Marshal(map[string]string{"db": dbPath, "cid": cid})
	c := exec.CommandContext(ctx, "python", "-c", querySummaryDBPy)
	c.Stdin = strings.NewReader(string(in))
	c.Env = append(c.Environ(), "PYTHONIOENCODING=utf-8")
	out, err := c.Output()
	if err != nil {
		return "", true, false
	}
	var res struct {
		Status       string `json:"status"`
		NotFullyIdle bool   `json:"not_fully_idle"`
		Killed       bool   `json:"killed"`
	}
	if json.Unmarshal(out, &res) != nil {
		return "", true, false
	}
	return res.Status, res.NotFullyIdle, res.Killed
}

func newDefaultTurnProbe() TurnProbe {
	var (
		lastSQLAt   time.Time
		lastSQLCID  string
		lastStatus  string
		lastNotIdle = true
		lastKilled  bool
	)
	return func(ctx context.Context, nonce string, since time.Time, conversationID string) (agyTurnState, error) {
		base := defaultAGYBaseDir()
		cid := conversationID
		if cid == "" {
			cid = findConversationIDGo(base, nonce, since)
		}
		out := agyTurnState{
			ConversationID: cid,
			NotFullyIdle:   true,
		}
		if cid == "" {
			return out, nil
		}
		found, steps := readTranscriptStepsGo(base, cid, nonce)
		out.FoundInput = found
		out.Steps = steps
		if !found {
			return out, nil
		}
		needSQL := hasCandidateFinalOrError(steps) || cid != lastSQLCID || time.Since(lastSQLAt) >= 5*time.Second
		if needSQL {
			dbPath := filepath.Join(base, "conversation_summaries.db")
			lastStatus, lastNotIdle, lastKilled = querySummaryStatusPy(ctx, dbPath, cid)
			lastSQLAt = time.Now()
			lastSQLCID = cid
		}
		out.Status = lastStatus
		out.NotFullyIdle = lastNotIdle
		out.Killed = lastKilled
		return out, nil
	}
}

func pythonTurnProbeWithBase(ctx context.Context, base, nonce string, since time.Time, conversationID string) (agyTurnState, error) {
	if base == "" {
		base = defaultAGYBaseDir()
	}
	cid := conversationID
	if cid == "" {
		cid = findConversationIDGo(base, nonce, since)
	}
	out := agyTurnState{
		ConversationID: cid,
		NotFullyIdle:   true,
	}
	if cid == "" {
		return out, nil
	}
	found, steps := readTranscriptStepsGo(base, cid, nonce)
	out.FoundInput = found
	out.Steps = steps
	if !found {
		return out, nil
	}
	dbPath := filepath.Join(base, "conversation_summaries.db")
	out.Status, out.NotFullyIdle, out.Killed = querySummaryStatusPy(ctx, dbPath, cid)
	return out, nil
}

// noFinalAnswer is reported when the conversation looks idle but holds no final
// answer yet. It only becomes a failure after it persists (see runNative),
// because a system step can be written before the model answers.
const noFinalAnswer = "o turno terminou sem resposta final do modelo"

// turnOutcome decides whether the delegated turn is over. It requires the
// conversation to be fully idle and the transcript to hold a final answer
// (a model response without tool calls) after the delegated prompt.
func turnOutcome(st agyTurnState) (done bool, final *agyStep, failure string) {
	if st.Killed {
		return true, nil, "a conversa foi encerrada (killed)"
	}
	if !st.FoundInput || st.Status != "CASCADE_RUN_STATUS_IDLE" || st.NotFullyIdle || len(st.Steps) == 0 {
		return false, nil, ""
	}
	last := st.Steps[len(st.Steps)-1]
	if last.Status == "RUNNING" {
		return false, nil, ""
	}
	if last.Status == "ERROR" {
		msg := strings.TrimSpace(last.Content)
		if msg == "" {
			msg = "o último passo terminou com erro"
		}
		return true, nil, msg
	}
	for i := len(st.Steps) - 1; i >= 0; i-- {
		s := st.Steps[i]
		if s.Type == "PLANNER_RESPONSE" && s.ToolCalls == 0 && s.Status == "DONE" && strings.TrimSpace(s.Content) != "" {
			return true, &st.Steps[i], ""
		}
	}
	return false, nil, noFinalAnswer
}

// agyConversationOpen reports whether another agy process was started on this
// conversation. Unlike Codex, agy does not lock a conversation: a second window
// only warns ("Conversation already open") and both rewrite the transcript.
// Conversations open in the Antigravity IDE are not detected here.
func agyConversationOpen(sessionID string) bool {
	script := fmt.Sprintf("@(Get-CimInstance Win32_Process -Filter \"Name='agy.exe'\" | Where-Object { $_.CommandLine -like '*%s*' }).Count", strings.ReplaceAll(sessionID, "'", ""))
	out, err := exec.Command("powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script).Output()
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(out)) != "0" && strings.TrimSpace(string(out)) != ""
}

func failNative(live *monitor.Log, sid, msg string) (runtime.WorkerResult, error) {
	live.Line("FALHA: " + msg)
	return runtime.WorkerResult{WorkerSessionID: sid, ObservedModel: "unknown", Status: protocol.StatusFailed, Summary: msg}, errors.New(msg)
}

func appendUniqueModel(models []string, candidate string) []string {
	m := strings.TrimSpace(candidate)
	if m == "" || m == "unknown" {
		return models
	}
	for _, existing := range models {
		if strings.EqualFold(existing, m) {
			return models
		}
	}
	return append(models, m)
}

func observedModelsFromSteps(steps []agyStep) (firstModel string, allModels []string) {
	for _, s := range steps {
		m := strings.TrimSpace(s.Model)
		if m == "" {
			continue
		}
		if firstModel == "" {
			firstModel = m
		}
		allModels = appendUniqueModel(allModels, m)
	}
	return firstModel, allModels
}

func formatObservedModels(models []string) string {
	if len(models) == 0 {
		return "unknown"
	}
	return strings.Join(models, " -> ")
}

func isAntigravityExecutorModel(lowerObs string) bool {
	return strings.HasPrefix(lowerObs, "gemini-4-hydrogen") ||
		strings.HasPrefix(lowerObs, "claude-sonnet") ||
		strings.HasPrefix(lowerObs, "gemini-flash-worker") ||
		strings.HasPrefix(lowerObs, "gemini-3.8-flash")
}

func agyModelAllowed(requestedModel, requestedEffort string, stepIndex int, stepModel string, priorModels []string) bool {
	_ = stepIndex
	reqModel, _ := protocol.ResolveModelAndEffort(protocol.ProviderAntigravity, requestedModel, requestedEffort)
	if reqModel == "" || reqModel == "default" || strings.TrimSpace(stepModel) == "" {
		return true
	}
	lowerReq := strings.ToLower(strings.TrimSpace(reqModel))
	lowerObs := strings.ToLower(strings.TrimSpace(stepModel))
	if lowerReq == lowerObs || strings.HasPrefix(lowerObs, lowerReq+"-") {
		return true
	}
	switch {
	case strings.Contains(lowerReq, "orchestrator-neon"):
		if len(priorModels) == 0 {
			return strings.HasPrefix(lowerObs, "gemini-4-neon")
		}
		if strings.HasPrefix(strings.ToLower(priorModels[0]), "gemini-4-neon") {
			return strings.HasPrefix(lowerObs, "gemini-4-neon") || isAntigravityExecutorModel(lowerObs)
		}
		return false
	case strings.Contains(lowerReq, "orchestrator-g1-pro"), strings.Contains(lowerReq, "orchestrator-argon"):
		if len(priorModels) == 0 {
			return strings.HasPrefix(lowerObs, "gemini-4-argon")
		}
		if strings.HasPrefix(strings.ToLower(priorModels[0]), "gemini-4-argon") {
			return strings.HasPrefix(lowerObs, "gemini-4-argon") || isAntigravityExecutorModel(lowerObs)
		}
		return false
	}
	return false
}

func findDisallowedModelList(requestedModel, requestedEffort string, models []string) string {
	var prior []string
	for i, m := range models {
		m = strings.TrimSpace(m)
		if m == "" || m == "unknown" {
			continue
		}
		if !agyModelAllowed(requestedModel, requestedEffort, i, m, prior) {
			return m
		}
		prior = append(prior, m)
	}
	return ""
}

func findDisallowedModel(requestedModel, requestedEffort string, steps []agyStep) string {
	models := make([]string, 0, len(steps))
	for _, s := range steps {
		if m := strings.TrimSpace(s.Model); m != "" {
			models = append(models, m)
		}
	}
	return findDisallowedModelList(requestedModel, requestedEffort, models)
}

// buildInteractiveArgs mirrors BuildArgs for `agy -i`: same mode, permissions,
// conversation, project, per-session settings, model and effort, without the stream-json print flags.
func (a *Adapter) buildInteractiveArgs(cmd protocol.CommandEnvelope, prompt string) []string {
	model, effort := protocol.ResolveModelAndEffort(protocol.ProviderAntigravity, cmd.Profile.RequestedModel, cmd.Profile.Effort)
	args := []string{"--mode", "auto", "--dangerously-skip-permissions"}
	if sid := strings.TrimSpace(cmd.WorkerSessionID); sid != "" {
		args = append(args, "--conversation", sid)
	}
	if p := strings.TrimSpace(cmd.WorkerProject); p != "" {
		args = append(args, "--project", p)
	}
	if model != "" && model != "default" {
		args = append(args, "--settings", fmt.Sprintf("{\"model\":%q}", model), "--model", model)
	}
	if effort != "" {
		args = append(args, "--effort", effort)
	}
	return append(args, "-i", prompt)
}

// runNative opens the interactive Antigravity CLI with the task as its first
// prompt and returns when that turn ends; the window stays open afterwards.
// Global MCPs are not isolated here: the hang seen in T01 was specific to the
// headless print mode, and the interactive CLI is the user's normal setup.
func (a *Adapter) runNative(ctx context.Context, cmd protocol.CommandEnvelope, cli string, isNewChat bool, syncIDE func(sid string, notifyUI bool)) (runtime.WorkerResult, error) {
	live := monitor.FromContext(ctx)
	start := time.Now()
	if sid := strings.TrimSpace(cmd.WorkerSessionID); sid != "" {
		open := a.ConversationOpen
		if open == nil {
			open = agyConversationOpen
		}
		if open(sid) {
			return failNative(live, sid, fmt.Sprintf("a conversa %s do Antigravity já está aberta em outra janela do agy; duas instâncias na mesma conversa sobrescrevem o histórico uma da outra. Feche a outra janela e delegue de novo, ou delegue para um chat novo", sid))
		}
	}
	nonce := fmt.Sprintf("myo-attempt-%s-%s-%s-%d", cmd.RunID, cmd.TaskID, cmd.AttemptID, start.UnixNano())
	prompt := codex.BuildPrompt(cmd.Spec) + "\n[" + nonce + "]"

	launch := a.Launch
	if launch == nil {
		launch = codex.DefaultNativeLauncher
	}
	exited, kill, err := launch(cmd.Workspace, append([]string{cli}, a.buildInteractiveArgs(cmd, prompt)...))
	if err != nil {
		return failNative(live, cmd.WorkerSessionID, "não foi possível abrir a janela interativa do Antigravity: "+err.Error())
	}
	live.Line("Janela interativa do Antigravity aberta; aguardando o primeiro turno terminar.")

	probe := a.Probe
	if probe == nil {
		probe = newDefaultTurnProbe()
	}
	poll := a.PollInterval
	if poll <= 0 {
		poll = time.Second
	}
	sid := strings.TrimSpace(cmd.WorkerSessionID)
	synced := false
	var final *agyStep
	var st agyTurnState
	var mismatchedModel string
	grace := a.NoFinalGrace
	if grace <= 0 {
		grace = 30 * time.Second
	}
	var noFinalSince time.Time
	check := func() (bool, string) {
		pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		s, err := probe(pctx, nonce, start, sid)
		if err != nil {
			return false, ""
		}
		st = s
		if sid == "" && s.ConversationID != "" {
			sid = s.ConversationID
		}
		if sid != "" && !synced {
			synced = true
			live.Line("Sessão iniciada: " + sid)
			syncIDE(sid, true)
		}
		if badModel := findDisallowedModel(cmd.Profile.RequestedModel, cmd.Profile.Effort, s.Steps); badModel != "" {
			mismatchedModel = badModel
			return true, fmt.Sprintf("o Antigravity iniciou com o modelo %q, diferente do solicitado (%s); janela encerrada para evitar substituição silenciosa (R04)", badModel, cmd.Profile.RequestedModel)
		}
		done, f, failure := turnOutcome(s)
		final = f
		if !done && failure == noFinalAnswer {
			if noFinalSince.IsZero() {
				noFinalSince = time.Now()
			}
			return time.Since(noFinalSince) >= grace, failure
		}
		noFinalSince = time.Time{}
		return done, failure
	}

	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	var failure string
wait:
	for {
		select {
		case <-ctx.Done():
			kill()
			return failNative(live, sid, "execução cancelada ou expirada antes do turno terminar; janela do Antigravity encerrada: "+ctx.Err().Error())
		case <-exited:
			if done, f := check(); done {
				failure = f
				break wait
			}
			return failNative(live, sid, "a janela do Antigravity foi fechada antes do turno terminar; a tarefa foi interrompida")
		case <-ticker.C:
			if done, f := check(); done {
				failure = f
				break wait
			}
		}
	}

	if mismatchedModel != "" {
		kill()
		live.Line("Janela do Antigravity encerrada: o modelo pedido não foi usado.")
	}

	_, allModels := observedModelsFromSteps(st.Steps)
	res := runtime.WorkerResult{WorkerSessionID: sid, ObservedModel: formatObservedModels(allModels)}
	if isNewChat {
		u := &protocol.Usage{}
		for _, s := range st.Steps {
			u.InputTokens += s.InputTokens
			u.OutputTokens += s.OutputTokens
			u.CacheReadTokens += s.CacheReadTokens
		}
		u.TotalTokens = u.InputTokens + u.OutputTokens
		res.Usage = u
	}
	if failure != "" || final == nil {
		if failure == "" {
			failure = "o turno terminou sem resposta final do modelo"
		}
		if mismatchedModel != "" {
			res.Status, res.Summary = protocol.StatusFailed, failure
		} else {
			res.Status, res.Summary = protocol.StatusFailed, "o Antigravity não concluiu o turno: "+failure
		}
		live.Line("FALHA: " + res.Summary)
		return res, errors.New(res.Summary)
	}
	res.Status, res.Summary = protocol.StatusSucceeded, strings.TrimSpace(final.Content)
	live.Line("Turno concluído. A janela continua aberta; o que for digitado nela depois não entra neste resultado.")
	syncIDE(sid, true)
	return res, nil
}

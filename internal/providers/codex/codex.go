package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/jovemcleb/simple-orchestrator/internal/monitor"
	"github.com/jovemcleb/simple-orchestrator/internal/protocol"
	"github.com/jovemcleb/simple-orchestrator/internal/runtime"
)

type Adapter struct {
	CLIPath string
	// NativeWatch opens the interactive Codex TUI in its own window (--watch-native)
	// instead of the structured --json stream.
	NativeWatch  bool
	Launch       NativeLauncher
	SessionsDir  string
	PollInterval time.Duration
	// ThreadLocked reports whether another app holds the conversation; tests replace it.
	ThreadLocked func(sessionID string) bool
}

func NewAdapter(cliPath string) *Adapter {
	if strings.TrimSpace(cliPath) == "" {
		if p, err := exec.LookPath("codex"); err == nil {
			cliPath = p
		} else {
			cliPath = "codex"
		}
	}
	return &Adapter{CLIPath: cliPath}
}

func BuildPrompt(spec protocol.TaskSpec) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Target: %s\n", spec.Target))
	if spec.Change != "" {
		b.WriteString(fmt.Sprintf("Change: %s\n", spec.Change))
	}
	if spec.Constraints != "" {
		b.WriteString(fmt.Sprintf("Constraints: %s\n", spec.Constraints))
	}
	if spec.Ownership != "" {
		b.WriteString(fmt.Sprintf("Ownership: %s\n", spec.Ownership))
	}
	b.WriteString(fmt.Sprintf("Observable acceptance: %s\n", spec.Acceptance))
	if spec.Prompt != "" {
		b.WriteString("\n" + spec.Prompt + "\n")
	}
	return b.String()
}

func (a *Adapter) BuildArgs(cmd protocol.CommandEnvelope) []string {
	model, effort := protocol.ResolveModelAndEffort(protocol.ProviderCodex, cmd.Profile.RequestedModel, cmd.Profile.Effort)
	var args []string
	if strings.TrimSpace(cmd.WorkerSessionID) != "" {
		args = []string{"exec", "resume", "--json", "--skip-git-repo-check"}
		if model != "" && model != "default" {
			args = append(args, "--model", model)
		}
		if effort != "" {
			args = append(args, "-c", fmt.Sprintf("model_reasoning_effort=%q", effort))
		}
		// Pass "-" to read multi-line prompt from stdin, avoiding Windows .cmd newline truncation.
		args = append(args, strings.TrimSpace(cmd.WorkerSessionID), "-")
		return args
	}

	args = []string{"exec", "--json", "--skip-git-repo-check"}
	if cmd.Profile.ReadOnly {
		args = append(args, "--sandbox", "read-only")
	}
	if model != "" && model != "default" {
		args = append(args, "--model", model)
	}
	if effort != "" {
		args = append(args, "-c", fmt.Sprintf("model_reasoning_effort=%q", effort))
	}
	args = append(args, "-")
	return args
}

func (a *Adapter) RunTask(ctx context.Context, cmd protocol.CommandEnvelope) (runtime.WorkerResult, error) {
	runCtx := ctx
	var cancel context.CancelFunc = func() {}
	if cmd.Profile.TimeoutSeconds > 0 {
		runCtx, cancel = context.WithTimeout(ctx, time.Duration(cmd.Profile.TimeoutSeconds)*time.Second)
	}
	defer cancel()

	isNewChat := strings.TrimSpace(cmd.WorkerSessionID) == "" && strings.TrimSpace(cmd.WorkerChat) == ""
	canonicalWorkspace := strings.TrimSpace(cmd.Workspace)

	if resolved, err := resolveOrSyncCodexDesktop(context.Background(), map[string]any{
		"mode":      "resolve",
		"workspace": canonicalWorkspace,
		"project":   cmd.WorkerProject,
		"chat":      cmd.WorkerChat,
	}); err != nil {
		if strings.TrimSpace(cmd.WorkerChat) != "" {
			return runtime.WorkerResult{Status: protocol.StatusFailed, Summary: err.Error()}, err
		}
	} else {
		if ws, _ := resolved["workspace"].(string); strings.TrimSpace(ws) != "" {
			canonicalWorkspace = strings.TrimSpace(ws)
		}
		if sid, _ := resolved["session_id"].(string); strings.TrimSpace(sid) != "" && strings.TrimSpace(cmd.WorkerSessionID) == "" {
			cmd.WorkerSessionID = strings.TrimSpace(sid)
			isNewChat = false
		}
	}

	cli := cmd.Profile.CLIPath
	if strings.TrimSpace(cli) == "" {
		cli = a.CLIPath
	}

	if sid := strings.TrimSpace(cmd.WorkerSessionID); sid != "" {
		locked := a.ThreadLocked
		if locked == nil {
			locked = codexThreadLocked
		}
		if locked(sid) {
			msg := fmt.Sprintf("o chat %s do Codex está aberto em outro app (Codex Desktop, extensão do VS Code ou outra janela do Codex) e o Codex só permite um app por conversa. Feche esse chat lá (ou o app) e delegue de novo, ou delegue para um chat novo", sid)
			monitor.FromContext(ctx).Line("FALHA: " + msg)
			return runtime.WorkerResult{WorkerSessionID: sid, ObservedModel: "unknown", Status: protocol.StatusFailed, Summary: msg}, errors.New(msg)
		}
	}

	if a.NativeWatch {
		return a.runNative(runCtx, cmd, cli, canonicalWorkspace, isNewChat)
	}

	args := a.BuildArgs(cmd)
	proc := exec.CommandContext(runCtx, cli, args...)
	if canonicalWorkspace != "" {
		proc.Dir = canonicalWorkspace
	}
	proc.Env = append(os.Environ(), "CI=true")

	prompt := BuildPrompt(cmd.Spec)
	proc.Stdin = strings.NewReader(prompt)

	var stdout, stderr bytes.Buffer
	proc.Stderr = &stderr

	stdoutPipe, err := proc.StdoutPipe()
	if err != nil {
		return runtime.WorkerResult{Status: protocol.StatusFailed, Summary: err.Error()}, err
	}
	start := time.Now()
	if err := proc.Start(); err != nil {
		return runtime.WorkerResult{Status: protocol.StatusFailed, Summary: err.Error()}, err
	}

	var sidMu sync.Mutex
	liveSessionID := strings.TrimSpace(cmd.WorkerSessionID)
	syncDesktop := func(sid string, writeIndex bool) {
		if sid == "" {
			return
		}
		syncCtx, syncCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer syncCancel()
		_, _ = resolveOrSyncCodexDesktop(syncCtx, map[string]any{
			"mode":        "sync",
			"workspace":   canonicalWorkspace,
			"session_id":  sid,
			"chat_title":  cmd.EffectiveChatTitle(),
			"is_new":      isNewChat,
			"write_index": writeIndex,
		})
	}

	live := monitor.FromContext(ctx)
	scanner := bufio.NewScanner(stdoutPipe)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	var syncedInitial bool
	for scanner.Scan() {
		line := scanner.Bytes()
		stdout.Write(line)
		stdout.WriteByte('\n')
		live.Raw(line)

		var ev rawCodexEvent
		if err := json.Unmarshal(bytes.TrimSpace(line), &ev); err == nil && ev.ThreadID != "" {
			sidMu.Lock()
			liveSessionID = ev.ThreadID
			sidMu.Unlock()
			if !syncedInitial {
				syncedInitial = true
				syncDesktop(ev.ThreadID, true)
			}
		}
	}

	runErr := proc.Wait()
	res, parseErr := ParseStreamJSONL(stdout.Bytes(), stderr.Bytes(), runErr, liveSessionID)
	if res.WorkerSessionID != "" {
		syncDesktop(res.WorkerSessionID, !syncedInitial)
	}
	if resumeID := strings.TrimSpace(cmd.WorkerSessionID); resumeID != "" {
		// The stream does not say whether its usage covers only this turn.
		res.Usage = resumedUsage(sessionsRoot(a.SessionsDir), resumeID, start)
	}
	return res, parseErr
}

type rawCodexEvent struct {
	Type     string `json:"type"`
	ThreadID string `json:"thread_id,omitempty"`
	Model    string `json:"model,omitempty"`
	Message  string `json:"message,omitempty"`
	Error    *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
	Item *struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content,omitempty"`
	} `json:"item,omitempty"`
	Payload *struct {
		Type             string `json:"type"`
		LastAgentMessage string `json:"last_agent_message,omitempty"`
	} `json:"payload,omitempty"`
	Usage *struct {
		InputTokens       int `json:"input_tokens"`
		CachedInputTokens int `json:"cached_input_tokens"`
		OutputTokens      int `json:"output_tokens"`
		OutputDetails     *struct {
			ReasoningTokens int `json:"reasoning_tokens"`
		} `json:"output_tokens_details,omitempty"`
	} `json:"usage,omitempty"`
}

func ParseStreamJSONL(stdout, stderr []byte, exitErr error, fallbackSessionID string) (runtime.WorkerResult, error) {
	res := runtime.WorkerResult{
		WorkerSessionID: fallbackSessionID,
		ObservedModel:   "unknown",
	}

	var lastMessage string // earlier messages are progress notes, not the answer
	var turnCompleted bool
	var turnFailedMsg string

	scanner := bufio.NewScanner(bytes.NewReader(stdout))
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev rawCodexEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			continue
		}
		if ev.ThreadID != "" {
			res.WorkerSessionID = ev.ThreadID
		}
		if ev.Model != "" {
			res.ObservedModel = ev.Model
		}
		switch ev.Type {
		case "item.completed":
			if ev.Item != nil && (ev.Item.Type == "agent_message" || ev.Item.Type == "message") {
				text := strings.TrimSpace(ev.Item.Text)
				if text == "" {
					var parts []string
					for _, c := range ev.Item.Content {
						if t := strings.TrimSpace(c.Text); t != "" {
							parts = append(parts, t)
						}
					}
					text = strings.Join(parts, "\n")
				}
				if text != "" {
					lastMessage = text
				}
			}
		case "event_msg":
			if ev.Payload != nil && ev.Payload.Type == "task_complete" && strings.TrimSpace(ev.Payload.LastAgentMessage) != "" {
				turnCompleted = true
				lastMessage = strings.TrimSpace(ev.Payload.LastAgentMessage)
			}
		case "turn.completed":
			turnCompleted = true
			if ev.Usage != nil {
				thinking := 0
				if ev.Usage.OutputDetails != nil {
					thinking = ev.Usage.OutputDetails.ReasoningTokens
				}
				res.Usage = &protocol.Usage{
					InputTokens:     ev.Usage.InputTokens,
					OutputTokens:    ev.Usage.OutputTokens,
					ThinkingTokens:  thinking,
					CacheReadTokens: ev.Usage.CachedInputTokens,
					TotalTokens:     ev.Usage.InputTokens + ev.Usage.OutputTokens,
				}
			}
		case "turn.failed", "error":
			turnCompleted = false
			if ev.Error != nil && ev.Error.Message != "" {
				turnFailedMsg = ev.Error.Message
			} else if ev.Message != "" {
				turnFailedMsg = ev.Message
			} else {
				turnFailedMsg = "codex reported turn.failed"
			}
		}
	}

	res.Summary = lastMessage

	if turnFailedMsg != "" {
		res.Status = protocol.StatusFailed
		res.Summary = turnFailedMsg
		return res, errors.New(turnFailedMsg)
	}
	if exitErr != nil {
		res.Status = protocol.StatusFailed
		errText := strings.TrimSpace(string(stderr))
		if errText == "" {
			errText = exitErr.Error()
		}
		if strings.TrimSpace(res.Summary) != "" {
			res.Summary = fmt.Sprintf("%s (process exit error: %s)", res.Summary, errText)
		} else {
			res.Summary = errText
		}
		return res, fmt.Errorf("codex process failed: %w", exitErr)
	}
	if !turnCompleted || strings.TrimSpace(res.Summary) == "" {
		res.Status = protocol.StatusFailed
		msg := "incomplete codex stream: missing turn.completed or empty agent message"
		res.Summary = msg
		return res, errors.New(msg)
	}

	res.Status = protocol.StatusSucceeded
	return res, nil
}

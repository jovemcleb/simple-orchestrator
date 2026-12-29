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
	goruntime "runtime"
	"strings"
	"sync"
	"time"

	"github.com/jovemcleb/simple-orchestrator/internal/monitor"
	"github.com/jovemcleb/simple-orchestrator/internal/protocol"
	"github.com/jovemcleb/simple-orchestrator/internal/providers/codex"
	"github.com/jovemcleb/simple-orchestrator/internal/runtime"
)

type Adapter struct {
	mu                  sync.Mutex
	CLIPath             string
	MCPConfigPath       string
	AutoSkipHeadlessMCP bool
	AfterIsolateHook    func(configPath string)
	// NativeWatch opens the interactive `agy -i` screen in its own window
	// (--watch-native) instead of the headless stream-json print mode.
	NativeWatch  bool
	Launch       codex.NativeLauncher
	Probe        TurnProbe
	SyncIDE      func(sid string, notifyUI bool)
	PollInterval time.Duration
	// NoFinalGrace is how long an idle turn without a final answer must persist
	// before it counts as a failure. ConversationOpen is replaceable in tests.
	NoFinalGrace     time.Duration
	ConversationOpen func(sessionID string) bool
}

func NewAdapter(cliPath, mcpConfigPath string, autoSkipMCP bool) *Adapter {
	if strings.TrimSpace(cliPath) == "" {
		if p, err := exec.LookPath("agy"); err == nil {
			cliPath = p
		} else if goruntime.GOOS == "windows" {
			home, _ := os.UserHomeDir()
			cliPath = filepath.Join(home, "AppData", "Local", "agy", "bin", "agy.EXE")
		} else {
			cliPath = "agy"
		}
	}
	if strings.TrimSpace(mcpConfigPath) == "" {
		home, _ := os.UserHomeDir()
		mcpConfigPath = filepath.Join(home, ".gemini", "config", "mcp_config.json")
	}
	return &Adapter{
		CLIPath:             cliPath,
		MCPConfigPath:       mcpConfigPath,
		AutoSkipHeadlessMCP: autoSkipMCP,
	}
}

func (a *Adapter) BuildArgs(cmd protocol.CommandEnvelope) []string {
	timeoutSec := cmd.Profile.TimeoutSeconds
	if timeoutSec < 0 {
		timeoutSec = 0
	}
	args := []string{
		"--output-format", "stream-json",
		"--input-format", "stream-json",
	}
	if cmd.Profile.ReadOnly {
		args = append(args, "--mode", "plan", "--sandbox")
	} else {
		args = append(args, "--mode", "auto", "--dangerously-skip-permissions")
	}
	args = append(args,
		"--disable-slash-commands",
		"--print-timeout", fmt.Sprintf("%ds", timeoutSec),
	)
	if strings.TrimSpace(cmd.WorkerSessionID) != "" {
		args = append(args, "--conversation", strings.TrimSpace(cmd.WorkerSessionID))
	}
	if strings.TrimSpace(cmd.WorkerProject) != "" {
		args = append(args, "--project", strings.TrimSpace(cmd.WorkerProject))
	}
	args = append(args, modelArgs(cmd.Profile)...)
	return args
}

func (a *Adapter) RunTask(ctx context.Context, cmd protocol.CommandEnvelope) (res runtime.WorkerResult, retErr error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	runCtx := ctx
	var cancel context.CancelFunc = func() {}
	if cmd.Profile.TimeoutSeconds > 0 {
		outerTimeout := time.Duration(cmd.Profile.TimeoutSeconds+30) * time.Second
		runCtx, cancel = context.WithTimeout(ctx, outerTimeout)
	}
	defer cancel()

	if a.NativeWatch {
		// Uma execução sem tela interrompida pode ter deixado os MCPs vazios.
		if err := RecoverGlobalMCPConfig(a.MCPConfigPath); err != nil {
			monitor.FromContext(ctx).Line("Aviso: não foi possível recuperar a configuração de MCPs: " + err.Error())
		}
	}
	if a.AutoSkipHeadlessMCP && !a.NativeWatch {
		_, restore, err := IsolateGlobalMCPConfig(runCtx, a.MCPConfigPath)
		if err != nil {
			return runtime.WorkerResult{Status: protocol.StatusFailed, Summary: err.Error()}, err
		}
		defer func() {
			if _, restoreErr := restore(); restoreErr != nil {
				res.Status = protocol.StatusFailed
				if res.Summary == "" {
					res.Summary = restoreErr.Error()
				} else {
					res.Summary = fmt.Sprintf("%s; restore error: %v", res.Summary, restoreErr)
				}
				retErr = errors.Join(retErr, restoreErr)
			}
		}()
		if a.AfterIsolateHook != nil {
			a.AfterIsolateHook(a.MCPConfigPath)
		}
	}

	isNewChat := strings.TrimSpace(cmd.WorkerSessionID) == "" && strings.TrimSpace(cmd.WorkerChat) == ""
	if resolved, err := resolveOrSyncAntigravityIDE(context.Background(), map[string]any{
		"mode":       "resolve",
		"workspace":  cmd.Workspace,
		"project":    cmd.WorkerProject,
		"chat":       cmd.WorkerChat,
		"session_id": cmd.WorkerSessionID,
	}); err != nil {
		if strings.TrimSpace(cmd.WorkerChat) != "" {
			return runtime.WorkerResult{Status: protocol.StatusFailed, Summary: err.Error()}, err
		}
	} else {
		if pid, _ := resolved["project_id"].(string); strings.TrimSpace(pid) != "" && strings.TrimSpace(cmd.WorkerProject) == "" {
			cmd.WorkerProject = strings.TrimSpace(pid)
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
	if a.NativeWatch {
		syncNative := a.SyncIDE
		if syncNative == nil {
			syncNative = func(sid string, notifyUI bool) {
				syncCtx, syncCancel := context.WithTimeout(context.Background(), 45*time.Second)
				defer syncCancel()
				_, _ = resolveOrSyncAntigravityIDE(syncCtx, map[string]any{
					"mode":       "sync",
					"workspace":  cmd.Workspace,
					"project":    cmd.WorkerProject,
					"session_id": sid,
					"chat_title": cmd.EffectiveChatTitle(),
					"is_new":     isNewChat,
					"notify_ui":  notifyUI,
				})
			}
		}
		return a.runNative(runCtx, cmd, cli, isNewChat, syncNative)
	}
	args := a.BuildArgs(cmd)
	proc := exec.CommandContext(runCtx, cli, args...)
	if strings.TrimSpace(cmd.Workspace) != "" {
		proc.Dir = cmd.Workspace
	}
	proc.Env = append(os.Environ(), "CI=true")

	// O nonce localiza este turno no transcript, a única fonte do modelo real no modo sem tela.
	nonce := fmt.Sprintf("myo-attempt-%s-%s-%s-%d", cmd.RunID, cmd.TaskID, cmd.AttemptID, time.Now().UnixNano())
	prompt := codex.BuildPrompt(cmd.Spec) + "\n[" + nonce + "]"
	inputLine, err := json.Marshal(map[string]any{
		"event": "user",
		"message": map[string]string{
			"content": prompt,
		},
	})
	if err != nil {
		return runtime.WorkerResult{Status: protocol.StatusFailed}, err
	}

	proc.Stdin = bytes.NewReader(append(inputLine, '\n'))
	var stdout, stderr bytes.Buffer
	proc.Stderr = &stderr

	stdoutPipe, err := proc.StdoutPipe()
	if err != nil {
		return runtime.WorkerResult{Status: protocol.StatusFailed, Summary: err.Error()}, err
	}
	if err := proc.Start(); err != nil {
		return runtime.WorkerResult{Status: protocol.StatusFailed, Summary: err.Error()}, err
	}

	var sidMu sync.Mutex
	liveSessionID := strings.TrimSpace(cmd.WorkerSessionID)
	syncIDE := func(sid string, notifyUI bool) {
		if sid == "" {
			return
		}
		syncTimeout := 5 * time.Second
		if notifyUI {
			syncTimeout = 45 * time.Second
		}
		syncCtx, syncCancel := context.WithTimeout(context.Background(), syncTimeout)
		defer syncCancel()
		_, _ = resolveOrSyncAntigravityIDE(syncCtx, map[string]any{
			"mode":       "sync",
			"workspace":  cmd.Workspace,
			"project":    cmd.WorkerProject,
			"session_id": sid,
			"chat_title": cmd.EffectiveChatTitle(),
			"is_new":     isNewChat,
			"notify_ui":  notifyUI,
		})
	}

	stopSync := make(chan struct{})
	var syncWG sync.WaitGroup
	syncWG.Add(1)
	go func() {
		defer syncWG.Done()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopSync:
				return
			case <-ticker.C:
				sidMu.Lock()
				sid := liveSessionID
				sidMu.Unlock()
				syncIDE(sid, false)
			}
		}
	}()

	live := monitor.FromContext(ctx)
	scanner := bufio.NewScanner(stdoutPipe)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	var syncedInitial bool
	for scanner.Scan() {
		line := scanner.Bytes()
		stdout.Write(line)
		stdout.WriteByte('\n')
		live.Raw(line)

		var ev rawAGYEvent
		if err := json.Unmarshal(bytes.TrimSpace(line), &ev); err == nil && ev.ConversationID != "" {
			sidMu.Lock()
			liveSessionID = ev.ConversationID
			sidMu.Unlock()
			if !syncedInitial {
				syncedInitial = true
				syncIDE(ev.ConversationID, true)
			}
		}
	}

	runErr := proc.Wait()
	close(stopSync)
	syncWG.Wait()

	res, parseErr := ParseStreamJSONL(stdout.Bytes(), stderr.Bytes(), runErr, liveSessionID)
	if res.WorkerSessionID != "" {
		syncIDE(res.WorkerSessionID, true)
	}
	if !isNewChat {
		// The stream does not say whether its usage covers only this turn.
		res.Usage = resumedUsage(defaultAGYBaseDir(), res.WorkerSessionID, nonce)
	}
	if parseErr == nil {
		if err := verifyHeadlessModel(&res, cmd.Profile, defaultAGYBaseDir(), nonce); err != nil {
			return res, err
		}
	}
	return res, parseErr
}

type rawAGYEvent struct {
	Event          string `json:"event"`
	ConversationID string `json:"conversation_id,omitempty"`
	Model          string `json:"model,omitempty"`
	Result         *struct {
		ConversationID string          `json:"conversation_id"`
		Status         string          `json:"status"`
		Response       string          `json:"response"`
		NumTurns       int             `json:"num_turns"`
		Usage          *protocol.Usage `json:"usage,omitempty"`
	} `json:"result,omitempty"`
}

func ParseStreamJSONL(stdout, stderr []byte, exitErr error, fallbackSessionID string) (runtime.WorkerResult, error) {
	res := runtime.WorkerResult{
		WorkerSessionID: fallbackSessionID,
		ObservedModel:   "unknown",
	}

	stderrStr := string(stderr)
	timeoutReported := strings.Contains(strings.ToLower(stderrStr), "print timeout")

	var resultCount int
	var finalStatus string
	var finalResponse string
	var observedModels []string

	scanner := bufio.NewScanner(bytes.NewReader(stdout))
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev rawAGYEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			continue
		}
		if ev.ConversationID != "" {
			res.WorkerSessionID = ev.ConversationID
		}
		if m := strings.TrimSpace(ev.Model); m != "" {
			observedModels = appendUniqueModel(observedModels, m)
			res.ObservedModel = strings.Join(observedModels, " -> ")
		}
		if ev.Event == "result" && ev.Result != nil {
			resultCount++
			if ev.Result.ConversationID != "" {
				res.WorkerSessionID = ev.Result.ConversationID
			}
			finalStatus = ev.Result.Status
			finalResponse = strings.TrimSpace(ev.Result.Response)
			res.Usage = ev.Result.Usage
		}
	}

	if exitErr != nil {
		res.Status = protocol.StatusFailed
		msg := strings.TrimSpace(stderrStr)
		if msg == "" {
			msg = exitErr.Error()
		}
		res.Summary = msg
		return res, fmt.Errorf("antigravity process failed: %w", exitErr)
	}
	if timeoutReported {
		res.Status = protocol.StatusFailed
		res.Summary = "antigravity reported print timeout on stderr"
		return res, errors.New(res.Summary)
	}
	if resultCount != 1 || finalStatus != "SUCCESS" || finalResponse == "" {
		res.Status = protocol.StatusFailed
		res.Summary = fmt.Sprintf("antigravity incomplete or failed result (count=%d status=%q empty_response=%v)",
			resultCount, finalStatus, finalResponse == "")
		return res, errors.New(res.Summary)
	}

	res.Status = protocol.StatusSucceeded
	res.Summary = finalResponse
	return res, nil
}

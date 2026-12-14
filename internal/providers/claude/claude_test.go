package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jovemcleb/simple-orchestrator/internal/protocol"
	"github.com/jovemcleb/simple-orchestrator/internal/providers/codex"
)

func baseCmd(workspace string) protocol.CommandEnvelope {
	return protocol.CommandEnvelope{
		Action:           protocol.ActionDelegate,
		RunID:            "run-claude-1",
		TaskID:           "task-1",
		AttemptID:        "att-1",
		MaestraProvider:  protocol.ProviderAntigravity,
		MaestraSessionID: "agy-sess-1",
		WorkerProvider:   protocol.ProviderClaude,
		Workspace:        workspace,
		Profile: protocol.Profile{
			RequestedModel: "sonnet",
			Effort:         "medium",
			ReadOnly:       true,
		},
		Spec: protocol.TaskSpec{
			Target:      "README.md",
			Change:      `check "a" & b | c`,
			Constraints: "Somente leitura",
			Acceptance:  "OK",
			Prompt:      "line1\nline2",
		},
	}
}

func TestEncodeProjectDir(t *testing.T) {
	t.Parallel()
	got := encodeProjectDir(`C:\Users\Caleb Lima\AppData\Local\Temp\myo-claude-spike`)
	want := "C--Users-Caleb-Lima-AppData-Local-Temp-myo-claude-spike"
	if got != want {
		t.Fatalf("encodeProjectDir = %q, want %q", got, want)
	}
}

func TestTrackerHeadless_SuccessAndUsage(t *testing.T) {
	t.Parallel()
	tr := newTracker("sonnet")
	lines := []string{
		`{"type":"system","subtype":"hook_started","session_id":"s1"}`,
		`{"type":"system","subtype":"init","session_id":"s1","model":"claude-sonnet-5-5"}`,
		`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"text","text":"MYO_CLAUDE_OK"}],"usage":{"input_tokens":2,"cache_creation_input_tokens":100,"cache_read_input_tokens":50,"output_tokens":10}}}`,
		`{"type":"result","subtype":"success","is_error":false,"terminal_reason":"completed","stop_reason":"end_turn","result":"MYO_CLAUDE_OK","model_usage_since_last_result":{"claude-sonnet-5-5":{"inputTokens":2,"outputTokens":10,"cacheReadInputTokens":50,"cacheCreationInputTokens":100,"thinkingTokens":3}}}`,
	}
	for _, l := range lines {
		tr.feedHeadless([]byte(l))
	}
	res, err := tr.result("s1")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if res.Status != protocol.StatusSucceeded || res.Summary != "MYO_CLAUDE_OK" || res.ObservedModel != "claude-sonnet-5-5" {
		t.Fatalf("res=%+v", res)
	}
	if res.Usage == nil || res.Usage.InputTokens != 152 || res.Usage.OutputTokens != 10 || res.Usage.CacheReadTokens != 50 || res.Usage.ThinkingTokens != 3 || res.Usage.TotalTokens != 162 {
		t.Fatalf("usage=%+v", res.Usage)
	}
}

func TestTrackerHeadless_Probe2Regression_SubtypeSuccessWithIsErrorFails(t *testing.T) {
	t.Parallel()
	tr := newTracker("modelo-inexistente-r04")
	lines := []string{
		`{"type":"system","subtype":"init","session_id":"s1","model":"modelo-inexistente-r04"}`,
		`{"type":"assistant","is_api_error_message":true,"error":"model_not_found","api_error_status":404,"message":{"model":"<synthetic>","content":[{"type":"text","text":"There's an issue with the selected model"}]}}`,
		`{"type":"result","subtype":"success","is_error":true,"terminal_reason":"api_error","api_error_status":404,"result":"There's an issue with the selected model (modelo-inexistente-r04)."}`,
	}
	for _, l := range lines {
		tr.feedHeadless([]byte(l))
	}
	res, err := tr.result("s1")
	if err == nil || res.Status != protocol.StatusFailed {
		t.Fatalf("expected failure when is_error=true despite subtype=success, got res=%+v err=%v", res, err)
	}
	if !strings.Contains(res.Summary, "selected model") {
		t.Fatalf("unexpected summary: %q", res.Summary)
	}
}

func TestTrackerSession_ToolUseDoesNotFinishAndEndTurnDoes(t *testing.T) {
	t.Parallel()
	tr := newTracker("sonnet")
	toolStep := `{"type":"assistant","message":{"model":"claude-sonnet-5-5","stop_reason":"tool_use","content":[{"type":"text","text":"Lendo arquivo"},{"type":"tool_use"}],"usage":{"input_tokens":10,"output_tokens":5}}}`
	tr.feedSessionLine([]byte(toolStep))
	if tr.decided() {
		t.Fatal("tool_use step must not finish the turn")
	}

	finalStep := `{"type":"assistant","message":{"model":"claude-sonnet-5-5","stop_reason":"end_turn","content":[{"type":"text","text":"MYO_FINAL_OK"}],"usage":{"input_tokens":20,"output_tokens":8}}}`
	tr.feedSessionLine([]byte(finalStep))
	if !tr.decided() {
		t.Fatal("end_turn without tool_use must finish the turn")
	}
	res, err := tr.result("sid-1")
	if err != nil || res.Status != protocol.StatusSucceeded || res.Summary != "MYO_FINAL_OK" || res.ObservedModel != "claude-sonnet-5-5" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if res.Usage == nil || res.Usage.InputTokens != 30 || res.Usage.OutputTokens != 13 || res.Usage.TotalTokens != 43 {
		t.Fatalf("usage=%+v", res.Usage)
	}
}

func TestRunNative_SuccessAndPromptSpecialCharsPreserved(t *testing.T) {
	t.Parallel()
	claudeDir := t.TempDir()
	workspace := filepath.Join(t.TempDir(), "my project")
	_ = os.MkdirAll(workspace, 0o755)
	projectDir := filepath.Join(claudeDir, "projects", encodeProjectDir(workspace))
	_ = os.MkdirAll(projectDir, 0o755)

	var gotArgv []string
	exited := make(chan struct{})
	a := &Adapter{
		CLIPath:      "claude.exe",
		NativeWatch:  true,
		ClaudeDir:    claudeDir,
		PollInterval: 10 * time.Millisecond,
		Launch: func(dir string, argv []string) (<-chan struct{}, func(), error) {
			gotArgv = append([]string(nil), argv...)
			// Extract --session-id value to write the matching JSONL.
			var sid string
			for i := 0; i+1 < len(argv); i++ {
				if argv[i] == "--session-id" {
					sid = argv[i+1]
				}
			}
			go func() {
				time.Sleep(25 * time.Millisecond)
				line := `{"type":"assistant","message":{"model":"claude-sonnet-5-5","stop_reason":"end_turn","content":[{"type":"text","text":"MYO_NATIVE_OK"}],"usage":{"input_tokens":12,"output_tokens":4}}}` + "\n"
				_ = os.WriteFile(filepath.Join(projectDir, sid+".jsonl"), []byte(line), 0o644)
			}()
			return exited, func() {}, nil
		},
	}

	cmd := baseCmd(workspace)
	res, err := a.RunTask(context.Background(), cmd)
	if err != nil || res.Status != protocol.StatusSucceeded || res.Summary != "MYO_NATIVE_OK" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	joined := strings.Join(gotArgv, " ")
	for _, want := range []string{"--model sonnet", "--effort medium", "--permission-mode plan", "-- "} {
		if !strings.Contains(joined, want) {
			t.Fatalf("argv missing %q: %v", want, gotArgv)
		}
	}
	lastArg := gotArgv[len(gotArgv)-1]
	wantPrompt := codex.BuildPrompt(cmd.Spec)
	if lastArg != wantPrompt {
		t.Fatalf("prompt mangled: got %q want %q", lastArg, wantPrompt)
	}
}

func TestRunNative_SilentModelSwitchKillsWindowAndFails(t *testing.T) {
	t.Parallel()
	claudeDir := t.TempDir()
	workspace := filepath.Join(t.TempDir(), "ws")
	_ = os.MkdirAll(workspace, 0o755)
	projectDir := filepath.Join(claudeDir, "projects", encodeProjectDir(workspace))
	_ = os.MkdirAll(projectDir, 0o755)

	var killed atomic.Bool
	exited := make(chan struct{})
	a := &Adapter{
		CLIPath:      "claude.exe",
		NativeWatch:  true,
		ClaudeDir:    claudeDir,
		PollInterval: 10 * time.Millisecond,
		Launch: func(dir string, argv []string) (<-chan struct{}, func(), error) {
			var sid string
			for i := 0; i+1 < len(argv); i++ {
				if argv[i] == "--session-id" {
					sid = argv[i+1]
				}
			}
			go func() {
				time.Sleep(20 * time.Millisecond)
				line := `{"type":"assistant","message":{"model":"claude-opus-5-5","stop_reason":"end_turn","content":[{"type":"text","text":"WRONG_MODEL"}]}}` + "\n"
				_ = os.WriteFile(filepath.Join(projectDir, sid+".jsonl"), []byte(line), 0o644)
			}()
			return exited, func() { killed.Store(true) }, nil
		},
	}

	cmd := baseCmd(workspace)
	cmd.Profile.RequestedModel = "sonnet"
	res, err := a.RunTask(context.Background(), cmd)
	if err == nil || res.Status != protocol.StatusFailed || !killed.Load() {
		t.Fatalf("expected kill+fail on silent model switch, got res=%+v err=%v killed=%v", res, err, killed.Load())
	}
	if !strings.Contains(res.Summary, "R04") {
		t.Fatalf("expected R04 in summary, got %q", res.Summary)
	}
}

func TestRunNative_WindowClosedBeforeCompletionFails(t *testing.T) {
	t.Parallel()
	exited := make(chan struct{})
	a := &Adapter{
		CLIPath:      "claude.exe",
		NativeWatch:  true,
		ClaudeDir:    t.TempDir(),
		PollInterval: 10 * time.Millisecond,
		Launch: func(dir string, argv []string) (<-chan struct{}, func(), error) {
			close(exited)
			return exited, func() {}, nil
		},
	}
	res, err := a.RunTask(context.Background(), baseCmd(t.TempDir()))
	if err == nil || res.Status != protocol.StatusFailed || !strings.Contains(res.Summary, "fechada") {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestRunNative_TimeoutKillsWindowAndFails(t *testing.T) {
	t.Parallel()
	var killed atomic.Bool
	exited := make(chan struct{})
	a := &Adapter{
		CLIPath:      "claude.exe",
		NativeWatch:  true,
		ClaudeDir:    t.TempDir(),
		PollInterval: 10 * time.Millisecond,
		Launch: func(dir string, argv []string) (<-chan struct{}, func(), error) {
			return exited, func() { killed.Store(true) }, nil
		},
	}
	cmd := baseCmd(t.TempDir())
	cmd.Profile.TimeoutSeconds = 1
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()

	res, err := a.RunTask(ctx, cmd)
	if err == nil || res.Status != protocol.StatusFailed || !killed.Load() {
		t.Fatalf("expected timeout kill+fail, got res=%+v err=%v killed=%v", res, err, killed.Load())
	}
}

func TestRunNative_ResumeIgnoresPriorTurns(t *testing.T) {
	t.Parallel()
	claudeDir := t.TempDir()
	workspace := filepath.Join(t.TempDir(), "ws")
	_ = os.MkdirAll(workspace, 0o755)
	projectDir := filepath.Join(claudeDir, "projects", encodeProjectDir(workspace))
	_ = os.MkdirAll(projectDir, 0o755)

	sid := "11111111-2222-3333-4444-555555555555"
	jsonlPath := filepath.Join(projectDir, sid+".jsonl")
	oldLine := `{"type":"assistant","message":{"model":"claude-sonnet-5-5","stop_reason":"end_turn","content":[{"type":"text","text":"OLD_TURN_DO_NOT_RETURN"}]}}` + "\n"
	if err := os.WriteFile(jsonlPath, []byte(oldLine), 0o644); err != nil {
		t.Fatal(err)
	}

	exited := make(chan struct{})
	a := &Adapter{
		CLIPath:      "claude.exe",
		NativeWatch:  true,
		ClaudeDir:    claudeDir,
		PollInterval: 10 * time.Millisecond,
		Launch: func(dir string, argv []string) (<-chan struct{}, func(), error) {
			go func() {
				time.Sleep(30 * time.Millisecond)
				f, _ := os.OpenFile(jsonlPath, os.O_APPEND|os.O_WRONLY, 0o644)
				if f != nil {
					_, _ = f.WriteString(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","stop_reason":"end_turn","content":[{"type":"text","text":"NEW_TURN_OK"}]}}` + "\n")
					_ = f.Close()
				}
			}()
			return exited, func() {}, nil
		},
	}

	cmd := baseCmd(workspace)
	cmd.WorkerSessionID = sid
	res, err := a.RunTask(context.Background(), cmd)
	if err != nil || res.Status != protocol.StatusSucceeded || res.Summary != "NEW_TURN_OK" {
		t.Fatalf("expected NEW_TURN_OK ignoring old turn, got res=%+v err=%v", res, err)
	}
}

func TestRunNative_RefusesOpenSessionBeforeLaunch(t *testing.T) {
	t.Parallel()
	claudeDir := t.TempDir()
	sessionsDir := filepath.Join(claudeDir, "sessions")
	_ = os.MkdirAll(sessionsDir, 0o755)

	sid := "a53c1b68-4b62-4d07-8e69-0a80b987d1ab"
	meta, _ := json.Marshal(map[string]any{"pid": 16892, "sessionId": sid})
	if err := os.WriteFile(filepath.Join(sessionsDir, "16892.json"), meta, 0o644); err != nil {
		t.Fatal(err)
	}

	var launched atomic.Bool
	a := &Adapter{
		CLIPath:      "claude.exe",
		NativeWatch:  true,
		ClaudeDir:    claudeDir,
		ProcessAlive: func(pid int) bool { return pid == 16892 },
		Launch: func(dir string, argv []string) (<-chan struct{}, func(), error) {
			launched.Store(true)
			return make(chan struct{}), func() {}, nil
		},
	}

	cmd := baseCmd(t.TempDir())
	cmd.WorkerSessionID = sid
	res, err := a.RunTask(context.Background(), cmd)
	if err == nil || res.Status != protocol.StatusFailed || launched.Load() || !strings.Contains(res.Summary, "já está aberta") {
		t.Fatalf("expected refusal before launching, got res=%+v err=%v launched=%v", res, err, launched.Load())
	}
}

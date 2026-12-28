package antigravity

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jovemcleb/simple-orchestrator/internal/protocol"
	"github.com/jovemcleb/simple-orchestrator/internal/runtime"
)

type scriptedProbe struct {
	mu     sync.Mutex
	states []agyTurnState
	calls  int
	nonce  string
}

func (p *scriptedProbe) probe(_ context.Context, nonce string, _ time.Time, _ string) (agyTurnState, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nonce = nonce
	i := p.calls
	if i >= len(p.states) {
		i = len(p.states) - 1
	}
	p.calls++
	return p.states[i], nil
}

func running() agyTurnState {
	return agyTurnState{ConversationID: "conv-1", FoundInput: true, Status: "CASCADE_RUN_STATUS_RUNNING", NotFullyIdle: true}
}

func idle(steps ...agyStep) agyTurnState {
	return agyTurnState{ConversationID: "conv-1", FoundInput: true, Status: "CASCADE_RUN_STATUS_IDLE", Steps: steps}
}

func finalStep(text string) agyStep {
	return agyStep{Type: "PLANNER_RESPONSE", Status: "DONE", Content: text, InputTokens: 100, OutputTokens: 5, CacheReadTokens: 50}
}

type nativeHarness struct {
	a       *Adapter
	argv    []string
	killed  atomic.Bool
	synced  []string
	exitNow bool
}

func newHarness(states ...agyTurnState) (*nativeHarness, *scriptedProbe) {
	h := &nativeHarness{a: NewAdapter(`C:\agy.exe`, "", true)}
	p := &scriptedProbe{states: states}
	h.a.NativeWatch = true
	h.a.MCPConfigPath = "" // nunca tocar na configuração real do usuário
	h.a.PollInterval = 10 * time.Millisecond
	h.a.NoFinalGrace = 40 * time.Millisecond
	h.a.ConversationOpen = func(string) bool { return false }
	h.a.Probe = p.probe
	h.a.SyncIDE = func(sid string, _ bool) { h.synced = append(h.synced, sid) }
	h.a.Launch = func(dir string, argv []string) (<-chan struct{}, func(), error) {
		h.argv = argv
		ch := make(chan struct{})
		if h.exitNow {
			close(ch)
		}
		return ch, func() { h.killed.Store(true) }, nil
	}
	return h, p
}

func nativeCmd() protocol.CommandEnvelope {
	return protocol.CommandEnvelope{
		RunID: "r", TaskID: "t", AttemptID: "a", Workspace: `C:\w`,
		Profile: protocol.Profile{RequestedModel: "gemini-3.8-flash-high", Effort: "low"},
		Spec:    protocol.TaskSpec{Target: "x", Change: `ler "a" & b`, Acceptance: "OK"},
	}
}

func TestRunNative_SucceedsWhenIdleWithFinalAnswer(t *testing.T) {
	final := finalStep("MYO_OK")
	final.Model = "gemini-3.8-flash-low"
	h, p := newHarness(agyTurnState{}, running(), idle(agyStep{Type: "PLANNER_RESPONSE", Status: "DONE", ToolCalls: 1, Model: "gemini-3.8-flash-low", InputTokens: 10}, final))
	res, err := h.a.RunTask(context.Background(), nativeCmd())
	if err != nil || res.Status != protocol.StatusSucceeded || res.Summary != "MYO_OK" || res.WorkerSessionID != "conv-1" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if res.ObservedModel != "gemini-3.8-flash-low" {
		t.Errorf("ObservedModel = %q, want %q", res.ObservedModel, "gemini-3.8-flash-low")
	}
	if res.Usage == nil || res.Usage.InputTokens != 110 || res.Usage.CacheReadTokens != 50 || res.Usage.TotalTokens != 115 {
		t.Errorf("usage: %+v", res.Usage)
	}
	if h.killed.Load() {
		t.Error("window must stay open after success")
	}
	last := h.argv[len(h.argv)-1]
	if h.argv[len(h.argv)-2] != "-i" || !strings.Contains(last, `ler "a" & b`) || !strings.Contains(last, p.nonce) {
		t.Errorf("argv: %q", h.argv)
	}
	if strings.Contains(strings.Join(h.argv, " "), "stream-json") {
		t.Error("interactive mode must not use print/stream-json flags")
	}
	if len(h.synced) == 0 || h.synced[0] != "conv-1" {
		t.Errorf("UI sync not triggered: %v", h.synced)
	}
}

func TestRunNative_NotDoneWhileNotFullyIdleOrToolCallPending(t *testing.T) {
	notFully := idle(finalStep("parcial"))
	notFully.NotFullyIdle = true
	cases := []agyTurnState{
		running(),
		notFully,
		{ConversationID: "c", FoundInput: true, Status: "CASCADE_RUN_STATUS_IDLE", Steps: []agyStep{{Type: "GENERIC", Status: "RUNNING"}}},
		{ConversationID: "c", FoundInput: false, Status: "CASCADE_RUN_STATUS_IDLE", Steps: []agyStep{finalStep("x")}},
	}
	for i, st := range cases {
		if done, _, _ := turnOutcome(st); done {
			t.Errorf("case %d must not be done: %+v", i, st)
		}
	}
}

func TestRunNative_FailureCases(t *testing.T) {
	cases := map[string]agyTurnState{
		"error step":     idle(agyStep{Type: "GENERIC", Status: "ERROR", Content: "quota exceeded"}),
		"no final":       idle(agyStep{Type: "PLANNER_RESPONSE", Status: "DONE", ToolCalls: 2}),
		"killed":         {ConversationID: "c", Killed: true},
		"empty response": idle(finalStep("   ")),
	}
	for name, st := range cases {
		t.Run(name, func(t *testing.T) {
			h, _ := newHarness(st)
			res, err := h.a.RunTask(context.Background(), nativeCmd())
			if err == nil || res.Status != protocol.StatusFailed || !strings.Contains(res.Summary, "não concluiu") {
				t.Fatalf("res=%+v err=%v", res, err)
			}
		})
	}
}

func TestRunNative_WindowClosedAndTimeout(t *testing.T) {
	h, _ := newHarness(running())
	h.exitNow = true
	res, err := h.a.RunTask(context.Background(), nativeCmd())
	if err == nil || !strings.Contains(res.Summary, "fechada antes") {
		t.Fatalf("closed: res=%+v err=%v", res, err)
	}

	h2, _ := newHarness(running())
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	if _, err := h2.a.RunTask(ctx, nativeCmd()); err == nil || !h2.killed.Load() {
		t.Fatalf("timeout must fail and kill the window, err=%v killed=%v", err, h2.killed.Load())
	}
}

func TestRunNative_DoesNotIsolateGlobalMCP(t *testing.T) {
	h, _ := newHarness(idle(finalStep("ok")))
	called := false
	h.a.AfterIsolateHook = func(string) { called = true }
	if _, err := h.a.RunTask(context.Background(), nativeCmd()); err != nil {
		t.Fatal(err)
	}
	if called {
		t.Error("interactive mode must not isolate the global MCP config")
	}
}

func TestBuildInteractiveArgs_Resume(t *testing.T) {
	a := NewAdapter(`C:\agy.exe`, "", true)
	cmd := nativeCmd()
	cmd.WorkerSessionID = "conv-9"
	cmd.WorkerProject = "proj"
	j := strings.Join(a.buildInteractiveArgs(cmd, "P"), " ")
	for _, want := range []string{
		"--conversation conv-9",
		"--project proj",
		"--mode auto",
		"--dangerously-skip-permissions",
		`--settings {"model":"gemini-3.8-flash-low"}`,
		"--model gemini-3.8-flash-low",
		"--effort low",
		"-i P",
	} {
		if !strings.Contains(j, want) {
			t.Errorf("missing %q in %q", want, j)
		}
	}
}

// Observed in a real run: a SYSTEM_MESSAGE is written after the prompt while the
// summary still says IDLE, before the model answers. That must not end the turn.
func TestRunNative_SystemStepBeforeAnswerIsNotTheEnd(t *testing.T) {
	sys := agyStep{Type: "SYSTEM_MESSAGE", Status: "DONE", Content: "<SYSTEM_MESSAGE>"}
	h, _ := newHarness(idle(sys), idle(sys), idle(sys, finalStep("MYO_OK")))
	h.a.NoFinalGrace = time.Second
	res, err := h.a.RunTask(context.Background(), nativeCmd())
	if err != nil || res.Summary != "MYO_OK" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestRunNative_IdleWithoutAnswerFailsOnlyAfterGrace(t *testing.T) {
	h, p := newHarness(idle(agyStep{Type: "SYSTEM_MESSAGE", Status: "DONE"}))
	res, err := h.a.RunTask(context.Background(), nativeCmd())
	if err == nil || !strings.Contains(res.Summary, "sem resposta final") || p.calls < 3 {
		t.Fatalf("res=%+v err=%v calls=%d", res, err, p.calls)
	}
}

func TestRunNative_ResumeRefusedWhenConversationOpenInAnotherAgy(t *testing.T) {
	h, _ := newHarness(idle(finalStep("x")))
	h.a.ConversationOpen = func(string) bool { return true }
	cmd := nativeCmd()
	cmd.WorkerSessionID = "conv-open"
	res, err := h.a.RunTask(context.Background(), cmd)
	if err == nil || h.argv != nil || !strings.Contains(res.Summary, "já está aberta") {
		t.Fatalf("res=%+v err=%v argv=%v", res, err, h.argv)
	}
}

func TestRunNative_OrchestratorNeon_RejectsSilentFallbackToHydrogen(t *testing.T) {
	// Simulates settings.json defaulting to Hydrogen while caller asks for Orchestrator (Neon) + Effort "medium",
	// and step 1 comes back running on gemini-4-hydrogen-high while the turn is still RUNNING.
	h, _ := newHarness(agyTurnState{
		ConversationID: "conv-neon-fail",
		FoundInput:     true,
		Status:         "CASCADE_RUN_STATUS_RUNNING",
		NotFullyIdle:   true,
		Steps: []agyStep{
			{Type: "PLANNER_RESPONSE", Status: "DONE", Model: "gemini-4-hydrogen-high", InputTokens: 200, OutputTokens: 50},
		},
	})
	cmd := nativeCmd()
	cmd.Profile.RequestedModel = "gemini-pro-orchestrator-neon"
	cmd.Profile.Effort = "medium"

	res, err := h.a.RunTask(context.Background(), cmd)
	if err == nil {
		t.Fatalf("expected error on silent fallback to Hydrogen, got res=%+v", res)
	}
	if res.Status != protocol.StatusFailed {
		t.Fatalf("Status = %q, want %q", res.Status, protocol.StatusFailed)
	}
	if res.ObservedModel != "gemini-4-hydrogen-high" {
		t.Fatalf("ObservedModel = %q, want %q", res.ObservedModel, "gemini-4-hydrogen-high")
	}
	if !strings.Contains(res.Summary, "R04") && !strings.Contains(res.Summary, "substituição silenciosa") {
		t.Fatalf("Summary should cite R04 / silent substitution, got %q", res.Summary)
	}
	if !h.killed.Load() {
		t.Fatal("window must be killed immediately when a disallowed model starts")
	}
	joined := strings.Join(h.argv, " ")
	if slices.Contains(h.argv, "--effort") {
		t.Errorf("Orchestrator Neon must omit --effort, got argv: %q", h.argv)
	}
	for _, want := range []string{`"orchestrator":{"planner":"Gemini Neon (Medium)","executor":"Gemini Helium (Medium)"}`, "--model gemini-pro-orchestrator-neon"} {
		if !strings.Contains(joined, want) {
			t.Errorf("argv missing %q: %q", want, h.argv)
		}
	}
}

func TestRunNative_OrchestratorNeon_AllowsPlannerNeonThenExecutorHelium(t *testing.T) {
	final := finalStep("MYO_NEON_OK")
	final.Model = "gemini-helium-medium"
	h, _ := newHarness(
		running(),
		idle(
			agyStep{Type: "PLANNER_RESPONSE", Status: "DONE", ToolCalls: 1, Model: "gemini-4-neon-medium", InputTokens: 300, OutputTokens: 40},
			final,
		),
	)
	cmd := nativeCmd()
	cmd.Profile.RequestedModel = "gemini-pro-orchestrator-neon"
	cmd.Profile.Effort = "medium"

	res, err := h.a.RunTask(context.Background(), cmd)
	if err != nil || res.Status != protocol.StatusSucceeded || res.Summary != "MYO_NEON_OK" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if res.ObservedModel != "gemini-4-neon-medium -> gemini-helium-medium" {
		t.Fatalf("ObservedModel = %q, want %q", res.ObservedModel, "gemini-4-neon-medium -> gemini-helium-medium")
	}
	if h.killed.Load() {
		t.Fatal("window must stay open after valid Plan & Execute Orchestrator Neon completion")
	}
}

func TestRunNative_Orchestrator_RejectsIgnoredEffort(t *testing.T) {
	// The CLI ignores planner values it does not recognize and silently runs at high.
	h, _ := newHarness(agyTurnState{
		ConversationID: "conv-1", FoundInput: true, Status: "CASCADE_RUN_STATUS_RUNNING", NotFullyIdle: true,
		Steps: []agyStep{{Type: "PLANNER_RESPONSE", Status: "DONE", ToolCalls: 1, Model: "gemini-4-neon-high"}},
	})
	cmd := nativeCmd()
	cmd.Profile.RequestedModel = "orchestrator carbon"
	cmd.Profile.Effort = "low"
	res, err := h.a.RunTask(context.Background(), cmd)
	if err == nil || !h.killed.Load() || !strings.Contains(res.Summary, "gemini-pro-orchestrator, esforço low") {
		t.Fatalf("res=%+v err=%v killed=%v", res, err, h.killed.Load())
	}
}

func TestVerifyHeadlessModel(t *testing.T) {
	const nonce = "myo-attempt-now"
	profile := protocol.Profile{RequestedModel: "orchestrator neon", Effort: "low"}
	turn := func(input, model string) string {
		return `{"type":"USER_INPUT","content":"` + input + `"}` + "\n" + `{"type":"PLANNER_RESPONSE","status":"DONE","model":"` + model + `","content":"ok"}` + "\n"
	}
	tests := []struct {
		name, transcript, wantObserved string
		wantErr                        bool
	}{
		{"requested effort used", turn(nonce, "gemini-4-neon-low"), "gemini-4-neon-low", false},
		{"ignored effort fails despite the echoed slug", turn(nonce, "gemini-4-neon-high"), "gemini-4-neon-high", true},
		{"older turns are not judged", turn("antigo", "gemini-4-hydrogen-high") + turn(nonce, "gemini-4-neon-low"), "gemini-4-neon-low", false},
		{"no transcript reports unknown, not the echo", "", "unknown", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := t.TempDir()
			if tt.transcript != "" {
				p := transcriptPath(base, "conv-1", "transcript.jsonl")
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(tt.transcript), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			res := runtime.WorkerResult{WorkerSessionID: "conv-1", ObservedModel: "gemini-pro-orchestrator-neon", Status: protocol.StatusSucceeded}
			err := verifyHeadlessModel(&res, profile, base, nonce)
			if (err != nil) != tt.wantErr || res.ObservedModel != tt.wantObserved || (res.Status == protocol.StatusFailed) != tt.wantErr {
				t.Fatalf("res=%+v err=%v", res, err)
			}
		})
	}
}

func TestPythonTurnProbe_ReadsFullTranscriptWhenCompactIsTruncated(t *testing.T) {
	base := t.TempDir()
	cid := "conv-full-1"
	logsDir := filepath.Join(base, "brain", cid, ".system_generated", "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	nonce := "myo-attempt-run-1-task-1-att-1-12345"
	fullPrompt := strings.Repeat("A", 5000) + "\n[" + nonce + "]"
	fullAnswer := strings.Repeat("Z", 10000)

	compactLines := []map[string]any{
		{"type": "USER_INPUT", "status": "DONE", "content": fullPrompt[:4000], "truncated_fields": []string{"content"}},
		{"type": "PLANNER_RESPONSE", "status": "DONE", "model": "gemini-4-neon-high", "content": fullAnswer[:4000], "truncated_fields": []string{"content"}},
	}
	fullLines := []map[string]any{
		{"type": "USER_INPUT", "status": "DONE", "content": fullPrompt},
		{"type": "PLANNER_RESPONSE", "status": "DONE", "model": "gemini-4-neon-high", "content": fullAnswer, "input_tokens": 100, "output_tokens": 50},
	}
	writeJSONL := func(p string, rows []map[string]any) {
		var b strings.Builder
		for _, r := range rows {
			line, _ := json.Marshal(r)
			b.Write(line)
			b.WriteByte('\n')
		}
		if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeJSONL(filepath.Join(logsDir, "transcript.jsonl"), compactLines)
	writeJSONL(filepath.Join(logsDir, "transcript_full.jsonl"), fullLines)

	st, err := pythonTurnProbeWithBase(context.Background(), base, nonce, time.Now().Add(-time.Minute), "")
	if err != nil {
		t.Fatalf("pythonTurnProbeWithBase error = %v", err)
	}
	if st.ConversationID != cid || !st.FoundInput {
		t.Fatalf("expected cid=%q and FoundInput=true, got %+v", cid, st)
	}
	if len(st.Steps) != 1 || len(st.Steps[0].Content) != len(fullAnswer) || st.Steps[0].Model != "gemini-4-neon-high" {
		t.Fatalf("expected full untruncated 10KB content, got steps=%+v", st.Steps)
	}
}

func TestHasCandidateFinalOrError(t *testing.T) {
	t.Parallel()
	if hasCandidateFinalOrError(nil) {
		t.Fatal("empty steps must not be candidate")
	}
	if hasCandidateFinalOrError([]agyStep{{Type: "PLANNER_RESPONSE", Status: "DONE", ToolCalls: 1, Content: "working"}}) {
		t.Fatal("step with tool calls must not trigger final candidate")
	}
	if !hasCandidateFinalOrError([]agyStep{{Type: "PLANNER_RESPONSE", Status: "DONE", ToolCalls: 0, Content: "done"}}) {
		t.Fatal("final PLANNER_RESPONSE without tool calls must trigger candidate")
	}
	if !hasCandidateFinalOrError([]agyStep{{Type: "SYSTEM", Status: "ERROR", Content: "boom"}}) {
		t.Fatal("ERROR status must trigger candidate")
	}
}

func TestFindConversationIDGo_OnlyLooksAtConversationsTouchedSinceStart(t *testing.T) {
	const nonce = "myo-attempt-scan"
	start := time.Now()
	old := start.Add(-time.Hour)

	// write creates a conversation whose folder has the given modification time.
	write := func(t *testing.T, base, cid, name, content string, dirTime time.Time) {
		t.Helper()
		p := transcriptPath(base, cid, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(filepath.Join(base, "brain", cid), dirTime, dirTime); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("skips folders older than the delegation", func(t *testing.T) {
		base := t.TempDir()
		write(t, base, "old", "transcript.jsonl", nonce, old)
		if got := findConversationIDGo(base, nonce, start); got != "" {
			t.Fatalf("got %q, want the old conversation to be skipped", got)
		}
		if got := findConversationIDGo(base, nonce, time.Time{}); got != "old" {
			t.Fatalf("without a start time got %q, want %q", got, "old")
		}
	})

	for _, name := range []string{"transcript.jsonl", "transcript_full.jsonl"} {
		t.Run("finds a new conversation by "+name, func(t *testing.T) {
			base := t.TempDir()
			write(t, base, "a-old", name, "other", old)
			write(t, base, "b-parallel", name, "myo-attempt-other", start)
			write(t, base, "c-new", name, nonce, start)
			if got := findConversationIDGo(base, nonce, start); got != "c-new" {
				t.Fatalf("got %q, want %q", got, "c-new")
			}
		})
	}

	t.Run("missing brain folder", func(t *testing.T) {
		if got := findConversationIDGo(t.TempDir(), nonce, start); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})
}

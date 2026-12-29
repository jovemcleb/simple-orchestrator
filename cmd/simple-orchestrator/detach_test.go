package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jovemcleb/simple-orchestrator/internal/protocol"
	"github.com/jovemcleb/simple-orchestrator/internal/runtime"
)

// Tests must never start real background processes or show real notifications.
func init() {
	detachedStarter = func(string, []string, string) (int, string, error) {
		return 0, "", errors.New("detachedStarter not stubbed in this test")
	}
	notifier = func(string, string) error { return nil }
	processAlive = func(int) bool { return false }
	chatWaker = func(string, string, string) error { return errors.New("chatWaker not stubbed in this test") }
}

type failingCLIWorker struct{}

func (failingCLIWorker) RunTask(context.Context, protocol.CommandEnvelope) (runtime.WorkerResult, error) {
	return runtime.WorkerResult{Status: protocol.StatusFailed, ObservedModel: "unknown", Summary: "worker out of credits"}, errors.New("worker out of credits")
}

type detachHarness struct {
	childArgs []string
	alive     map[int]bool
	notes     []string
	wakes     []string
	wakeErr   error
}

func newDetachHarness(t *testing.T) *detachHarness {
	h := &detachHarness{alive: map[int]bool{}}
	prevStart, prevNotify, prevAlive, prevWaker := detachedStarter, notifier, processAlive, chatWaker
	t.Cleanup(func() {
		detachedStarter, notifier, processAlive, chatWaker = prevStart, prevNotify, prevAlive, prevWaker
	})
	chatWaker = func(_, thread, message string) error {
		h.wakes = append(h.wakes, thread+" | "+message)
		return h.wakeErr
	}
	detachedStarter = func(_ string, args []string, _ string) (int, string, error) {
		h.childArgs = append([]string(nil), args...)
		h.alive[4242] = true
		return 4242, "fake", nil
	}
	processAlive = func(pid int) bool { return h.alive[pid] }
	notifier = func(title, body string) error {
		h.notes = append(h.notes, title+" | "+body)
		return nil
	}
	return h
}

func detachArgs(stateDir, runKey string) []string {
	return []string{
		"delegate", "--detach",
		"--state-dir", stateDir,
		"--run-key", runKey,
		"--task-id", "task-01",
		"--attempt-id", "att-01",
		"--maestra-provider", "codex",
		"--maestra-session", "01a15543-4df3-78b3-853e-3dd07a139b28",
		"--worker-provider", "antigravity",
		"--workspace", filepath.Join(stateDir, "work space"),
		"--target", "README.md",
		"--change", "Listar melhorias",
		"--acceptance", "MYO_DETACH_OK",
		"--no-watch",
	}
}

func collectArgs(stateDir, runKey string) []string {
	return []string{"collect", "--state-dir", stateDir, "--run-key", runKey, "--task-id", "task-01", "--attempt-id", "att-01"}
}

func TestDelegateDetach_DispatchRunCollect(t *testing.T) {
	h := newDetachHarness(t)
	stateDir := filepath.Join(t.TempDir(), "Orchestrator State")
	workers := map[protocol.Provider]runtime.WorkerRunner{protocol.ProviderAntigravity: &fakeCLIWorker{summary: "MYO_DETACH_OK"}}

	var out, errOut bytes.Buffer
	if code := runCLI(context.Background(), detachArgs(stateDir, "detach key"), &out, &errOut, workers); code != 0 {
		t.Fatalf("detach exit=%d stderr=%s", code, errOut.String())
	}
	var disp struct {
		OK          bool   `json:"ok"`
		Status      string `json:"status"`
		PID         int    `json:"pid"`
		ResultFile  string `json:"result_file"`
		SummaryFile string `json:"summary_file"`
		Collect     string `json:"collect"`
	}
	if err := json.Unmarshal(out.Bytes(), &disp); err != nil {
		t.Fatalf("dispatch output: %v\n%s", err, out.String())
	}
	if !disp.OK || disp.Status != "dispatched" || disp.PID != 4242 || disp.SummaryFile == "" || !strings.Contains(disp.Collect, "collect --run-key 'detach key'") {
		t.Fatalf("unexpected dispatch: %+v", disp)
	}
	joined := strings.Join(h.childArgs, " ")
	for _, want := range []string{"--detach=false", "--result-file " + disp.ResultFile, "--notify=true", "--run-key detach key"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("child args missing %q: %v", want, h.childArgs)
		}
	}
	if len(h.notes) != 0 {
		t.Fatalf("dispatch must not notify, got %v", h.notes)
	}

	// While the child runs, collect reports it without a result.
	var cOut, cErr bytes.Buffer
	if code := runCLI(context.Background(), collectArgs(stateDir, "detach key"), &cOut, &cErr, nil); code != exitStillRunning {
		t.Fatalf("collect while running exit=%d out=%s err=%s", code, cOut.String(), cErr.String())
	}
	if !strings.Contains(cOut.String(), `"running"`) {
		t.Fatalf("collect while running output: %s", cOut.String())
	}

	// A second detach for the same key is refused while the child is alive.
	var dOut, dErr bytes.Buffer
	if code := runCLI(context.Background(), detachArgs(stateDir, "detach key"), &dOut, &dErr, workers); code != 1 || !strings.Contains(dErr.String(), "em execução") {
		t.Fatalf("duplicate detach exit=%d err=%s", code, dErr.String())
	}

	// Run the child exactly as it was spawned; it prints nothing and writes the result file.
	var chOut, chErr bytes.Buffer
	if code := runCLI(context.Background(), h.childArgs, &chOut, &chErr, workers); code != 0 {
		t.Fatalf("child exit=%d stderr=%s", code, chErr.String())
	}
	if chOut.Len() != 0 || chErr.Len() != 0 {
		t.Fatalf("child must write only to the result file, stdout=%q stderr=%q", chOut.String(), chErr.String())
	}
	h.alive[4242] = false
	if _, err := os.Stat(strings.TrimSuffix(disp.ResultFile, ".result.json") + ".pending.json"); !os.IsNotExist(err) {
		t.Fatalf("pending marker must be removed after the child finishes, err=%v", err)
	}
	if len(h.notes) != 1 || !strings.Contains(h.notes[0], "task-01 concluída") || !strings.Contains(h.notes[0], "MYO_DETACH_OK") {
		t.Fatalf("unexpected notification: %v", h.notes)
	}

	cOut.Reset()
	cErr.Reset()
	if code := runCLI(context.Background(), collectArgs(stateDir, "detach key"), &cOut, &cErr, nil); code != 0 {
		t.Fatalf("collect exit=%d err=%s", code, cErr.String())
	}
	var res struct {
		OK                       bool           `json:"ok"`
		InferenceCallsDuringWait int            `json:"inference_calls_during_wait"`
		SummaryFile              string         `json:"summary_file"`
		Event                    protocol.Event `json:"event"`
	}
	if err := json.Unmarshal(cOut.Bytes(), &res); err != nil {
		t.Fatalf("collect output: %v\n%s", err, cOut.String())
	}
	if !res.OK || res.Event.Summary != "MYO_DETACH_OK" || res.InferenceCallsDuringWait != 0 || res.SummaryFile != disp.SummaryFile {
		t.Fatalf("unexpected collected result: %+v", res)
	}
}

func TestDelegateDetach_FailureIsCollectedAndNotified(t *testing.T) {
	h := newDetachHarness(t)
	stateDir := t.TempDir()
	workers := map[protocol.Provider]runtime.WorkerRunner{protocol.ProviderAntigravity: failingCLIWorker{}}

	var out, errOut bytes.Buffer
	if code := runCLI(context.Background(), detachArgs(stateDir, "k-fail"), &out, &errOut, workers); code != 0 {
		t.Fatalf("detach exit=%d stderr=%s", code, errOut.String())
	}
	if code := runCLI(context.Background(), h.childArgs, &bytes.Buffer{}, &bytes.Buffer{}, workers); code != 1 {
		t.Fatalf("failed child must exit 1, got %d", code)
	}
	if len(h.notes) != 1 || !strings.Contains(h.notes[0], "falhou") || !strings.Contains(h.notes[0], "out of credits") {
		t.Fatalf("unexpected notification: %v", h.notes)
	}
	var cOut bytes.Buffer
	if code := runCLI(context.Background(), collectArgs(stateDir, "k-fail"), &cOut, &bytes.Buffer{}, nil); code != 1 {
		t.Fatalf("collect of failed run must exit 1, got %d", code)
	}
	if !strings.Contains(cOut.String(), "out of credits") {
		t.Fatalf("collect must carry the failure summary: %s", cOut.String())
	}
}

func TestDelegateDetach_ValidationHappensBeforeSpawn(t *testing.T) {
	h := newDetachHarness(t)
	stateDir := t.TempDir()

	args := detachArgs(stateDir, "k")
	for i, a := range args {
		if a == "--run-key" {
			args = append(args[:i], args[i+2:]...)
			break
		}
	}
	var errOut bytes.Buffer
	if code := runCLI(context.Background(), args, &bytes.Buffer{}, &errOut, nil); code != 2 || !strings.Contains(errOut.String(), "--run-key") {
		t.Fatalf("detach without run key: exit=%d err=%s", code, errOut.String())
	}

	args = detachArgs(stateDir, "k")
	for i, a := range args {
		if a == "--maestra-session" {
			args[i+1] = "latest"
		}
	}
	errOut.Reset()
	if code := runCLI(context.Background(), args, &bytes.Buffer{}, &errOut, nil); code != 1 {
		t.Fatalf("invalid command must fail before spawning: exit=%d err=%s", code, errOut.String())
	}
	if h.childArgs != nil {
		t.Fatalf("no child may be spawned for invalid commands, got %v", h.childArgs)
	}
}

func TestCollect_DeadProcessWithoutResultAndUnknownKey(t *testing.T) {
	h := newDetachHarness(t)
	stateDir := t.TempDir()

	var errOut bytes.Buffer
	if code := runCLI(context.Background(), collectArgs(stateDir, "nunca"), &bytes.Buffer{}, &errOut, nil); code != 1 || !strings.Contains(errOut.String(), "nenhuma delegação") {
		t.Fatalf("unknown key: exit=%d err=%s", code, errOut.String())
	}

	if code := runCLI(context.Background(), detachArgs(stateDir, "k-dead"), &bytes.Buffer{}, &bytes.Buffer{}, nil); code != 0 {
		t.Fatalf("detach exit=%d", code)
	}
	h.alive[4242] = false
	errOut.Reset()
	if code := runCLI(context.Background(), collectArgs(stateDir, "k-dead"), &bytes.Buffer{}, &errOut, nil); code != 1 || !strings.Contains(errOut.String(), "sem gravar resultado") {
		t.Fatalf("dead child: exit=%d err=%s", code, errOut.String())
	}
}

func TestCollect_SummaryOnlyAndMarkdownFile(t *testing.T) {
	h := newDetachHarness(t)
	stateDir := t.TempDir()
	largeSummary := "# Relatório\n\n" + strings.Repeat("Linha com \"aspas\" & conteúdo completo.\n", 400)
	workers := map[protocol.Provider]runtime.WorkerRunner{
		protocol.ProviderAntigravity: &fakeCLIWorker{summary: largeSummary},
	}

	var dispOut, dispErr bytes.Buffer
	if code := runCLI(context.Background(), detachArgs(stateDir, "k-large"), &dispOut, &dispErr, workers); code != 0 {
		t.Fatalf("detach exit=%d stderr=%s", code, dispErr.String())
	}
	var disp struct {
		SummaryFile string `json:"summary_file"`
	}
	if err := json.Unmarshal(dispOut.Bytes(), &disp); err != nil {
		t.Fatalf("dispatch unmarshal: %v", err)
	}
	if code := runCLI(context.Background(), h.childArgs, &bytes.Buffer{}, &bytes.Buffer{}, workers); code != 0 {
		t.Fatalf("child exit=%d", code)
	}

	rawMD, err := os.ReadFile(disp.SummaryFile)
	if err != nil {
		t.Fatalf("ReadFile(%s) error = %v", disp.SummaryFile, err)
	}
	if string(rawMD) != largeSummary {
		t.Fatalf("summary.md mismatch: got len=%d want len=%d", len(rawMD), len(largeSummary))
	}

	var sOut, sErr bytes.Buffer
	args := append(collectArgs(stateDir, "k-large"), "--summary-only")
	if code := runCLI(context.Background(), args, &sOut, &sErr, nil); code != 0 {
		t.Fatalf("collect --summary-only exit=%d err=%s", code, sErr.String())
	}
	if sOut.String() != largeSummary {
		t.Fatalf("collect --summary-only mismatch: got len=%d want len=%d", sOut.Len(), len(largeSummary))
	}
}

package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jovemcleb/simple-orchestrator/internal/protocol"
	"github.com/jovemcleb/simple-orchestrator/internal/runtime"
	"github.com/jovemcleb/simple-orchestrator/internal/store"
)

func TestDetach_WakesTheCallingCodexChat(t *testing.T) {
	const thread = "01a15543-4df3-78b3-853e-3dd07a139b28"
	for name, tc := range map[string]struct {
		extra    []string
		worker   runtime.WorkerRunner
		wakeErr  error
		wakes    bool // the chat is told, and the dispatch announces it
		askInTXT bool // the notification still asks the user to fetch the result
	}{
		"success":          {worker: &fakeCLIWorker{summary: "TEXTO DO WORKER"}, wakes: true},
		"worker failed":    {worker: failingCLIWorker{}, wakes: true},
		"queue refused":    {worker: &fakeCLIWorker{summary: "ok"}, wakeErr: errors.New("unknown subcommand"), wakes: true, askInTXT: true},
		"turned off":       {extra: []string{"--wake=false"}, worker: &fakeCLIWorker{summary: "ok"}, askInTXT: true},
		"label, not an ID": {extra: []string{"--maestra-session", "teste-manual"}, worker: &fakeCLIWorker{summary: "ok"}, askInTXT: true},
		"other maestra":    {extra: []string{"--maestra-provider", "claude"}, worker: &fakeCLIWorker{summary: "ok"}, askInTXT: true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newDetachHarness(t)
			h.wakeErr = tc.wakeErr
			stateDir := t.TempDir()
			workers := map[protocol.Provider]runtime.WorkerRunner{protocol.ProviderAntigravity: tc.worker}
			var out, errOut bytes.Buffer
			if code := runCLI(context.Background(), append(detachArgs(stateDir, "k wake"), tc.extra...), &out, &errOut, nil); code != 0 {
				t.Fatalf("dispatch exit=%d %s", code, errOut.String())
			}
			if got := strings.Contains(out.String(), `"wakes_chat": true`); got != tc.wakes {
				t.Fatalf("wakes_chat = %v: %s", got, out.String())
			}
			if len(h.wakes) != 0 {
				t.Fatal("the chat was told before the end")
			}

			runCLI(context.Background(), h.childArgs, &out, &errOut, workers)
			if (len(h.wakes) == 1) != tc.wakes {
				t.Fatalf("wakes = %q", h.wakes)
			}
			if tc.wakes {
				for _, want := range []string{thread + " | ", "task-01", "collect --run-key 'k wake' --task-id task-01"} {
					if !strings.Contains(h.wakes[0], want) {
						t.Errorf("message lacks %q: %s", want, h.wakes[0])
					}
				}
				if strings.Contains(h.wakes[0], "TEXTO DO WORKER") {
					t.Error("worker text was sent as a user message")
				}
				// The result must be readable by the time the chat is told.
				out.Reset()
				runCLI(context.Background(), collectArgs(stateDir, "k wake"), &out, &errOut, nil)
				if !strings.Contains(out.String(), `"event"`) {
					t.Errorf("collect = %s", out.String())
				}
			}
			if len(h.notes) != 1 || strings.Contains(h.notes[0], "pegue o resultado") != tc.askInTXT {
				t.Fatalf("notification = %q", h.notes)
			}
		})
	}
}

// The Codex Desktop sandbox changes %LOCALAPPDATA%, so collect must not depend on it.
func TestDetach_CollectCommandNamesTheDefaultStateFolder(t *testing.T) {
	home := t.TempDir()
	for _, v := range []string{"LOCALAPPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(v, home)
	}
	base, err := store.DefaultBaseDir()
	if err != nil {
		t.Fatal(err)
	}
	h := newDetachHarness(t)
	args := detachArgs("", "k default")
	var out, errOut bytes.Buffer
	if code := runCLI(context.Background(), args, &out, &errOut, nil); code != 0 {
		t.Fatalf("dispatch exit=%d %s", code, errOut.String())
	}
	workers := map[protocol.Provider]runtime.WorkerRunner{protocol.ProviderAntigravity: &fakeCLIWorker{summary: "ok"}}
	runCLI(context.Background(), h.childArgs, &out, &errOut, workers)
	if len(h.wakes) != 1 || !strings.Contains(h.wakes[0], "--state-dir "+quoteArg(base)) {
		t.Fatalf("want --state-dir %s in %q", base, h.wakes)
	}
}

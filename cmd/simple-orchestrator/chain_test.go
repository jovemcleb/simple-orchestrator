package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jovemcleb/simple-orchestrator/internal/protocol"
	"github.com/jovemcleb/simple-orchestrator/internal/runtime"
)

type promptWorker struct {
	fakeCLIWorker
	prompt string
}

func (p *promptWorker) RunTask(ctx context.Context, cmd protocol.CommandEnvelope) (runtime.WorkerResult, error) {
	p.prompt = cmd.Spec.Prompt
	return p.fakeCLIWorker.RunTask(ctx, cmd)
}

func TestDelegate_DependsOnPassesTheResultOn(t *testing.T) {
	stateDir := t.TempDir()
	base := append([]string{"delegate"}, detachArgs(stateDir, "k-chain")[2:]...)
	run := func(summary string, extra ...string) string {
		t.Helper()
		w := &promptWorker{fakeCLIWorker: fakeCLIWorker{summary: summary}}
		var out, errOut bytes.Buffer
		if code := runCLI(context.Background(), append(append([]string{}, base...), extra...), &out, &errOut, map[protocol.Provider]runtime.WorkerRunner{protocol.ProviderAntigravity: w}); code != 0 {
			t.Fatalf("exit=%d stderr=%s stdout=%s", code, errOut.String(), out.String())
		}
		return w.prompt
	}
	long := "achado principal " + strings.Repeat("x", 20_000)
	run(long, "--task-id", "analise")
	prompt := run("ok", "--task-id", "resumo", "--depends-on", " analise, analise,")
	if !strings.Contains(prompt, "achado principal") || strings.Count(prompt, "--- analise") != 1 {
		t.Fatalf("prompt = %.300s", prompt)
	}
	// The path given to the worker must be the file that was really written.
	want, _ := detachedPaths(stateDir, detachedKey("k-chain", "", "analise", "att-01"))
	if !strings.Contains(prompt, summaryFilePath(want)) {
		t.Fatalf("prompt does not name %s", summaryFilePath(want))
	}
}

func TestDelegate_RejectsBadIsolationAndDependencies(t *testing.T) {
	newDetachHarness(t)
	for name, tc := range map[string]struct {
		extra []string
		want  string
	}{
		"not a repository":  {[]string{"--worktree", "--workspace", t.TempDir()}, "git"},
		"existing chat":     {[]string{"--worktree", "--worker-session", "b2ffec5f-bc52-4990-8657-031faa8ba2a9", "--workspace", filepath.Dir(".")}, "--worker-session"},
		"depends on itself": {[]string{"--depends-on", "task-01"}, "task-01"},
	} {
		var out, errOut bytes.Buffer
		if code := runCLI(context.Background(), append(detachArgs(t.TempDir(), "k"), tc.extra...), &out, &errOut, nil); code != 1 || !strings.Contains(errOut.String(), tc.want) {
			t.Errorf("%s: exit=%d stderr=%s", name, code, errOut.String())
		}
	}
}

package main

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/jovemcleb/simple-orchestrator/internal/protocol"
	"github.com/jovemcleb/simple-orchestrator/internal/queue"
	"github.com/jovemcleb/simple-orchestrator/internal/runtime"
)

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

func holdOnlySlot(t *testing.T, stateDir string) (release func()) {
	t.Helper()
	release, err := queue.New(stateDir, queue.Limits{"": 1}).Acquire(context.Background(), "antigravity", nil)
	if err != nil {
		t.Fatal(err)
	}
	return release
}

func TestDelegate_WaitsForAFreeSlot(t *testing.T) {
	stateDir := t.TempDir()
	release := sync.OnceFunc(holdOnlySlot(t, stateDir))
	defer release()
	worker := &fakeCLIWorker{summary: "feito"}
	workers := map[protocol.Provider]runtime.WorkerRunner{protocol.ProviderAntigravity: worker}
	args := append([]string{"delegate"}, detachArgs(stateDir, "k-queue")[2:]...)
	args = append(args, "--max-parallel", "antigravity=1")

	// Cancelled while queued: the worker never runs and the attempt stays free.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out, errOut bytes.Buffer
	onQueued := writerFunc(func(b []byte) (int, error) {
		cancel()
		return errOut.Write(b)
	})
	if code := runCLI(ctx, args, &out, onQueued, workers); code != 1 || out.Len() != 0 {
		t.Fatalf("exit=%d stdout=%s", code, out.String())
	}
	if !strings.Contains(errOut.String(), "Na fila") || !strings.Contains(errOut.String(), "não começou") {
		t.Fatalf("stderr does not explain the wait: %s", errOut.String())
	}

	release()
	out.Reset()
	errOut.Reset()
	if code := runCLI(context.Background(), args, &out, &errOut, workers); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, errOut.String())
	}
	if strings.Contains(errOut.String(), "Na fila") {
		t.Fatalf("queued with a free slot: %s", errOut.String())
	}
	if strings.Contains(out.String(), `"duplicate": true`) {
		t.Fatal("the cancelled wait was recorded as a finished attempt")
	}
}

func TestDelegate_RejectsInvalidParallelLimit(t *testing.T) {
	args := append(detachArgs(t.TempDir(), "k-bad"), "--max-parallel", "codx=2")
	newDetachHarness(t)
	var out, errOut bytes.Buffer
	if code := runCLI(context.Background(), args, &out, &errOut, nil); code != 2 || !strings.Contains(errOut.String(), "codx") {
		t.Fatalf("exit=%d stderr=%s", code, errOut.String())
	}
	t.Setenv(queue.EnvVar, "muitos")
	errOut.Reset()
	if code := runCLI(context.Background(), detachArgs(t.TempDir(), "k-env"), &out, &errOut, nil); code != 2 {
		t.Fatalf("invalid %s: exit=%d stderr=%s", queue.EnvVar, code, errOut.String())
	}
}

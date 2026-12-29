package runtime

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jovemcleb/simple-orchestrator/internal/protocol"
	"github.com/jovemcleb/simple-orchestrator/internal/store"
)

type workerFunc func(context.Context, protocol.CommandEnvelope) (WorkerResult, error)

func (f workerFunc) RunTask(ctx context.Context, cmd protocol.CommandEnvelope) (WorkerResult, error) {
	return f(ctx, cmd)
}

// newDepEngine is one bridge process: engines share only the state folder.
func newDepEngine(t *testing.T, dir string, w workerFunc) *Engine {
	t.Helper()
	st, err := store.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	e := NewEngine(st, map[protocol.Provider]WorkerRunner{protocol.ProviderAntigravity: w})
	e.depPoll, e.depGrace = 5*time.Millisecond, 100*time.Millisecond
	return e
}

func depCmd(task, attempt string, deps ...string) protocol.CommandEnvelope {
	cmd := sampleDelegateCmd("run-deps", task, attempt)
	cmd.DependsOn = deps
	return cmd
}

func mustNotRun(t *testing.T) workerFunc {
	return func(context.Context, protocol.CommandEnvelope) (WorkerResult, error) {
		t.Error("the worker ran")
		return WorkerResult{}, nil
	}
}

func succeed(summary string) workerFunc {
	return func(context.Context, protocol.CommandEnvelope) (WorkerResult, error) {
		return WorkerResult{Status: protocol.StatusSucceeded, Summary: summary}, nil
	}
}

func TestDelegate_StartsAfterItsDependencyAndReceivesTheResult(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	started, finishA := make(chan struct{}), make(chan struct{})
	a := newDepEngine(t, dir, func(context.Context, protocol.CommandEnvelope) (WorkerResult, error) {
		close(started)
		<-finishA
		return WorkerResult{Status: protocol.StatusSucceeded, Summary: "resultado de A" + strings.Repeat("é", maxDependencyBytes)}, nil
	})
	aDone := make(chan error, 1)
	go func() {
		_, _, err := a.Delegate(context.Background(), depCmd("task-a", "att-1"))
		aDone <- err
	}()
	<-started

	var prompt string
	b := newDepEngine(t, dir, func(_ context.Context, cmd protocol.CommandEnvelope) (WorkerResult, error) {
		select {
		case <-finishA:
		default:
			t.Error("B started before A finished")
		}
		prompt = cmd.Spec.Prompt
		return WorkerResult{Status: protocol.StatusSucceeded, Summary: "ok"}, nil
	})
	b.SetSummaryPath(func(_, _, task, attempt string) string { return "/resumos/" + task + "-" + attempt })
	// The wait is announced while A runs for longer than the grace of a missing task.
	b.SetQueue(nil, func(msg string) {
		if !strings.Contains(msg, "task-a") {
			t.Errorf("wait message = %q", msg)
		}
		time.AfterFunc(2*b.depGrace, func() { close(finishA) })
	})
	ev, _, err := b.Delegate(context.Background(), depCmd("task-b", "att-1", "task-a"))
	if err != nil || ev.Status != protocol.StatusSucceeded {
		t.Fatalf("B = %+v, %v", ev, err)
	}
	if err := <-aDone; err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Respond MYO_T01_WORKER_OK", "resultado de A", "/resumos/task-a-att-1"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if len(prompt) > maxDependencyBytes+1000 || !strings.Contains(prompt, "é\n[resultado cortado") {
		t.Errorf("result was not cut cleanly (%d bytes)", len(prompt))
	}
}

func TestDelegate_FailedDependencyBlocksTheChain(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fail := newDepEngine(t, dir, func(context.Context, protocol.CommandEnvelope) (WorkerResult, error) {
		return WorkerResult{Status: protocol.StatusFailed, Summary: "sem limite de uso"}, nil
	})
	if _, _, err := fail.Delegate(context.Background(), depCmd("task-a", "att-1")); err != nil {
		t.Fatal(err)
	}
	for _, link := range [][2]string{{"task-b", "task-a"}, {"task-c", "task-b"}} {
		ev, _, err := newDepEngine(t, dir, mustNotRun(t)).Delegate(context.Background(), depCmd(link[0], "att-1", link[1]))
		if err != nil || ev.Status != protocol.StatusFailed || !strings.Contains(ev.Summary, link[1]) || !strings.Contains(ev.Summary, "sem limite de uso") {
			t.Fatalf("%s = %+v, %v", link[0], ev, err)
		}
	}
	// A new attempt that succeeds unblocks new attempts of its dependents.
	if _, _, err := newDepEngine(t, dir, succeed("agora foi")).Delegate(context.Background(), depCmd("task-a", "att-2")); err != nil {
		t.Fatal(err)
	}
	ev, _, err := newDepEngine(t, dir, succeed("ok")).Delegate(context.Background(), depCmd("task-b", "att-2", "task-a"))
	if err != nil || ev.Status != protocol.StatusSucceeded {
		t.Fatalf("retry = %+v, %v", ev, err)
	}
}

func TestDelegate_DependencyThatCanNeverFinish(t *testing.T) {
	t.Parallel()
	t.Run("unknown task", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		_, _, err := newDepEngine(t, dir, mustNotRun(t)).Delegate(context.Background(), depCmd("task-b", "att-1", "tsak-a"))
		if err == nil || !strings.Contains(err.Error(), "tsak-a") {
			t.Fatalf("err = %v", err)
		}
		// Nothing was recorded, so the same attempt works once the ID is right.
		if ev, dup, err := newDepEngine(t, dir, succeed("ok")).Delegate(context.Background(), depCmd("task-b", "att-1")); err != nil || dup || ev.Status != protocol.StatusSucceeded {
			t.Fatalf("resend = %+v dup=%v err=%v", ev, dup, err)
		}
	})
	t.Run("cycle", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		errs := make(chan error, 2)
		for _, pair := range [][2]string{{"task-a", "task-b"}, {"task-b", "task-a"}} {
			e := newDepEngine(t, dir, mustNotRun(t))
			e.depGrace = 10 * time.Second
			go func() {
				_, _, err := e.Delegate(ctx, depCmd(pair[0], "att-1", pair[1]))
				if err != nil && strings.Contains(err.Error(), "dependem uma da outra") {
					cancel() // the other side would only wait for a task that gave up
				}
				errs <- err
			}()
		}
		first := <-errs
		<-errs
		if first == nil || !strings.Contains(first.Error(), "dependem uma da outra") {
			t.Fatalf("err = %v", first)
		}
	})
}

func TestDelegate_RefusesAnAttemptThatIsAlreadyRunning(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	started, finish := make(chan struct{}), make(chan struct{})
	first := newDepEngine(t, dir, func(context.Context, protocol.CommandEnvelope) (WorkerResult, error) {
		close(started)
		<-finish
		return WorkerResult{Status: protocol.StatusSucceeded, Summary: "ok"}, nil
	})
	done := make(chan error, 1)
	go func() {
		_, _, err := first.Delegate(context.Background(), depCmd("task-a", "att-1"))
		done <- err
	}()
	<-started
	_, _, err := newDepEngine(t, dir, mustNotRun(t)).Delegate(context.Background(), depCmd("task-a", "att-1"))
	if err == nil || !strings.Contains(err.Error(), "já está em andamento") {
		t.Errorf("err = %v", err)
	}
	close(finish)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestDelegate_RunsTheWorkerInAWorktree(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("antes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "x"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	dir := t.TempDir()
	var got protocol.CommandEnvelope
	e := newDepEngine(t, dir, func(_ context.Context, cmd protocol.CommandEnvelope) (WorkerResult, error) {
		got = cmd
		// The worker fails after editing: its work must still be reported.
		_ = os.WriteFile(filepath.Join(cmd.Workspace, "a.txt"), []byte("depois\n"), 0o644)
		return WorkerResult{Status: protocol.StatusFailed, Summary: "parou no meio"}, nil
	})
	cmd := depCmd("task-a", "att-1")
	cmd.Workspace, cmd.Worktree = repo, true
	ev, _, err := e.Delegate(context.Background(), cmd)
	if err != nil {
		t.Fatal(err)
	}
	if w := ev.Worktree; w == nil || !w.Changed || w.PatchFile == "" || got.Workspace == repo || !strings.Contains(got.Spec.Prompt, "cópia isolada") {
		t.Fatalf("worktree = %+v, worker ran in %s", ev.Worktree, got.Workspace)
	}
	if b, _ := os.ReadFile(filepath.Join(repo, "a.txt")); string(b) != "antes\n" {
		t.Fatalf("original file changed: %q", b)
	}
	// The same attempt answers from the saved event, worktree included.
	if again, dup, err := newDepEngine(t, dir, mustNotRun(t)).Delegate(context.Background(), cmd); err != nil || !dup || again.Worktree == nil {
		t.Fatalf("duplicate = %+v dup=%v err=%v", again, dup, err)
	}
}

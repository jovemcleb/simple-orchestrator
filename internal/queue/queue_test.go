package queue

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testQueue(dir string, limits Limits) *Queue {
	q := New(dir, limits)
	q.poll = 5 * time.Millisecond
	return q
}

func mustAcquire(t *testing.T, q *Queue, provider string) func() {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	release, err := q.Acquire(ctx, provider, nil)
	if err != nil {
		t.Fatal(err)
	}
	return release
}

func TestParseLimits(t *testing.T) {
	for _, tc := range []struct {
		spec               string
		codex, antigravity int
		bad                bool
	}{
		{spec: "", codex: DefaultLimit, antigravity: DefaultLimit},
		{spec: "2", codex: 2, antigravity: 2},
		{spec: " Codex = 1 ", codex: 1, antigravity: DefaultLimit},
		{spec: "3,codex=0", codex: 0, antigravity: 3},
		{spec: "-1", bad: true},
		{spec: "muitos", bad: true},
		{spec: "codx=2", bad: true},
		{spec: "=2", bad: true},
	} {
		got, err := ParseLimits(tc.spec)
		if (err != nil) != tc.bad {
			t.Errorf("%q: err = %v, want error %v", tc.spec, err, tc.bad)
			continue
		}
		if !tc.bad && (got.forProvider("codex") != tc.codex || got.forProvider("antigravity") != tc.antigravity) {
			t.Errorf("%q: got %v", tc.spec, got)
		}
	}
}

func TestQueue_NeverExceedsTheLimit(t *testing.T) {
	dir := t.TempDir()
	var running, peak, done atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			// One Queue per worker, as in separate bridge processes.
			release := mustAcquire(t, testQueue(dir, Limits{"": 3}), "codex")
			defer release()
			n := running.Add(1)
			for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
			}
			// Hold the slot until the queue proves it fills every place.
			for limit := time.Now().Add(10 * time.Second); peak.Load() < 3 && time.Now().Before(limit); {
				time.Sleep(time.Millisecond)
			}
			running.Add(-1)
			done.Add(1)
		})
	}
	wg.Wait()
	if done.Load() != 8 || peak.Load() != 3 {
		t.Fatalf("done %d, peak %d; want 8 and 3", done.Load(), peak.Load())
	}
}

func TestQueue_ServesInArrivalOrder(t *testing.T) {
	q := testQueue(t.TempDir(), Limits{"": 1})
	release := mustAcquire(t, q, "codex")
	order := make(chan int, 3)
	var wg sync.WaitGroup
	for i := range 3 {
		queued := make(chan struct{})
		wg.Go(func() {
			r, err := q.Acquire(context.Background(), "codex", func(limit int) { close(queued) })
			if err != nil {
				t.Error(err)
				return
			}
			order <- i
			r()
		})
		<-queued
	}
	release()
	wg.Wait()
	for want := range 3 {
		if got := <-order; got != want {
			t.Fatalf("position %d was served to %d", want, got)
		}
	}
}

func TestQueue_ProvidersAndUnlimitedDoNotWait(t *testing.T) {
	q := testQueue(t.TempDir(), Limits{"": 1, "claude": 0})
	noWait := func(int) { t.Error("should not wait") }
	for _, provider := range []string{"codex", "antigravity", "claude", "claude"} {
		release, err := q.Acquire(context.Background(), provider, noWait)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
	}
}

func TestQueue_CancelLeavesTheQueue(t *testing.T) {
	q := testQueue(t.TempDir(), Limits{"": 1})
	release := mustAcquire(t, q, "codex")
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := q.Acquire(ctx, "codex", func(int) { cancel() }); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	release()
	mustAcquire(t, q, "codex")()
}

func TestQueue_IgnoresFilesOfDeadProcesses(t *testing.T) {
	dir := t.TempDir()
	q := testQueue(dir, Limits{"": 1})
	mustAcquire(t, q, "codex")()
	for _, name := range []string{"00000000000000000001-1-1" + ticketSuffix, "slot-1.lock"} {
		if err := os.WriteFile(filepath.Join(dir, "queue", "codex", name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mustAcquire(t, q, "codex")()
}

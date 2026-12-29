// Package queue limits how many workers of each provider run at once, across all
// bridge processes on this machine. Turns are kept with file locks, so a process
// that dies frees its place without any cleanup.
package queue

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jovemcleb/simple-orchestrator/internal/filelock"
	"github.com/jovemcleb/simple-orchestrator/internal/protocol"
)

const (
	// DefaultLimit applies to each provider when nothing else is configured.
	DefaultLimit = 4
	// EnvVar sets the default for every delegation, in the --max-parallel format.
	EnvVar = "SIMPLE_ORCHESTRATOR_MAX_PARALLEL"

	ticketSuffix = ".ticket"
)

// Limits maps a provider to its limit; the empty key applies to the others.
// Zero means no limit.
type Limits map[string]int

// ParseLimits reads "3" or "codex=2,antigravity=4". Empty means the defaults.
func ParseLimits(spec string) (Limits, error) {
	limits := Limits{"": DefaultLimit}
	if strings.TrimSpace(spec) == "" {
		return limits, nil
	}
	for _, part := range strings.Split(spec, ",") {
		name, value, named := strings.Cut(part, "=")
		if !named {
			name, value = "", part
		}
		name = strings.ToLower(strings.TrimSpace(name))
		if named && !protocol.ValidProvider(protocol.Provider(name)) {
			return nil, fmt.Errorf("limite de paralelismo inválido %q: provedor desconhecido %q", spec, name)
		}
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || n < 0 {
			return nil, fmt.Errorf("limite de paralelismo inválido %q: use um número a partir de 0 ou uma lista como codex=2,antigravity=4", spec)
		}
		limits[name] = n
	}
	return limits, nil
}

func (l Limits) forProvider(provider string) int {
	if n, ok := l[provider]; ok {
		return n
	}
	return l[""]
}

// Queue hands out the provider slots in arrival order.
type Queue struct {
	dir    string
	limits Limits
	poll   time.Duration
}

func New(baseDir string, limits Limits) *Queue {
	return &Queue{dir: filepath.Join(baseDir, "queue"), limits: limits, poll: 500 * time.Millisecond}
}

var ticketSeq atomic.Uint64

// Acquire waits for a free slot and returns the function that frees it. onWait
// is called once, only if there is no slot right away.
func (q *Queue) Acquire(ctx context.Context, provider string, onWait func(limit int)) (func(), error) {
	limit := q.limits.forProvider(provider)
	if limit <= 0 {
		return func() {}, nil
	}
	dir := filepath.Join(q.dir, provider)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	ticket := fmt.Sprintf("%020d-%d-%d%s", time.Now().UnixNano(), os.Getpid(), ticketSeq.Add(1), ticketSuffix)
	leave, err := filelock.Acquire(ctx, filepath.Join(dir, ticket))
	if err != nil {
		return nil, err
	}
	defer leave()

	for waited := false; ; waited = true {
		first, err := isFirst(dir, ticket)
		if err != nil {
			return nil, err
		}
		if first {
			if release, ok, err := takeSlot(ctx, dir, limit); err != nil || ok {
				return release, err
			}
		}
		if !waited && onWait != nil {
			onWait(limit)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("a espera na fila foi interrompida: %w", ctx.Err())
		case <-time.After(q.poll):
		}
	}
}

// isFirst reports whether no live process holds an older ticket. A ticket that
// can be locked was left by a dead process, and releasing the lock removes it.
func isFirst(dir, mine string) (bool, error) {
	entries, err := os.ReadDir(dir) // sorted by name, so by arrival
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ticketSuffix) {
			continue
		}
		if name >= mine {
			break
		}
		unlock, err := filelock.TryLock(filepath.Join(dir, name))
		if err != nil {
			return false, nil
		}
		unlock()
	}
	return true, nil
}

func takeSlot(ctx context.Context, dir string, limit int) (func(), bool, error) {
	for i := 1; i <= limit; i++ {
		release, err := filelock.TryLock(filepath.Join(dir, fmt.Sprintf("slot-%d.lock", i)))
		if err == nil {
			return release, true, nil
		}
		// Windows denies access for a moment while a freed slot file is deleted;
		// the next round tries again.
		if !errors.Is(err, filelock.ErrBusy) && !errors.Is(err, os.ErrPermission) {
			return nil, false, err
		}
	}
	return nil, false, ctx.Err()
}

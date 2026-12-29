package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jovemcleb/simple-orchestrator/internal/filelock"
)

const (
	activeSuffix = ".lock"
	depsSuffix   = ".deps.json"
	// A dependent task may probe the lock for an instant, so a busy one is retried.
	activeGrace = 2 * time.Second
)

func (s *Store) activeDir(runID, taskID string) string {
	return filepath.Join(s.runDir(runID), "active", fileName(taskID))
}

// fileName keeps distinct IDs distinct and never yields "." or "..".
func fileName(id string) string {
	var b strings.Builder
	for _, c := range []byte(id) {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// MarkActive records that this process is handling the attempt. The mark is a file
// lock, so it disappears if the process dies.
func (s *Store) MarkActive(ctx context.Context, runID, taskID, attemptID string, dependsOn []string) (func(), error) {
	dir := s.activeDir(runID, taskID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	lockCtx, cancel := context.WithTimeout(ctx, activeGrace)
	defer cancel()
	base := filepath.Join(dir, fileName(attemptID))
	release, err := filelock.Acquire(lockCtx, base+activeSuffix)
	if err != nil {
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("a tarefa %q (%s) já está em andamento em outro processo", taskID, attemptID)
		}
		return nil, err
	}
	if len(dependsOn) > 0 {
		if err := writeJSONAtomic(base+depsSuffix, dependsOn); err != nil {
			release()
			return nil, err
		}
	} else {
		_ = os.Remove(base + depsSuffix)
	}
	return release, nil
}

// ActiveTask reports whether a live process is handling any attempt of the task,
// and which tasks those attempts depend on.
func (s *Store) ActiveTask(runID, taskID string) (active bool, dependsOn []string) {
	dir := s.activeDir(runID, taskID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, nil
	}
	for _, e := range entries {
		attempt, isLock := strings.CutSuffix(e.Name(), activeSuffix)
		if !isLock {
			continue
		}
		release, err := filelock.TryLock(filepath.Join(dir, e.Name()))
		if err == nil {
			release()
			continue
		}
		active = true
		if data, err := os.ReadFile(filepath.Join(dir, attempt+depsSuffix)); err == nil {
			var deps []string
			if json.Unmarshal(data, &deps) == nil {
				dependsOn = append(dependsOn, deps...)
			}
		}
	}
	return active, dependsOn
}

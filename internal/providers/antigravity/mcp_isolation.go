package antigravity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	mcpLockSuffix   = ".myo.lock"
	mcpBackupSuffix = ".myo-backup"
	lockDeniedGrace = 2 * time.Second
)

// errLockBusy means another live process holds the MCP lock.
var errLockBusy = errors.New("MCP lock is held by another process")

func acquireInterProcessLock(ctx context.Context, lockPath string) (func(), error) {
	var deniedSince time.Time
	for {
		unlock, err := tryLock(lockPath)
		if err == nil {
			return unlock, nil
		}
		// Windows answers "access denied" for a moment while the previous lock file
		// is being deleted. Only a denial that persists is a real permission error.
		denied := errors.Is(err, os.ErrPermission)
		if !denied {
			deniedSince = time.Time{}
		} else if deniedSince.IsZero() {
			deniedSince = time.Now()
		}
		transient := denied && time.Since(deniedSince) < lockDeniedGrace
		if !errors.Is(err, errLockBusy) && !transient {
			return nil, fmt.Errorf("failed to create MCP lock %q: %w", lockPath, err)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("timed out waiting for inter-process MCP lock %q: %w", lockPath, ctx.Err())
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// IsolateGlobalMCPConfig empties mcpServers until restore is called. The original
// bytes are saved next to the config first, so a crash in between can be undone
// by the next run (see RecoverGlobalMCPConfig).
func IsolateGlobalMCPConfig(ctx context.Context, configPath string) (shaBefore string, restore func() (string, error), err error) {
	noop := func() (string, error) { return "", nil }
	if strings.TrimSpace(configPath) == "" {
		return "", noop, nil
	}
	unlock, err := acquireInterProcessLock(ctx, configPath+mcpLockSuffix)
	if err != nil {
		return "", nil, err
	}
	defer func() {
		if err != nil {
			unlock()
		}
	}()

	if err := recoverLocked(configPath); err != nil {
		return "", nil, err
	}
	origBytes, err := os.ReadFile(configPath)
	if errors.Is(err, os.ErrNotExist) {
		unlock()
		return "", noop, nil
	}
	if err != nil {
		return "", nil, err
	}
	shaBefore = sha256Hex(origBytes)

	var parsed map[string]any
	if err := json.Unmarshal(origBytes, &parsed); err != nil {
		return "", nil, err
	}
	parsed["mcpServers"] = map[string]any{}
	isolatedBytes, err := json.MarshalIndent(parsed, "", "  ")
	if err != nil {
		return "", nil, err
	}
	if err := writeBackup(configPath+mcpBackupSuffix, origBytes); err != nil {
		return "", nil, fmt.Errorf("failed to back up mcp_config.json: %w", err)
	}
	if err := os.WriteFile(configPath, append(isolatedBytes, '\n'), 0o644); err != nil {
		return "", nil, err
	}

	return shaBefore, func() (string, error) {
		defer unlock()
		return restoreBackup(configPath, origBytes)
	}, nil
}

// RecoverGlobalMCPConfig undoes an isolation whose process died before restoring.
// It does nothing while a live run holds the lock.
func RecoverGlobalMCPConfig(configPath string) error {
	if strings.TrimSpace(configPath) == "" {
		return nil
	}
	if _, err := os.Stat(configPath + mcpBackupSuffix); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	unlock, err := tryLock(configPath + mcpLockSuffix)
	if errors.Is(err, errLockBusy) {
		return nil
	}
	if err != nil {
		return err
	}
	defer unlock()
	return recoverLocked(configPath)
}

func recoverLocked(configPath string) error {
	backupPath := configPath + mcpBackupSuffix
	backup, err := os.ReadFile(backupPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	current, err := os.ReadFile(configPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if bytes.Equal(current, backup) {
		return os.Remove(backupPath)
	}
	var parsed struct {
		Servers map[string]json.RawMessage `json:"mcpServers"`
	}
	if json.Unmarshal(current, &parsed) == nil && len(parsed.Servers) > 0 {
		// The user configured servers after the crash: keep theirs and archive ours.
		return os.Rename(backupPath, backupPath+"-"+time.Now().Format("20060102-150405.000"))
	}
	_, err = restoreBackup(configPath, backup)
	return err
}

// restoreBackup writes the original bytes back and drops the backup only after
// confirming them on disk.
func restoreBackup(configPath string, orig []byte) (string, error) {
	if err := os.WriteFile(configPath, orig, 0o644); err != nil {
		return "", fmt.Errorf("failed to restore mcp_config.json: %w", err)
	}
	after, err := os.ReadFile(configPath)
	if err != nil {
		return "", fmt.Errorf("failed to read restored mcp_config.json: %w", err)
	}
	shaBefore, shaAfter := sha256Hex(orig), sha256Hex(after)
	if shaAfter != shaBefore {
		return shaAfter, fmt.Errorf("mcp_config.json SHA-256 mismatch after restore: before=%s after=%s", shaBefore, shaAfter)
	}
	if err := os.Remove(configPath + mcpBackupSuffix); err != nil && !errors.Is(err, os.ErrNotExist) {
		return shaAfter, fmt.Errorf("failed to remove mcp_config.json backup: %w", err)
	}
	return shaAfter, nil
}

// writeBackup publishes the backup in one step, so a crash never leaves half of it.
func writeBackup(path string, content []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(content)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

package antigravity

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const mcpOriginal = `{"mcpServers":{"context7":{"command":"npx"}},"outra":1}` + "\n"

func writeMCPConfig(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "mcp_config.json")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func wantFile(t *testing.T, path, want string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil || string(b) != want {
		t.Fatalf("%s = %q (err %v), want %q", filepath.Base(path), b, err, want)
	}
}

func wantMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("%s should not exist (err %v)", filepath.Base(path), err)
	}
}

// TestHelperIsolateAndCrash is not a test: the parent runs it in a child process
// that dies while the global MCP config is emptied.
func TestHelperIsolateAndCrash(t *testing.T) {
	p := os.Getenv("MYO_TEST_CRASH_CONFIG")
	if p == "" {
		t.Skip("helper process")
	}
	if _, _, err := IsolateGlobalMCPConfig(context.Background(), p); err != nil {
		os.Exit(4)
	}
	os.Exit(3)
}

func crashDuringIsolation(t *testing.T, cfg string) {
	t.Helper()
	c := exec.Command(os.Args[0], "-test.run=^TestHelperIsolateAndCrash$")
	c.Env = append(os.Environ(), "MYO_TEST_CRASH_CONFIG="+cfg)
	_ = c.Run()
	if code := c.ProcessState.ExitCode(); code != 3 {
		t.Fatalf("helper exit = %d, want 3", code)
	}
	if b, _ := os.ReadFile(cfg); strings.Contains(string(b), "context7") {
		t.Fatal("setup: config should be empty after the crash")
	}
}

func TestIsolate_RecoversAfterCrash(t *testing.T) {
	t.Parallel()
	cfg := writeMCPConfig(t, mcpOriginal)
	crashDuringIsolation(t, cfg)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, restore, err := IsolateGlobalMCPConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("a crashed run must not block the next one: %v", err)
	}
	if _, err := restore(); err != nil {
		t.Fatal(err)
	}
	wantFile(t, cfg, mcpOriginal)
	wantMissing(t, cfg+mcpBackupSuffix)
	wantMissing(t, cfg+mcpLockSuffix)
}

func TestIsolate_IgnoresLockFileLeftByOlderVersion(t *testing.T) {
	t.Parallel()
	cfg := writeMCPConfig(t, mcpOriginal)
	if err := os.WriteFile(cfg+mcpLockSuffix, []byte("pid=1 time=antigo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, restore, err := IsolateGlobalMCPConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restore(); err != nil {
		t.Fatal(err)
	}
	wantFile(t, cfg, mcpOriginal)
}

func TestIsolate_WaitsForLiveOwner(t *testing.T) {
	t.Parallel()
	cfg := writeMCPConfig(t, mcpOriginal)
	_, restore, err := IsolateGlobalMCPConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, _, err := IsolateGlobalMCPConfig(ctx, cfg); err == nil {
		t.Fatal("second isolation must wait while the first is active")
	}
	if err := RecoverGlobalMCPConfig(cfg); err != nil {
		t.Fatalf("recovery must skip a live owner: %v", err)
	}
	if b, _ := os.ReadFile(cfg); strings.Contains(string(b), "context7") {
		t.Fatal("recovery restored the config under a live run")
	}
	if _, err := restore(); err != nil {
		t.Fatal(err)
	}
	wantFile(t, cfg, mcpOriginal)
}

func TestRecoverGlobalMCPConfig(t *testing.T) {
	t.Parallel()
	const edited = `{"mcpServers":{"novo":{"command":"x"}}}`
	tests := []struct {
		name, current string
		want          string
		wantArchived  bool
	}{
		{"emptied config is restored", `{"mcpServers":{}}`, mcpOriginal, false},
		{"half-written config is restored", `{"mcpSer`, mcpOriginal, false},
		{"already restored config only drops the backup", mcpOriginal, mcpOriginal, false},
		{"servers added after the crash are kept", edited, edited, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := writeMCPConfig(t, tt.current)
			if err := os.WriteFile(cfg+mcpBackupSuffix, []byte(mcpOriginal), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := RecoverGlobalMCPConfig(cfg); err != nil {
				t.Fatal(err)
			}
			wantFile(t, cfg, tt.want)
			wantMissing(t, cfg+mcpBackupSuffix)
			archived, _ := filepath.Glob(cfg + mcpBackupSuffix + "-*")
			if (len(archived) == 1) != tt.wantArchived {
				t.Fatalf("archived backups = %v, want archived=%v", archived, tt.wantArchived)
			}
			if tt.wantArchived {
				wantFile(t, archived[0], mcpOriginal)
			}
		})
	}
}

func TestIsolate_FailedRestoreKeepsBackup(t *testing.T) {
	t.Parallel()
	cfg := writeMCPConfig(t, mcpOriginal)
	_, restore, err := IsolateGlobalMCPConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cfg, "bloqueio"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := restore(); err == nil {
		t.Fatal("restore should fail")
	}
	wantFile(t, cfg+mcpBackupSuffix, mcpOriginal)
}

func TestRunNative_RecoversMCPConfigFromCrashedRun(t *testing.T) {
	cfg := writeMCPConfig(t, `{"mcpServers":{}}`)
	if err := os.WriteFile(cfg+mcpBackupSuffix, []byte(mcpOriginal), 0o600); err != nil {
		t.Fatal(err)
	}
	h, _ := newHarness(running(), idle(finalStep("OK")))
	h.a.MCPConfigPath = cfg
	if res, err := h.a.RunTask(context.Background(), nativeCmd()); err != nil {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	wantFile(t, cfg, mcpOriginal)
}

func TestIsolate_ConcurrentRunsTakeTurns(t *testing.T) {
	t.Parallel()
	cfg := writeMCPConfig(t, mcpOriginal)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	errs := make(chan error, 8)
	for range cap(errs) {
		go func() {
			var err error
			for i := 0; i < 5 && err == nil; i++ {
				var restore func() (string, error)
				if _, restore, err = IsolateGlobalMCPConfig(ctx, cfg); err == nil {
					_, err = restore()
				}
			}
			errs <- err
		}()
	}
	for range cap(errs) {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	wantFile(t, cfg, mcpOriginal)
	wantMissing(t, cfg+mcpBackupSuffix)
}

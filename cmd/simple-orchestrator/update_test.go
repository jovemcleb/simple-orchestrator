package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIsNewerVersion(t *testing.T) {
	t.Parallel()
	cases := []struct {
		cur, lat string
		want     bool
	}{
		{"v0.1.2", "v0.2.0", true},
		{"v0.2.0", "v0.10.0", true},
		{"0.2.0", "v0.2.1", true},
		{"v0.2.0", "v0.2.0", false},
		{"v0.2.1", "v0.2.0", false},
		{"dev", "v0.2.0", false},
		{"", "v0.2.0", false},
		{"v0.2.0", "invalid", false},
	}
	for _, tc := range cases {
		if got := isNewerVersion(tc.cur, tc.lat); got != tc.want {
			t.Errorf("isNewerVersion(%q, %q) = %v, want %v", tc.cur, tc.lat, got, tc.want)
		}
	}
}

func TestCheckUpdateCached_TTL(t *testing.T) {
	dir := t.TempDir()
	calls := 0
	curTime := time.Date(2026, 12, 14, 19, 0, 0, 0, time.UTC)

	origFetcher, origNow := latestReleaseFetcher, nowFunc
	t.Cleanup(func() {
		latestReleaseFetcher = origFetcher
		nowFunc = origNow
	})
	nowFunc = func() time.Time { return curTime }
	latestReleaseFetcher = func(context.Context) (string, string, error) {
		calls++
		if calls == 1 {
			return "v0.2.0", "https://example.invalid/v0.2.0", nil
		}
		return "v0.3.0", "https://example.invalid/v0.3.0", nil
	}

	c1, err := checkUpdateCached(context.Background(), dir, false, time.Second)
	if err != nil || c1.LatestTag != "v0.2.0" || calls != 1 {
		t.Fatalf("first check got=%+v err=%v calls=%d", c1, err, calls)
	}

	// Within 24h TTL: uses cache without calling fetcher again.
	curTime = curTime.Add(12 * time.Hour)
	c2, err := checkUpdateCached(context.Background(), dir, false, time.Second)
	if err != nil || c2.LatestTag != "v0.2.0" || calls != 1 {
		t.Fatalf("cached check got=%+v err=%v calls=%d", c2, err, calls)
	}

	// After 24h TTL: refreshes cache.
	curTime = curTime.Add(13 * time.Hour)
	c3, err := checkUpdateCached(context.Background(), dir, false, time.Second)
	if err != nil || c3.LatestTag != "v0.3.0" || calls != 2 {
		t.Fatalf("refreshed check got=%+v err=%v calls=%d", c3, err, calls)
	}

	if _, err := os.Stat(filepath.Join(dir, "update_check.json")); err != nil {
		t.Fatalf("expected cache file: %v", err)
	}
}

func TestMaybePrintUpdateNotice(t *testing.T) {
	origVer, origFetcher, origNow := version, latestReleaseFetcher, nowFunc
	t.Cleanup(func() {
		version = origVer
		latestReleaseFetcher = origFetcher
		nowFunc = origNow
	})
	nowFunc = func() time.Time { return time.Date(2026, 12, 14, 19, 0, 0, 0, time.UTC) }

	// Seed a fresh cache so no real default store path is touched awkwardly; still set SIMPLE_ORCHESTRATOR_STATE_DIR via stateDir helper:
	dir := t.TempDir()
	latestReleaseFetcher = func(context.Context) (string, string, error) {
		return "v0.3.0", "https://example.invalid/v0.3.0", nil
	}

	version = "v0.2.0"
	t.Setenv("SIMPLE_ORCHESTRATOR_NO_UPDATE_CHECK", "")
	var errBuf bytes.Buffer
	maybePrintUpdateNotice(context.Background(), dir, &errBuf)
	if !strings.Contains(errBuf.String(), "v0.3.0") || !strings.Contains(errBuf.String(), "simple-orchestrator update") {
		t.Fatalf("expected update notice in stderr, got %q", errBuf.String())
	}

	// Disabled via env var.
	errBuf.Reset()
	t.Setenv("SIMPLE_ORCHESTRATOR_NO_UPDATE_CHECK", "1")
	maybePrintUpdateNotice(context.Background(), dir, &errBuf)
	if errBuf.Len() != 0 {
		t.Fatalf("expected suppressed notice when env var set, got %q", errBuf.String())
	}

	// Dev build skips check.
	t.Setenv("SIMPLE_ORCHESTRATOR_NO_UPDATE_CHECK", "")
	version = "dev"
	maybePrintUpdateNotice(context.Background(), dir, &errBuf)
	if errBuf.Len() != 0 {
		t.Fatalf("expected no notice for dev build, got %q", errBuf.String())
	}

	// Network errors are silently ignored.
	version = "v0.2.0"
	dirOffline := t.TempDir()
	latestReleaseFetcher = func(context.Context) (string, string, error) {
		return "", "", errors.New("offline")
	}
	maybePrintUpdateNotice(context.Background(), dirOffline, &errBuf)
	if errBuf.Len() != 0 {
		t.Fatalf("expected silent ignore on offline error, got %q", errBuf.String())
	}
}

func TestRunCLI_Update(t *testing.T) {
	origVer, origFetcher, origRunner := version, latestReleaseFetcher, updateRunner
	t.Cleanup(func() {
		version = origVer
		latestReleaseFetcher = origFetcher
		updateRunner = origRunner
	})

	dir := t.TempDir()
	latestReleaseFetcher = func(context.Context) (string, string, error) {
		return "v0.3.0", "https://github.com/jovemcleb/simple-orchestrator/releases/tag/v0.3.0", nil
	}

	// 1. --check when outdated.
	version = "v0.2.0"
	var out, errBuf bytes.Buffer
	if code := runCLI(context.Background(), []string{"update", "--check", "--state-dir", dir}, &out, &errBuf, nil); code != 0 {
		t.Fatalf("update --check exit=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "v0.2.0 → v0.3.0") {
		t.Fatalf("unexpected --check output: %q", out.String())
	}

	// 2. update when already on latest does not invoke runner.
	version = "v0.3.0"
	ran := false
	updateRunner = func(context.Context, string, io.Writer, io.Writer) error {
		ran = true
		return nil
	}
	out.Reset()
	errBuf.Reset()
	if code := runCLI(context.Background(), []string{"update", "--state-dir", dir}, &out, &errBuf, nil); code != 0 {
		t.Fatalf("update up-to-date exit=%d stderr=%s", code, errBuf.String())
	}
	if ran || !strings.Contains(out.String(), "mais recente") {
		t.Fatalf("expected no runner call when up to date, ran=%v out=%q", ran, out.String())
	}

	// 3. update when outdated invokes runner with latest tag.
	version = "v0.2.0"
	var gotTag string
	updateRunner = func(_ context.Context, tag string, _ io.Writer, _ io.Writer) error {
		gotTag = tag
		return nil
	}
	out.Reset()
	errBuf.Reset()
	if code := runCLI(context.Background(), []string{"update", "--state-dir", dir}, &out, &errBuf, nil); code != 0 {
		t.Fatalf("update install exit=%d stderr=%s", code, errBuf.String())
	}
	if gotTag != "v0.3.0" {
		t.Fatalf("expected runner called with v0.3.0, got %q", gotTag)
	}

	// Verify cache JSON is valid.
	b, err := os.ReadFile(filepath.Join(dir, "update_check.json"))
	if err != nil {
		t.Fatalf("cache missing: %v", err)
	}
	var cached updateCheckCache
	if json.Unmarshal(b, &cached) != nil || cached.LatestTag != "v0.3.0" {
		t.Fatalf("unexpected cache: %s", string(b))
	}
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/jovemcleb/simple-orchestrator/internal/store"
)

const (
	defaultReleasesAPIURL   = "https://api.github.com/repos/jovemcleb/simple-orchestrator/releases/latest"
	defaultInstallScriptURL = "https://raw.githubusercontent.com/jovemcleb/simple-orchestrator/main/install.ps1"
	defaultInstallShURL     = "https://raw.githubusercontent.com/jovemcleb/simple-orchestrator/main/install.sh"
	updateCheckTTL          = 24 * time.Hour
	passiveCheckTimeout     = 2 * time.Second
	explicitCheckTimeout    = 10 * time.Second
)

// Injectable hooks so unit tests never perform real network calls or spawn PowerShell.
var (
	latestReleaseFetcher func(ctx context.Context) (tag, url string, err error)                = fetchLatestRelease
	updateRunner         func(ctx context.Context, tag string, stdout, stderr io.Writer) error = runInstallScriptUpdate
	nowFunc              func() time.Time                                                      = time.Now
)

type updateCheckCache struct {
	LatestTag  string    `json:"latest_tag"`
	ReleaseURL string    `json:"release_url,omitempty"`
	CheckedAt  time.Time `json:"checked_at"`
}

func parseSemverParts(v string) ([3]int, bool) {
	var parts [3]int
	s := strings.TrimSpace(v)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if s == "" || strings.EqualFold(s, "dev") {
		return parts, false
	}
	if idx := strings.IndexAny(s, "-+"); idx >= 0 {
		s = s[:idx]
	}
	seg := strings.Split(s, ".")
	if len(seg) != 3 {
		return parts, false
	}
	for i := 0; i < 3; i++ {
		n, err := strconv.Atoi(seg[i])
		if err != nil || n < 0 {
			return parts, false
		}
		parts[i] = n
	}
	return parts, true
}

func isNewerVersion(current, latest string) bool {
	cur, okCur := parseSemverParts(current)
	lat, okLat := parseSemverParts(latest)
	if !okCur || !okLat {
		return false
	}
	for i := 0; i < 3; i++ {
		if lat[i] != cur[i] {
			return lat[i] > cur[i]
		}
	}
	return false
}

func updateCachePath(stateDir string) (string, error) {
	st, err := store.New(stateDir)
	if err != nil {
		return "", err
	}
	return filepath.Join(st.BaseDir(), "update_check.json"), nil
}

func readUpdateCache(path string) (*updateCheckCache, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c updateCheckCache
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

func checkUpdateCached(ctx context.Context, stateDir string, force bool, timeout time.Duration) (updateCheckCache, error) {
	cachePath, err := updateCachePath(stateDir)
	if err == nil && !force {
		if c, rerr := readUpdateCache(cachePath); rerr == nil && c.LatestTag != "" {
			if nowFunc().Sub(c.CheckedAt) < updateCheckTTL {
				return *c, nil
			}
		}
	}

	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	tag, relURL, err := latestReleaseFetcher(cctx)
	if err != nil {
		return updateCheckCache{}, err
	}
	res := updateCheckCache{
		LatestTag:  strings.TrimSpace(tag),
		ReleaseURL: strings.TrimSpace(relURL),
		CheckedAt:  nowFunc().UTC(),
	}
	if cachePath != "" {
		if b, merr := json.MarshalIndent(res, "", "  "); merr == nil {
			_ = writeFileAtomic(cachePath, b)
		}
	}
	return res, nil
}

func maybePrintUpdateNotice(ctx context.Context, stateDir string, stderr io.Writer) {
	if stderr == nil {
		return
	}
	if v := strings.TrimSpace(os.Getenv("SIMPLE_ORCHESTRATOR_NO_UPDATE_CHECK")); v == "1" || strings.EqualFold(v, "true") {
		return
	}
	cur := strings.TrimSpace(version)
	if cur == "" || strings.EqualFold(cur, "dev") {
		return
	}
	c, err := checkUpdateCached(ctx, stateDir, false, passiveCheckTimeout)
	if err != nil || !isNewerVersion(cur, c.LatestTag) {
		return
	}
	fmt.Fprintf(stderr, "Nova versão disponível: %s (atual: %s). Atualize com: simple-orchestrator update\n", c.LatestTag, cur)
}

func fetchLatestRelease(ctx context.Context) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, defaultReleasesAPIURL, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", "simple-orchestrator/"+version)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("consulta de release falhou: HTTP %d", resp.StatusCode)
	}
	var payload struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return "", "", err
	}
	if strings.TrimSpace(payload.TagName) == "" {
		return "", "", errors.New("resposta da release sem tag_name")
	}
	return strings.TrimSpace(payload.TagName), strings.TrimSpace(payload.HTMLURL), nil
}

func runInstallScriptUpdate(ctx context.Context, targetTag string, stdout, stderr io.Writer) error {
	scriptName := "install.ps1"
	fallbackURL := defaultInstallScriptURL
	if runtime.GOOS != "windows" {
		scriptName = "install.sh"
		fallbackURL = defaultInstallShURL
	}

	urls := []string{fallbackURL}
	if tag := strings.TrimSpace(targetTag); tag != "" {
		tagURL := fmt.Sprintf("https://raw.githubusercontent.com/jovemcleb/simple-orchestrator/%s/%s", tag, scriptName)
		urls = []string{tagURL, fallbackURL}
	}

	var body []byte
	var lastStatus int
	for i, scriptURL := range urls {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, scriptURL, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", "simple-orchestrator/"+version)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		lastStatus = resp.StatusCode
		if resp.StatusCode == http.StatusNotFound && i+1 < len(urls) {
			_ = resp.Body.Close()
			continue
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			return fmt.Errorf("download do instalador falhou: HTTP %d", resp.StatusCode)
		}
		var rerr error
		body, rerr = io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		_ = resp.Body.Close()
		if rerr != nil {
			return rerr
		}
		break
	}
	if len(body) == 0 {
		return fmt.Errorf("download do instalador falhou: HTTP %d", lastStatus)
	}

	// Isolate the script in a private temp directory so install.sh never treats
	// unrelated or attacker-planted files in shared /tmp as ROOT.
	tmpDir, err := os.MkdirTemp("", "simple-orchestrator-update-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)
	_ = os.Chmod(tmpDir, 0o700)
	tmpPath := filepath.Join(tmpDir, scriptName)
	if err := os.WriteFile(tmpPath, body, 0o700); err != nil {
		return err
	}

	var c *exec.Cmd
	if runtime.GOOS == "windows" {
		psArgs := []string{"-NoLogo", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", tmpPath}
		if strings.TrimSpace(targetTag) != "" {
			psArgs = append(psArgs, "-Version", strings.TrimSpace(targetTag))
		}
		c = exec.CommandContext(ctx, "powershell.exe", psArgs...)
	} else {
		shArgs := []string{tmpPath}
		if strings.TrimSpace(targetTag) != "" {
			shArgs = append(shArgs, "--version", strings.TrimSpace(targetTag))
		}
		c = exec.CommandContext(ctx, "bash", shArgs...)
	}
	c.Stdout = stdout
	c.Stderr = stderr
	return c.Run()
}

func runUpdate(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(stderr)
	stateDir := fs.String("state-dir", "", "Override state directory")
	checkOnly := fs.Bool("check", false, "Only check whether a newer release is available")
	targetVersion := fs.String("version", "", "Specific release tag to install (e.g. v0.2.0)")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	reqTag := strings.TrimSpace(*targetVersion)
	cur := strings.TrimSpace(version)

	if *checkOnly {
		c, err := checkUpdateCached(ctx, *stateDir, true, explicitCheckTimeout)
		if err != nil {
			fmt.Fprintf(stderr, "não foi possível verificar atualizações: %v\n", err)
			return 1
		}
		if cur == "" || strings.EqualFold(cur, "dev") {
			fmt.Fprintf(stdout, "Última release publicada: %s (versão local: %s).\n", c.LatestTag, cur)
			if c.ReleaseURL != "" {
				fmt.Fprintln(stdout, c.ReleaseURL)
			}
			return 0
		}
		if isNewerVersion(cur, c.LatestTag) {
			fmt.Fprintf(stdout, "Atualização disponível: %s → %s\n", cur, c.LatestTag)
			if c.ReleaseURL != "" {
				fmt.Fprintln(stdout, c.ReleaseURL)
			}
			fmt.Fprintln(stdout, "Rode `simple-orchestrator update` para atualizar.")
			return 0
		}
		fmt.Fprintf(stdout, "simple-orchestrator já está atualizado (%s).\n", cur)
		return 0
	}

	if reqTag == "" {
		c, err := checkUpdateCached(ctx, *stateDir, true, explicitCheckTimeout)
		if err != nil {
			fmt.Fprintf(stderr, "não foi possível verificar a última release: %v\n", err)
			return 1
		}
		reqTag = c.LatestTag
		if cur != "" && !strings.EqualFold(cur, "dev") && !isNewerVersion(cur, reqTag) {
			fmt.Fprintf(stdout, "simple-orchestrator já está na versão mais recente (%s).\n", cur)
			return 0
		}
	}

	fmt.Fprintf(stdout, "Atualizando simple-orchestrator (%s → %s)...\n", cur, reqTag)
	if err := updateRunner(ctx, reqTag, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "falha ao atualizar: %v\n", err)
		return 1
	}
	return 0
}

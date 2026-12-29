package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jovemcleb/simple-orchestrator/internal/protocol"
	"github.com/jovemcleb/simple-orchestrator/internal/runtime"
)

type summaryResponse struct {
	OK               bool           `json:"ok"`
	SummaryFile      string         `json:"summary_file"`
	SummaryTruncated bool           `json:"summary_truncated"`
	SummaryBytes     int            `json:"summary_bytes"`
	Event            protocol.Event `json:"event"`
}

func decodeSummaryResponse(t *testing.T, raw []byte) summaryResponse {
	t.Helper()
	var r summaryResponse
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatalf("unmarshal error = %v\n%s", err, raw)
	}
	return r
}

func assertShortened(t *testing.T, r summaryResponse, full string) {
	t.Helper()
	if !r.OK || !r.SummaryTruncated || r.SummaryBytes != len(full) {
		t.Fatalf("ok=%v truncated=%v bytes=%d, want true/true/%d", r.OK, r.SummaryTruncated, r.SummaryBytes, len(full))
	}
	if len(r.Event.Summary) > maxInlineSummaryBytes {
		t.Fatalf("inline summary has %d bytes, limit is %d", len(r.Event.Summary), maxInlineSummaryBytes)
	}
	if !strings.Contains(r.Event.Summary, "summary_file") {
		t.Fatal("the shortened summary does not point to summary_file")
	}
	b, err := os.ReadFile(r.SummaryFile)
	if err != nil || string(b) != full {
		t.Fatalf("summary_file: err=%v len=%d, want the full %d bytes", err, len(b), len(full))
	}
}

func longSummary() string { return strings.Repeat("Análise com acentuação.\n", 2000) }

func TestDelegate_ShortensLongSummaryAndKeepsFullFile(t *testing.T) {
	stateDir := t.TempDir()
	full := longSummary()
	workers := map[protocol.Provider]runtime.WorkerRunner{protocol.ProviderAntigravity: &fakeCLIWorker{summary: full}}
	args := append([]string{"delegate"}, detachArgs(stateDir, "k-long")[2:]...)

	// The second call is served from the stored event and must be limited too.
	for _, call := range []string{"first", "duplicate"} {
		var out, errOut bytes.Buffer
		if code := runCLI(context.Background(), args, &out, &errOut, workers); code != 0 {
			t.Fatalf("%s: exit=%d stderr=%s", call, code, errOut.String())
		}
		assertShortened(t, decodeSummaryResponse(t, out.Bytes()), full)
	}
}

func TestCollect_ShortensLongSummary(t *testing.T) {
	h := newDetachHarness(t)
	stateDir := t.TempDir()
	full := longSummary()
	workers := map[protocol.Provider]runtime.WorkerRunner{protocol.ProviderAntigravity: &fakeCLIWorker{summary: full}}
	if code := runCLI(context.Background(), detachArgs(stateDir, "k-long"), &bytes.Buffer{}, &bytes.Buffer{}, workers); code != 0 {
		t.Fatalf("detach exit=%d", code)
	}
	if code := runCLI(context.Background(), h.childArgs, &bytes.Buffer{}, &bytes.Buffer{}, workers); code != 0 {
		t.Fatalf("child exit=%d", code)
	}

	var out, errOut bytes.Buffer
	if code := runCLI(context.Background(), collectArgs(stateDir, "k-long"), &out, &errOut, nil); code != 0 {
		t.Fatalf("collect exit=%d stderr=%s", code, errOut.String())
	}
	assertShortened(t, decodeSummaryResponse(t, out.Bytes()), full)

	out.Reset()
	if code := runCLI(context.Background(), append(collectArgs(stateDir, "k-long"), "--summary-only"), &out, &errOut, nil); code != 0 || out.String() != full {
		t.Fatalf("--summary-only: exit=%d len=%d, want the full %d bytes", code, out.Len(), len(full))
	}
}

func TestInlineSummary(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "x.summary.md")

	exact := strings.Repeat("a", maxInlineSummaryBytes)
	if got, cut := inlineSummary(path, exact); cut || got != exact {
		t.Fatalf("a summary at the limit was changed (cut=%v len=%d)", cut, len(got))
	}

	// No line breaks and multi-byte runes: the cut must not split a character.
	got, cut := inlineSummary(path, "x"+strings.Repeat("ção", maxInlineSummaryBytes))
	if !cut || !utf8.ValidString(got) || len(got) > maxInlineSummaryBytes || len(got) < maxInlineSummaryBytes-300 {
		t.Fatalf("cut=%v valid=%v len=%d", cut, utf8.ValidString(got), len(got))
	}

	// Without the full copy on disk nothing may be dropped.
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, cut := inlineSummary(filepath.Join(blocker, "x.summary.md"), longSummary()); cut || got != longSummary() {
		t.Fatal("the summary was shortened although the full copy could not be written")
	}
}

package antigravity

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRunNative_ReportsUsageOfResumedTurn(t *testing.T) {
	h, _ := newHarness(idle(finalStep("ok")))
	cmd := nativeCmd()
	cmd.WorkerSessionID = "conv-1"
	res, err := h.a.RunTask(context.Background(), cmd)
	if err != nil {
		t.Fatal(err)
	}
	if res.Usage == nil || res.Usage.InputTokens != 100 || res.Usage.CacheReadTokens != 50 || res.Usage.OutputTokens != 5 {
		t.Fatalf("usage: %+v", res.Usage)
	}
}

func TestResumedUsage_CountsOnlyAfterThePrompt(t *testing.T) {
	base := t.TempDir()
	path := transcriptPath(base, "conv-1", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	const content = `{"type":"USER_INPUT","content":"antigo"}
{"type":"PLANNER_RESPONSE","input_tokens":900,"output_tokens":90,"cache_read_tokens":800}
{"type":"USER_INPUT","content":"tarefa [nonce-1]"}
{"type":"PLANNER_RESPONSE","input_tokens":10,"output_tokens":2,"cache_read_tokens":7}
{"type":"PLANNER_RESPONSE","input_tokens":20,"output_tokens":3,"cache_read_tokens":8}
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	u := resumedUsage(base, "conv-1", "nonce-1")
	if u == nil || u.InputTokens != 30 || u.OutputTokens != 5 || u.CacheReadTokens != 15 || u.TotalTokens != 35 {
		t.Fatalf("usage: %+v", u)
	}
	if u := resumedUsage(base, "conv-1", "outro"); u != nil {
		t.Fatalf("prompt not found: got %+v, want unknown", u)
	}
}

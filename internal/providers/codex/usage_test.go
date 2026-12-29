package codex

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jovemcleb/simple-orchestrator/internal/protocol"
)

func tokenCount(t time.Time, input, cached, output, reasoning int) string {
	return rolloutLine(t, "event_msg", fmt.Sprintf(
		`{"type":"token_count","info":{"total_token_usage":{"input_tokens":%d,"cached_input_tokens":%d,"output_tokens":%d,"reasoning_output_tokens":%d,"total_tokens":%d}}}`,
		input, cached, output, reasoning, input+output))
}

// Codex counts tokens for the whole session, so a resumed turn is the difference.
func TestTurnUsage_DiscountsEarlierTurns(t *testing.T) {
	start := time.Now()
	old, now := start.Add(-time.Hour), start.Add(time.Second)
	for name, tc := range map[string]struct {
		lines []string
		want  *protocol.Usage
	}{
		"resumed": {
			[]string{tokenCount(old, 500, 200, 50, 20), tokenCount(old, 1000, 400, 100, 40), tokenCount(now, 1100, 450, 105, 41), tokenCount(now, 1300, 600, 120, 45)},
			&protocol.Usage{InputTokens: 300, CacheReadTokens: 200, OutputTokens: 20, ThinkingTokens: 5, TotalTokens: 320},
		},
		"counter restarted": {
			[]string{tokenCount(old, 1000, 400, 100, 40), tokenCount(now, 80, 30, 5, 1)},
			&protocol.Usage{InputTokens: 80, CacheReadTokens: 30, OutputTokens: 5, ThinkingTokens: 1, TotalTokens: 85},
		},
		"nothing recorded in this turn": {[]string{tokenCount(old, 1000, 400, 100, 40)}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			content := strings.Join(tc.lines, "\n") + "\n"
			if err := os.WriteFile(filepath.Join(dir, "rollout-x-sess-1.jsonl"), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			got := resumedUsage(dir, "sess-1", start)
			if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
	if got := resumedUsage(t.TempDir(), "sess-1", start); got != nil {
		t.Fatalf("missing session file: got %+v, want unknown", got)
	}
}

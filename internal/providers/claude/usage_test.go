package claude

import "testing"

// Claude Code writes one line per content block and repeats the message usage in
// each of them, so a message must be counted once, with its latest values.
func TestTrackerSession_CountsEachMessageOnce(t *testing.T) {
	tr := newTracker("sonnet")
	for _, line := range []string{
		`{"type":"assistant","message":{"id":"m1","model":"claude-sonnet-5-5","stop_reason":"tool_use","content":[{"type":"text","text":"Lendo"}],"usage":{"input_tokens":10,"cache_read_input_tokens":100,"output_tokens":1}}}`,
		`{"type":"assistant","message":{"id":"m1","model":"claude-sonnet-5-5","stop_reason":"tool_use","content":[{"type":"tool_use"}],"usage":{"input_tokens":10,"cache_read_input_tokens":100,"output_tokens":5}}}`,
		`{"type":"assistant","message":{"id":"m2","model":"claude-sonnet-5-5","stop_reason":"end_turn","content":[{"type":"text","text":"OK"}],"usage":{"input_tokens":20,"cache_read_input_tokens":110,"output_tokens":8}}}`,
	} {
		tr.feedSessionLine([]byte(line))
	}
	res, err := tr.result("sid")
	if err != nil {
		t.Fatal(err)
	}
	if u := res.Usage; u == nil || u.InputTokens != 240 || u.CacheReadTokens != 210 || u.OutputTokens != 13 || u.TotalTokens != 253 {
		t.Fatalf("usage: %+v", u)
	}
}

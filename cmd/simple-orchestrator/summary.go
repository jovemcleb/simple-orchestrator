package main

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// maxInlineSummaryBytes caps event.summary in the JSON that enters the calling
// chat, where every byte costs context on all later turns. The full text stays
// in summary_file and in collect --summary-only.
const maxInlineSummaryBytes = 16_000

// inlineSummary stores the full summary at path and returns the text to send to
// the chat, reporting whether it was shortened. If the full copy cannot be
// written, the summary is returned whole so nothing is lost.
func inlineSummary(path, summary string) (string, bool) {
	err := writeSummaryFile(path, summary, "")
	if err != nil || len(summary) <= maxInlineSummaryBytes {
		return summary, false
	}
	notice := fmt.Sprintf("\n\n[Resumo cortado: o texto completo tem %d bytes e está em summary_file.]", len(summary))
	end := maxInlineSummaryBytes - len(notice)
	for end > 0 && !utf8.RuneStart(summary[end]) {
		end--
	}
	head := summary[:end]
	// Prefer a line break, unless that would drop a large part of the text.
	if i := strings.LastIndexByte(head, '\n'); i > end*9/10 {
		head = head[:i]
	}
	return strings.TrimRight(head, " \r\n") + notice, true
}

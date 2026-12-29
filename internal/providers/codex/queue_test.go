package codex

import (
	"reflect"
	"testing"
)

func TestQueueArgv_PassesTheMessageAsOneArgument(t *testing.T) {
	msg := "linha 1\n\n& \"C:\\x y\\bin.exe\" collect --run-key 'a b'"
	got, err := queueArgv(`C:\tools\codex.exe`, "01a15543-4df3-78b3-853e-3dd07a139b28", msg)
	want := []string{`C:\tools\codex.exe`, "queue", "--thread", "01a15543-4df3-78b3-853e-3dd07a139b28", "--message", msg}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("argv = %q, %v", got, err)
	}
}

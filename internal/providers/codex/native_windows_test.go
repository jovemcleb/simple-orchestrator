//go:build windows

package codex

import (
	"strings"
	"testing"
)

func TestWTArgs_PowerShellProfileFixedTitleNoPrompt(t *testing.T) {
	args := wtArgs(`C:\Users\Example User\proj`, "Simple Orchestrator · agy", `C:\Temp\launch-1.ps1`)
	joined := strings.Join(args, " ")
	for _, want := range []string{"-w new new-tab", "-p " + windowsPowerShellProfile, "--title Simple Orchestrator · agy", "--suppressApplicationTitle", `-d C:\Users\Example User\proj`, `-File C:\Temp\launch-1.ps1`} {
		if !strings.Contains(joined, want) {
			t.Fatalf("wt args missing %q: %v", want, args)
		}
	}
}

func TestWrapperScript_RecordsCLIPidAndKeepsPromptIntact(t *testing.T) {
	prompt := "Revise; liste 3 itens & não use \"aspas\" | it's ok"
	s := wrapperScript(`C:\proj`, []string{`C:\bin\agy.exe`, "-i", prompt}, `C:\Temp\pid-1.txt`)
	if !strings.Contains(s, "$psi.Arguments = '-i "+strings.ReplaceAll(commandLine([]string{prompt}), "'", "''")+"'") {
		t.Fatalf("prompt must be passed as a prebuilt, single-quoted argument string:\n%s", s)
	}
	if !strings.Contains(s, `WriteAllText('C:\Temp\pid-1.txt.tmp', [string]$p.Id)`) || !strings.Contains(s, `Move('C:\Temp\pid-1.txt.tmp', 'C:\Temp\pid-1.txt')`) {
		t.Fatalf("wrapper must publish the CLI PID atomically:\n%s", s)
	}
	if strings.Index(s, "WriteAllText") > strings.Index(s, "WaitForExit") {
		t.Fatalf("PID must be written before waiting:\n%s", s)
	}
	if strings.Contains(wrapperScript(`C:\proj`, []string{`C:\bin\agy.exe`}, ""), "WriteAllText") {
		t.Fatal("no PID file is written when none is requested")
	}
}

func TestWindowTitle(t *testing.T) {
	cases := map[string][]string{
		"Simple Orchestrator · agy":   {`C:\Users\x\AppData\Local\agy\bin\agy.EXE`, "-i", "p"},
		"Simple Orchestrator · codex": {`C:\nodejs\node.exe`, `C:\npm\node_modules\@openai\codex\bin\codex.js`, "p"},
	}
	for want, argv := range cases {
		if got := windowTitle(argv); got != want {
			t.Fatalf("windowTitle(%v) = %q, want %q", argv, got, want)
		}
	}
}

func TestInteractiveEnv_StripsDumbTermAndNoColor(t *testing.T) {
	got := strings.Join(interactiveEnv([]string{"PATH=C:\\bin", "TERM=dumb", "NO_COLOR=1", "CLICOLOR=0", "CI=false"}), "\n")
	for _, bad := range []string{"TERM=dumb", "NO_COLOR=", "CLICOLOR=0", "CI=false"} {
		if strings.Contains(got, bad) {
			t.Fatalf("interactiveEnv kept %q:\n%s", bad, got)
		}
	}
	for _, want := range []string{"PATH=C:\\bin", "CI=true", "COLORTERM=truecolor"} {
		if !strings.Contains(got, want) {
			t.Fatalf("interactiveEnv missing %q:\n%s", want, got)
		}
	}
	s := wrapperScript(`C:\proj`, []string{`C:\bin\agy.exe`}, "")
	for _, want := range []string{"Remove-Item Env:NO_COLOR", "$env:TERM -eq 'dumb'", "$env:COLORTERM = 'truecolor'"} {
		if !strings.Contains(s, want) {
			t.Fatalf("wrapperScript missing %q:\n%s", want, s)
		}
	}
}

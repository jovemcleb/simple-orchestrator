package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/jovemcleb/simple-orchestrator/internal/monitor"
	"github.com/jovemcleb/simple-orchestrator/internal/protocol"
	"github.com/jovemcleb/simple-orchestrator/internal/providers/antigravity"
	"github.com/jovemcleb/simple-orchestrator/internal/providers/claude"
	"github.com/jovemcleb/simple-orchestrator/internal/providers/codex"
	"github.com/jovemcleb/simple-orchestrator/internal/providers/copilot"
	"github.com/jovemcleb/simple-orchestrator/internal/queue"
	"github.com/jovemcleb/simple-orchestrator/internal/runtime"
	"github.com/jovemcleb/simple-orchestrator/internal/store"
	"github.com/jovemcleb/simple-orchestrator/internal/worktree"
)

func main() {
	os.Exit(runCLI(context.Background(), os.Args[1:], os.Stdout, os.Stderr, nil))
}

func runCLI(ctx context.Context, args []string, stdout, stderr io.Writer, customWorkers map[protocol.Provider]runtime.WorkerRunner) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printUsage(stdout)
		return 0
	}

	sub := args[0]
	rest := args[1:]

	switch sub {
	case "delegate":
		return runDelegate(ctx, rest, stdout, stderr, customWorkers)
	case "status":
		return runStatus(rest, stdout, stderr)
	case "ack":
		return runAck(rest, stdout, stderr)
	case "finish":
		return runFinish(rest, stdout, stderr)
	case "collect":
		return runCollect(rest, stdout, stderr)
	case "update":
		return runUpdate(ctx, rest, stdout, stderr)
	case "version", "--version", "-v":
		fmt.Fprintln(stdout, "simple-orchestrator "+version)
		maybePrintUpdateNotice(ctx, "", stderr)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown subcommand %q\n", sub)
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage: simple-orchestrator <subcommand> [flags]

Subcommands:
  delegate   Start or reuse a run, execute a worker task synchronously, and output structured JSON event
             (--detach runs it in the background and returns at once)
  collect    Read the result of a delegate --detach (exit 3 while still running)
  status     Inspect or recover a persisted run snapshot
  ack        Acknowledge receipt/processing of a worker event
  finish     Complete and close a run after all deliveries are acknowledged
  update     Check for or install the latest release (--check to only check)
  version    Print the version`)
}

// version is set at release build time with -ldflags "-X main.version=<tag>".
var version = "dev"

// terminalOpener opens the live terminal; tests replace it. noWatch is set by --no-watch.
var (
	terminalOpener      monitor.Opener = monitor.OpenTerminal
	noWatch             bool
	nativeWatch         bool
	claudeCLI           string
	copilotCLI          string
	experimentalCopilot bool
)

// disabledWorker rejects a provider that is present but not enabled.
type disabledWorker struct{ msg string }

func (d disabledWorker) RunTask(context.Context, protocol.CommandEnvelope) (runtime.WorkerResult, error) {
	return runtime.WorkerResult{Status: protocol.StatusFailed, Summary: d.msg}, errors.New(d.msg)
}

func buildEngine(stateDir, agyCLI, codexCLI, mcpConfig string, skipMCP bool, customWorkers map[protocol.Provider]runtime.WorkerRunner) (*runtime.Engine, *store.Store, error) {
	st, err := store.New(stateDir)
	if err != nil {
		return nil, nil, err
	}
	cx := codex.NewAdapter(codexCLI)
	native := nativeWatch && !noWatch
	cx.NativeWatch = native
	ag := antigravity.NewAdapter(agyCLI, mcpConfig, skipMCP)
	ag.NativeWatch = native
	cl := claude.NewAdapter(claudeCLI)
	cl.NativeWatch = native
	cp := copilot.NewAdapter(copilotCLI)
	cp.NativeWatch = native
	var copilotWorker runtime.WorkerRunner = cp
	if !experimentalCopilot {
		copilotWorker = disabledWorker{msg: "o worker Copilot é experimental e está desligado; use --experimental-copilot (requer a CLI do Copilot logada numa conta com acesso a modelos explícitos)"}
	}
	workers := map[protocol.Provider]runtime.WorkerRunner{
		protocol.ProviderAntigravity: ag,
		protocol.ProviderCodex:       cx,
		protocol.ProviderClaude:      cl,
		protocol.ProviderCopilot:     copilotWorker,
	}
	for k, v := range customWorkers {
		workers[k] = v
	}
	eng := runtime.NewEngine(st, workers)
	// --no-watch opens no window, but the live log is still written.
	opener := terminalOpener
	if noWatch {
		opener = nil
	}
	mon := monitor.New(st.BaseDir(), opener, nil)
	if native {
		mon.SetNative(string(protocol.ProviderCodex))
		mon.SetNative(string(protocol.ProviderAntigravity))
		mon.SetNative(string(protocol.ProviderClaude))
		mon.SetNative(string(protocol.ProviderCopilot))
	}
	eng.SetMonitor(mon)
	return eng, st, nil
}

func runDelegate(ctx context.Context, args []string, stdout, stderr io.Writer, customWorkers map[protocol.Provider]runtime.WorkerRunner) (code int) {
	fs := flag.NewFlagSet("delegate", flag.ContinueOnError)
	fs.SetOutput(stderr)

	stateDir := fs.String("state-dir", "", "Override state directory (default %LOCALAPPDATA%/SimpleOrchestrator)")
	runKey := fs.String("run-key", "", "Idempotency key for starting or reusing a run")
	runID := fs.String("run-id", "", "Explicit run ID")
	taskID := fs.String("task-id", "task-1", "Task ID")
	attemptID := fs.String("attempt-id", "att-1", "Attempt ID")
	maestraProvider := fs.String("maestra-provider", "", "Maestra provider (codex|antigravity|claude|copilot)")
	maestraSession := fs.String("maestra-session", "", "Explicit maestra session/conversation ID")
	workerProvider := fs.String("worker-provider", "", "Worker provider (codex|antigravity|claude|copilot)")
	workerSession := fs.String("worker-session", "", "Optional existing worker session ID for resume")
	workerProject := fs.String("worker-project", "", "Optional worker project name/ID when continuing in an existing chat or grouping a new chat")
	workerChat := fs.String("worker-chat", "", "Optional existing worker chat name/title to continue in (omit to start a new chat)")
	workerChatTitle := fs.String("worker-chat-title", "", "Optional display title when creating a new worker chat")
	workspace := fs.String("workspace", "", "Workspace directory path")
	target := fs.String("target", "", "Task target file or scope")
	change := fs.String("change", "", "Task change or inspection objective")
	constraints := fs.String("constraints", "Read-only; no product or database writes", "Task constraints")
	ownership := fs.String("ownership", "worker", "Task ownership")
	acceptance := fs.String("acceptance", "", "Observable acceptance criteria")
	prompt := fs.String("prompt", "", "Additional prompt instructions")
	model := fs.String("model", "default", "Requested worker model")
	effort := fs.String("effort", "", "Requested reasoning effort")
	timeoutSec := fs.Int("timeout", 0, "Optional worker timeout in seconds (0 = wait until turn completes)")
	readOnly := fs.Bool("read-only", false, "Run worker in read-only sandbox mode")
	skipMCP := fs.Bool("skip-headless-mcp", true, "Temporarily isolate global MCP config during headless Antigravity worker call")
	mcpConfig := fs.String("mcp-config", "", "Optional path to global mcp_config.json")
	agyCLI := fs.String("agy-cli", "", "Optional path to agy executable")
	codexCLI := fs.String("codex-cli", "", "Optional path to codex executable")
	fs.StringVar(&claudeCLI, "claude-cli", "", "Optional path to claude executable")
	fs.StringVar(&copilotCLI, "copilot-cli", "", "Experimental: optional path to the copilot executable (default: copilot on PATH)")
	fs.BoolVar(&experimentalCopilot, "experimental-copilot", false, "Experimental: enable the GitHub Copilot CLI worker (requires explicit --model and --effort)")
	autoAck := fs.Bool("auto-ack", false, "Automatically mark delivery acknowledged upon synchronous stdout return")
	fs.BoolVar(&noWatch, "no-watch", false, "Open no window at all: workers run headless with the structured stream (the live log is still written)")
	fs.BoolVar(&nativeWatch, "watch-native", true, "Open the worker's interactive CLI screen in its own window with the task as the first prompt; the bridge returns when that turn ends (validated from the CLI's session files) and the window stays open. Use --watch-native=false for the headless worker plus the read-only follow-along log terminal. Closing the window before the turn ends aborts the task")

	maxParallel := fs.String("max-parallel", "", "Workers allowed to run at once, per provider; extra delegations wait in a queue. A number for every provider or a list such as codex=2,antigravity=4 (0 = no limit). Default: $"+queue.EnvVar+" or "+strconv.Itoa(queue.DefaultLimit))
	isolate := fs.Bool("worktree", false, "Run the worker in its own git worktree, a copy of the workspace with its uncommitted changes (ignored files stay out). The workspace is not touched; event.worktree returns the changes as a patch. Starts a new chat")
	dependsOn := fs.String("depends-on", "", "Comma-separated task IDs of the same run (same --run-key) that must succeed first; their results are added to this task's prompt")
	detach := fs.Bool("detach", false, "Run the delegation in a hidden background process and return at once; a Windows notification announces the end and `collect` returns the result. Requires --run-key or --run-id")
	wake := fs.Bool("wake", true, "With --detach and a Codex maestra, send a short message to the calling chat when the delegation ends, so it reads the result by itself. Use --wake=false for a task whose result only another task needs")
	resultFile := fs.String("result-file", "", "Internal: file where a detached delegation writes its JSON result")
	notify := fs.Bool("notify", false, "Show a Windows notification when the delegation ends (set automatically by --detach)")

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	if *resultFile != "" && !*detach {
		var outBuf, errBuf bytes.Buffer
		stdout, stderr = &outBuf, &errBuf
		defer func() {
			var wakeChat func() error
			session := strings.TrimSpace(*maestraSession)
			if *notify && *wake && canWakeChat(protocol.Provider(strings.TrimSpace(*maestraProvider)), session) {
				wakeChat = func() error {
					task := strings.TrimSpace(*taskID)
					return chatWaker(*codexCLI, session, wakeMessage(task,
						collectCommand(strings.TrimSpace(*runKey), strings.TrimSpace(*runID), task, strings.TrimSpace(*attemptID), filepath.Dir(filepath.Dir(*resultFile)))))
				}
			}
			code = finishDetached(*resultFile, code, outBuf.Bytes(), errBuf.Bytes(), *notify, strings.TrimSpace(*taskID), wakeChat)
		}()
	}

	ws := strings.TrimSpace(*workspace)
	if ws != "" {
		if abs, err := filepath.Abs(ws); err == nil {
			ws = abs
		}
	}

	cmd := protocol.CommandEnvelope{
		Action:           protocol.ActionDelegate,
		RunKey:           strings.TrimSpace(*runKey),
		RunID:            strings.TrimSpace(*runID),
		TaskID:           strings.TrimSpace(*taskID),
		AttemptID:        strings.TrimSpace(*attemptID),
		MaestraProvider:  protocol.Provider(strings.TrimSpace(*maestraProvider)),
		MaestraSessionID: strings.TrimSpace(*maestraSession),
		WorkerProvider:   protocol.Provider(strings.TrimSpace(*workerProvider)),
		WorkerSessionID:  strings.TrimSpace(*workerSession),
		WorkerProject:    strings.TrimSpace(*workerProject),
		WorkerChat:       strings.TrimSpace(*workerChat),
		WorkerChatTitle:  strings.TrimSpace(*workerChatTitle),
		Workspace:        ws,
		Profile: protocol.Profile{
			Provider:       protocol.Provider(strings.TrimSpace(*workerProvider)),
			Role:           protocol.RoleWorker,
			RequestedModel: strings.TrimSpace(*model),
			Effort:         strings.TrimSpace(*effort),
			TimeoutSeconds: *timeoutSec,
			MaxTurns:       1,
			ReadOnly:       *readOnly,
		},
		Spec: protocol.TaskSpec{
			Target:      strings.TrimSpace(*target),
			Change:      strings.TrimSpace(*change),
			Constraints: strings.TrimSpace(*constraints),
			Ownership:   strings.TrimSpace(*ownership),
			Acceptance:  strings.TrimSpace(*acceptance),
			Prompt:      strings.TrimSpace(*prompt),
		},
		Worktree: *isolate,
	}
	for _, dep := range strings.Split(*dependsOn, ",") {
		if dep = strings.TrimSpace(dep); dep != "" && !slices.Contains(cmd.DependsOn, dep) {
			cmd.DependsOn = append(cmd.DependsOn, dep)
		}
	}

	limitSpec := strings.TrimSpace(*maxParallel)
	if limitSpec == "" {
		limitSpec = os.Getenv(queue.EnvVar)
	}
	limits, err := queue.ParseLimits(limitSpec)
	if err != nil {
		writeErrorJSON(stderr, err)
		return 2
	}

	if cmd.Worktree {
		if err := worktree.Check(ctx, cmd.Workspace); err != nil {
			writeErrorJSON(stderr, err)
			return 1
		}
	}

	if *detach {
		if cmd.RunKey == "" && cmd.RunID == "" {
			writeErrorJSON(stderr, errors.New("--detach requires --run-key or --run-id so collect can find the result"))
			return 2
		}
		if err := cmd.Validate(); err != nil {
			writeErrorJSON(stderr, err)
			return 1
		}
		st, err := store.New(*stateDir)
		if err != nil {
			writeErrorJSON(stderr, err)
			return 1
		}
		key := detachedKey(cmd.RunKey, cmd.RunID, cmd.TaskID, cmd.AttemptID)
		return spawnDetached(args, st.BaseDir(), key, collectCommand(cmd.RunKey, cmd.RunID, cmd.TaskID, cmd.AttemptID, st.BaseDir()), *wake && canWakeChat(cmd.MaestraProvider, cmd.MaestraSessionID), stdout, stderr)
	}

	eng, st, err := buildEngine(*stateDir, *agyCLI, *codexCLI, *mcpConfig, *skipMCP, customWorkers)
	if err != nil {
		writeErrorJSON(stderr, err)
		return 1
	}

	eng.SetQueue(queue.New(st.BaseDir(), limits), func(msg string) {
		// A detached run has no terminal, and its stderr is kept for the JSON error.
		if *resultFile == "" {
			fmt.Fprintln(stderr, msg)
		} else if *notify {
			_ = notifier(fmt.Sprintf("Simple Orchestrator: %s em espera", cmd.TaskID), msg)
		}
	})

	eng.SetRemoveUnchangedWorktrees(noWatch || !nativeWatch)
	summaryPathFor := func(runKey, runID, taskID, attemptID string) string {
		resPath, _ := detachedPaths(st.BaseDir(), detachedKey(runKey, runID, taskID, attemptID))
		return summaryFilePath(resPath)
	}
	eng.SetSummaryPath(summaryPathFor)

	ev, duplicate, err := eng.Delegate(ctx, cmd)
	if err != nil {
		writeErrorJSON(stderr, err)
		return 1
	}
	if *autoAck && ev.Status == protocol.StatusSucceeded {
		_ = eng.Ack(ev.RunID, ev.TaskID, ev.AttemptID)
	}

	var summaryPath string
	var truncated bool
	summaryBytes := len(ev.Summary)
	if *resultFile != "" {
		// The stored result keeps the full summary; collect shortens it.
		summaryPath = summaryFilePath(*resultFile)
	} else {
		summaryPath = summaryPathFor(cmd.RunKey, ev.RunID, ev.TaskID, ev.AttemptID)
		ev.Summary, truncated = inlineSummary(summaryPath, ev.Summary)
	}

	out := map[string]any{
		"ok":                          ev.Status == protocol.StatusSucceeded,
		"duplicate":                   duplicate,
		"inference_calls_during_wait": eng.InferenceCallsDuringWait(),
		"summary_file":                summaryPath,
		"event":                       ev,
	}
	if truncated {
		out["summary_truncated"] = true
		out["summary_bytes"] = summaryBytes
	}
	_ = writeJSON(stdout, out)
	if *resultFile == "" {
		maybePrintUpdateNotice(ctx, *stateDir, stderr)
	}
	if ev.Status != protocol.StatusSucceeded {
		return 1
	}
	return 0
}

func runStatus(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	stateDir := fs.String("state-dir", "", "Override state directory")
	runID := fs.String("run-id", "", "Run ID")
	recoverFlag := fs.Bool("recover", false, "Reconcile journal and outbox before returning status")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if strings.TrimSpace(*runID) == "" {
		writeErrorJSON(stderr, fmt.Errorf("--run-id is required"))
		return 2
	}
	st, err := store.New(*stateDir)
	if err != nil {
		writeErrorJSON(stderr, err)
		return 1
	}
	var snap *store.RunSnapshot
	if *recoverFlag {
		snap, err = st.RecoverRun(*runID)
	} else {
		snap, err = st.LoadSnapshot(*runID)
	}
	if err != nil {
		writeErrorJSON(stderr, err)
		return 1
	}
	_ = writeJSON(stdout, snap)
	return 0
}

func runAck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ack", flag.ContinueOnError)
	fs.SetOutput(stderr)
	stateDir := fs.String("state-dir", "", "Override state directory")
	runID := fs.String("run-id", "", "Run ID")
	taskID := fs.String("task-id", "", "Task ID")
	attemptID := fs.String("attempt-id", "", "Attempt ID")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if strings.TrimSpace(*runID) == "" || strings.TrimSpace(*taskID) == "" || strings.TrimSpace(*attemptID) == "" {
		writeErrorJSON(stderr, fmt.Errorf("--run-id, --task-id, and --attempt-id are required"))
		return 2
	}
	eng, st, err := buildEngine(*stateDir, "", "", "", false, nil)
	if err != nil {
		writeErrorJSON(stderr, err)
		return 1
	}
	if err := eng.Ack(*runID, *taskID, *attemptID); err != nil {
		writeErrorJSON(stderr, err)
		return 1
	}
	snap, err := st.LoadSnapshot(*runID)
	if err != nil {
		writeErrorJSON(stderr, err)
		return 1
	}
	_ = writeJSON(stdout, snap)
	return 0
}

func runFinish(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("finish", flag.ContinueOnError)
	fs.SetOutput(stderr)
	stateDir := fs.String("state-dir", "", "Override state directory")
	runID := fs.String("run-id", "", "Run ID")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if strings.TrimSpace(*runID) == "" {
		writeErrorJSON(stderr, fmt.Errorf("--run-id is required"))
		return 2
	}
	eng, _, err := buildEngine(*stateDir, "", "", "", false, nil)
	if err != nil {
		writeErrorJSON(stderr, err)
		return 1
	}
	snap, err := eng.Finish(*runID)
	if err != nil {
		writeErrorJSON(stderr, err)
		return 1
	}
	_ = writeJSON(stdout, snap)
	return 0
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func writeErrorJSON(w io.Writer, err error) {
	_ = writeJSON(w, map[string]any{
		"ok":    false,
		"error": err.Error(),
	})
}

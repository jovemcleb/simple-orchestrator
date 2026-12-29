package codex

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const queueTimeout = 30 * time.Second

// QueueMessage leaves a user message for an existing conversation. The app that
// has it open starts a turn with it a few seconds later, once the chat is idle; a
// closed conversation keeps it until it is opened. Success only means it was
// queued. Codex versions without "queue" reject the arguments and return an error.
func QueueMessage(cliPath, threadID, message string) error {
	argv, err := queueArgv(cliPath, threadID, message)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), queueTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("codex queue: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// queueArgv avoids the .cmd shim, whose shell would reinterpret the message.
func queueArgv(cliPath, threadID, message string) ([]string, error) {
	argv, err := ResolveNodeCLI(NewAdapter(cliPath).CLIPath, "@openai", "codex", "bin", "codex.js")
	if err != nil {
		return nil, err
	}
	return append(argv, "queue", "--thread", threadID, "--message", message), nil
}

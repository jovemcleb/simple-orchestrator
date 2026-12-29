package runtime

import (
	"context"
	"testing"

	"github.com/jovemcleb/simple-orchestrator/internal/protocol"
	"github.com/jovemcleb/simple-orchestrator/internal/store"
)

func TestDelegate_MarksResumedChats(t *testing.T) {
	for name, tc := range map[string]struct {
		session, chat string
		want          bool
	}{
		"new chat":   {},
		"by session": {session: "b2ffec5f-bc52-4990-8657-031faa8ba2a9", want: true},
		"by name":    {chat: "Revisão da API", want: true},
	} {
		t.Run(name, func(t *testing.T) {
			st, err := store.New(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			worker := &fakeWorker{result: WorkerResult{Status: protocol.StatusSucceeded, Summary: "ok"}}
			eng := NewEngine(st, map[protocol.Provider]WorkerRunner{protocol.ProviderAntigravity: worker})
			cmd := sampleDelegateCmd("run-resumed", "task-1", "att-1")
			cmd.WorkerSessionID, cmd.WorkerChat, cmd.WorkerProject = tc.session, tc.chat, "loja"
			ev, _, err := eng.Delegate(context.Background(), cmd)
			if err != nil || ev.Resumed != tc.want {
				t.Fatalf("resumed = %v, want %v (err %v)", ev.Resumed, tc.want, err)
			}
		})
	}
}

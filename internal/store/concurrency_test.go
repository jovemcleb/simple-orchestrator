package store

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"testing"

	"github.com/jovemcleb/simple-orchestrator/internal/protocol"
)

// Each bridge process has its own Store, so an in-process mutex does not protect
// the shared files. Separate Store values reproduce that here.
func TestStore_ConcurrentProcessesKeepEveryRunKey(t *testing.T) {
	const stores, rounds = 4, 4
	dir := t.TempDir()
	var wg sync.WaitGroup
	for i := range stores {
		s, err := New(dir)
		if err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			for r := range rounds {
				key := fmt.Sprintf("key-%d-%d", i, r)
				if _, _, err := s.CreateOrGetRun(key, "", protocol.ProviderCodex, "sess", dir); err != nil {
					t.Errorf("%s: %v", key, err)
				}
			}
		})
	}
	wg.Wait()

	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(s.keysPath())
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]string{}
	if err := json.Unmarshal(data, &keys); err != nil {
		t.Fatal(err)
	}
	runs := map[string]bool{}
	for _, id := range keys {
		runs[id] = true
	}
	if len(keys) != stores*rounds || len(runs) != stores*rounds {
		t.Fatalf("got %d keys for %d distinct runs, want %d of each", len(keys), len(runs), stores*rounds)
	}
}

package proxy

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestInstructionsCacheRoundTrip(t *testing.T) {
	cache := NewInstructionsCacheIn(t.TempDir())

	if got := cache.Load(); len(got) != 0 {
		t.Fatalf("empty cache = %v", got)
	}
	if err := cache.Set("a", "use me"); err != nil {
		t.Fatal(err)
	}
	if err := cache.Set("b", "other"); err != nil {
		t.Fatal(err)
	}
	if got := cache.Load(); got["a"] != "use me" || got["b"] != "other" {
		t.Errorf("Load = %v", got)
	}

	// Empty instructions remove the entry; the other server is untouched.
	if err := cache.Set("a", ""); err != nil {
		t.Fatal(err)
	}
	if got := cache.Load(); len(got) != 1 || got["b"] != "other" {
		t.Errorf("after delete = %v", got)
	}
}

func TestInstructionsCacheCorruptFile(t *testing.T) {
	cache := NewInstructionsCacheIn(t.TempDir())
	if err := os.WriteFile(cache.path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := cache.Load(); len(got) != 0 {
		t.Errorf("corrupt Load = %v, want empty", got)
	}
	// A corrupt file is replaced, not a permanent blocker.
	if err := cache.Set("a", "x"); err != nil {
		t.Fatal(err)
	}
	if got := cache.Load(); got["a"] != "x" {
		t.Errorf("after repair = %v", got)
	}
}

// Each writer is its own cache value on the same files, like separate gateway
// processes: none may lose another's entry.
func TestInstructionsCacheConcurrentWriters(t *testing.T) {
	dir := t.TempDir()

	const writers = 20
	var wg sync.WaitGroup
	for i := range writers {
		wg.Go(func() {
			if err := NewInstructionsCacheIn(dir).Set(fmt.Sprintf("srv%d", i), "text"); err != nil {
				t.Errorf("writer %d: %v", i, err)
			}
		})
	}
	wg.Wait()

	if got := NewInstructionsCacheIn(dir).Load(); len(got) != writers {
		t.Errorf("entries = %d, want %d: %v", len(got), writers, got)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(leftovers) != 0 {
		t.Errorf("temp files left behind: %v", leftovers)
	}
}

func TestServersShowCachedInstructionsOnlyForConfiguredServers(t *testing.T) {
	cache := NewInstructionsCacheIn(t.TempDir())
	_ = cache.Set("known", "known text")
	_ = cache.Set("removed", "stale text")

	mgr := NewManager(&Config{Servers: map[string]ServerConfig{
		"known":  {Description: "k"},
		"unseen": {Description: "u"},
	}})
	mgr.SetInstructionsCache(cache)

	got := map[string]string{}
	for _, s := range mgr.Servers() {
		got[s.Name] = s.Instructions
	}
	if len(got) != 2 || got["known"] != "known text" || got["unseen"] != "" {
		t.Errorf("Servers instructions = %v", got)
	}
}

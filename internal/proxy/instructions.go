package proxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/gofrs/flock"
)

// InstructionsCache is a JSON file shared by every running gateway: server name
// to the instructions that server sent on connect. The same server gives the same
// instructions, so one file serves all sessions, and `servers list` reads it to
// show the model what each server is for.
//
// Writers take an flock on a sidecar lock file, re-read the JSON under the lock,
// and replace the file by rename, so concurrent gateways never lose each other's
// entries and readers never see a partial file. Readers take no lock.
type InstructionsCache struct {
	path     string
	lockPath string
}

// NewInstructionsCache returns the cache in the user cache dir.
func NewInstructionsCache() (*InstructionsCache, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return nil, fmt.Errorf("resolving cache directory: %w", err)
	}

	return NewInstructionsCacheIn(filepath.Join(dir, "mcp-gateway")), nil
}

// NewInstructionsCacheIn returns a cache rooted at dir (for tests).
func NewInstructionsCacheIn(dir string) *InstructionsCache {
	return &InstructionsCache{
		path:     filepath.Join(dir, "instructions.json"),
		lockPath: filepath.Join(dir, "instructions.lock"),
	}
}

// Load returns the cached instructions by server name. A missing or corrupt
// file yields an empty map, because the cache is only a convenience.
func (cache *InstructionsCache) Load() map[string]string {
	entries, err := cache.read()
	if err != nil {
		return map[string]string{}
	}
	return entries
}

// Set records the instructions of a server. Empty instructions delete the entry,
// so a server that stops sending them stops showing them.
func (cache *InstructionsCache) Set(server, instructions string) error {
	if err := os.MkdirAll(filepath.Dir(cache.path), 0o700); err != nil {
		return fmt.Errorf("creating cache directory: %w", err)
	}

	lock := flock.New(cache.lockPath)
	if err := lock.Lock(); err != nil {
		return fmt.Errorf("locking %s: %w", cache.lockPath, err)
	}
	defer func() { _ = lock.Unlock() }()

	// Read after taking the lock: another gateway may have written since we started.
	// A corrupt file is replaced rather than blocking all future writes.
	entries, err := cache.read()
	if err != nil {
		entries = map[string]string{}
	}

	if current, ok := entries[server]; ok && current == instructions {
		return nil
	}
	if instructions == "" {
		if _, ok := entries[server]; !ok {
			return nil
		}
		delete(entries, server)
	} else {
		entries[server] = instructions
	}

	return cache.write(entries)
}

func (cache *InstructionsCache) read() (map[string]string, error) {
	raw, err := os.ReadFile(cache.path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}

	entries := map[string]string{}
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}
	return entries, nil
}

func (cache *InstructionsCache) write(entries map[string]string) error {
	raw, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(cache.path), "instructions-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // no-op after a successful rename

	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	return os.Rename(tmp.Name(), cache.path)
}

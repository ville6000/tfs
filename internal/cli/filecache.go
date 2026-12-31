package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/ville6000/tfs/internal/config"
)

// fileCache keeps what the ado package learned from the server in a JSON file, so later runs need
// not ask again: the names of users, and worklogs. Its load and update methods are wired into the
// ado types that use them.
type fileCache[T any] struct{ path string }

// cacheFile returns the path of a file in tfs's directory for caches.
func cacheFile(name string) (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "tfs", name), nil
}

// load returns what is stored. A missing, unreadable or corrupt file reads as empty: the cache is
// only a speed-up, rebuilt from the server as needed.
func (c fileCache[T]) load() T {
	var stored, empty T
	data, err := os.ReadFile(c.path)
	if err != nil || json.Unmarshal(data, &stored) != nil {
		return empty
	}
	return stored
}

// Lock timing: how long update waits for another tfs process to finish its save, and the age at
// which a lock file counts as left behind by a process that died mid-save.
const (
	lockWait  = time.Second
	lockStale = 10 * time.Second
)

// update runs fn on what is stored and writes its result while holding path+".lock". The read,
// merge and write are one step: without the lock, two tfs processes could both read the old file
// and the second rename would drop what the first one added.
func (c fileCache[T]) update(fn func(T) T) error {
	unlock, err := lockFile(c.path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	return config.WriteJSON(c.path, fn(c.load()))
}

// lockFile takes an exclusive lock by creating path with O_EXCL, which behaves the same on every
// platform tfs builds for, retrying until lockWait passes. A lock older than lockStale is removed
// and retried. Two processes that find the same stale lock at the same instant can both remove
// it; that window opens only after a crash and costs at most one lost cache update.
func lockFile(path string) (unlock func(), err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(lockWait)
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = f.Close()
			return func() { _ = os.Remove(path) }, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		if st, err := os.Stat(path); err == nil && time.Since(st.ModTime()) > lockStale && os.Remove(path) == nil {
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("%s is held by another tfs process", path)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

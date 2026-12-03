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
	"github.com/ville6000/tfs/internal/domain"
)

// userCache stores the identity names the ado client learns in a JSON file holding a
// []domain.User, so mentions resolve without a lookup on later runs. App.api wires its load and
// update methods into the client.
type userCache struct{ path string }

// load returns the stored entries. A missing, unreadable or corrupt file reads as empty: the
// cache is only a speed-up, rebuilt from the server as needed.
func (u userCache) load() []domain.User {
	data, err := os.ReadFile(u.path)
	if err != nil {
		return nil
	}
	var users []domain.User
	if json.Unmarshal(data, &users) != nil {
		return nil
	}
	return users
}

// Lock timing: how long update waits for another tfs process to finish its save, and the age at
// which a lock file counts as left behind by a process that died mid-save.
const (
	lockWait  = time.Second
	lockStale = 10 * time.Second
)

// update runs fn on the stored entries and writes its result while holding path+".lock". The
// read, merge and write are one step: without the lock, two tfs processes could both read the
// old file and the second rename would drop the names the first one added.
func (u userCache) update(fn func([]domain.User) []domain.User) error {
	unlock, err := lockFile(u.path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	return config.WriteJSON(u.path, fn(u.load()))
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

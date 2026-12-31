package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ville6000/tfs/internal/domain"
)

type userCache = fileCache[[]domain.User]

func TestUserCacheLoad(t *testing.T) {
	dir := t.TempDir()
	if got := (userCache{path: filepath.Join(dir, "missing.json")}).load(); got != nil {
		t.Errorf("missing file: %+v", got)
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := (userCache{path: bad}).load(); got != nil {
		t.Errorf("corrupt file: %+v", got)
	}

	c := userCache{path: filepath.Join(dir, "tfs", "users.json")}
	want := domain.User{GUID: "g", DisplayName: "Dana", Seen: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	if err := c.update(func([]domain.User) []domain.User { return []domain.User{want} }); err != nil {
		t.Fatal(err)
	}
	if got := c.load(); len(got) != 1 || got[0].GUID != want.GUID || got[0].DisplayName != want.DisplayName || !got[0].Seen.Equal(want.Seen) {
		t.Errorf("round trip: %+v", got)
	}
	if _, err := os.Stat(c.path + ".lock"); !os.IsNotExist(err) {
		t.Errorf("lock file left behind: %v", err)
	}
}

// Writers that each read, add one entry and write would lose entries if their read-modify-write
// cycles overlapped; the lock serializes them, so every entry survives.
func TestUserCacheUpdateSerializesWriters(t *testing.T) {
	c := userCache{path: filepath.Join(t.TempDir(), "users.json")}
	const writers = 8
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := range writers {
		wg.Go(func() {
			errs <- c.update(func(stored []domain.User) []domain.User {
				time.Sleep(5 * time.Millisecond) // widen the read-to-write window
				return append(stored, domain.User{GUID: fmt.Sprintf("g%d", i), DisplayName: "u"})
			})
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := c.load(); len(got) != writers {
		t.Errorf("lost updates: %d of %d entries stored", len(got), writers)
	}
}

func TestUserCacheTakesOverStaleLock(t *testing.T) {
	c := userCache{path: filepath.Join(t.TempDir(), "users.json")}
	if err := os.WriteFile(c.path+".lock", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(c.path+".lock", old, old); err != nil {
		t.Fatal(err)
	}
	if err := c.update(func([]domain.User) []domain.User { return []domain.User{{GUID: "g", DisplayName: "u"}} }); err != nil {
		t.Fatalf("a lock left by a crashed process should be taken over: %v", err)
	}
	if got := c.load(); len(got) != 1 {
		t.Errorf("stored: %+v", got)
	}
}

func TestUserCacheLockHeldElsewhere(t *testing.T) {
	c := userCache{path: filepath.Join(t.TempDir(), "users.json")}
	if err := os.WriteFile(c.path+".lock", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	called := false
	err := c.update(func(stored []domain.User) []domain.User { called = true; return stored })
	if err == nil || !strings.Contains(err.Error(), "held by another tfs process") || called {
		t.Errorf("a fresh lock should make update give up without writing: %v (fn called %v)", err, called)
	}
	if _, err := os.Stat(c.path); !os.IsNotExist(err) {
		t.Errorf("cache written while locked: %v", err)
	}
}

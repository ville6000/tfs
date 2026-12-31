package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func run(t *testing.T, dir string, args ...string) {
	t.Helper()
	// Signing, when turned on globally, can wait for someone to unlock the key.
	cmd := exec.Command("git", append([]string{"-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestWorktreeFlows(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	ctx := context.Background()
	tmp := t.TempDir()
	origin := filepath.Join(tmp, "origin")
	clone := filepath.Join(tmp, "clone")
	if err := os.MkdirAll(origin, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, origin, "init", "-q", "-b", "main")
	run(t, origin, "commit", "-q", "--allow-empty", "-m", "init")
	run(t, origin, "branch", "feature/pr")
	run(t, tmp, "clone", "-q", origin, clone)

	g := Git{Dir: clone}
	if b, err := g.CurrentBranch(ctx); err != nil || b != "main" {
		t.Fatalf("branch %q %v", b, err)
	}
	if err := g.Fetch(ctx, "origin", "feature/pr"); err != nil {
		t.Fatal(err)
	}
	wt, err := g.SiblingPath(ctx, "clone-pr-1")
	if err != nil {
		t.Fatal(err)
	}
	if state, err := g.AddWorktree(ctx, wt, "origin", "feature/pr"); err != nil || state != BranchNew {
		t.Fatalf("add: %v %v", state, err)
	}
	if b, _ := (Git{Dir: wt}).CurrentBranch(ctx); b != "feature/pr" {
		t.Errorf("worktree branch %q", b)
	}
	if err := g.AddWorktreeNewBranch(ctx, filepath.Join(tmp, "new"), "feature/1-x", ""); err != nil {
		t.Fatal(err)
	}
	if b, _ := (Git{Dir: filepath.Join(tmp, "new")}).CurrentBranch(ctx); b != "feature/1-x" {
		t.Errorf("new worktree branch %q", b)
	}
	if err := g.AddWorktreeNewBranch(ctx, filepath.Join(tmp, "from-pr"), "feature/2-y", "origin/feature/pr"); err != nil {
		t.Fatal(err)
	}
	if up, err := g.run(ctx, "config", "--get", "branch.feature/2-y.merge"); err == nil {
		t.Errorf("new branch should not track the base, tracks %q", up)
	}
	if _, err := g.Checkout(ctx, "origin", "feature/pr"); err == nil {
		t.Error("checkout of a branch used by a worktree should fail")
	}
	if _, err := g.RemoteURL(ctx, "nope"); err == nil {
		t.Error("expected error for missing remote")
	}
}

// A worktree for a branch that exists locally brings it up to date with the remote's when it is
// only behind, and leaves it alone when it has commits of its own.
func TestAddWorktreeExistingBranch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	ctx := context.Background()
	tmp := t.TempDir()
	origin, clone := filepath.Join(tmp, "origin"), filepath.Join(tmp, "clone")
	if err := os.MkdirAll(origin, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, origin, "init", "-q", "-b", "main")
	run(t, origin, "commit", "-q", "--allow-empty", "-m", "init")
	for _, b := range []string{"behind", "diverged", "ahead", "same", "busy"} {
		run(t, origin, "branch", b)
	}
	run(t, tmp, "clone", "-q", origin, clone)
	for _, b := range []string{"behind", "diverged", "ahead", "same", "busy"} {
		run(t, clone, "branch", "-q", "--track", b, "origin/"+b)
	}
	// The remote moves on; the local branches are now stale.
	for _, b := range []string{"behind", "diverged", "busy"} {
		run(t, origin, "switch", "-q", b)
		if err := os.WriteFile(filepath.Join(origin, b+".txt"), []byte("remote\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		run(t, origin, "add", ".")
		run(t, origin, "commit", "-q", "-m", "remote "+b)
	}
	run(t, origin, "switch", "-q", "main")
	for _, b := range []string{"diverged", "ahead"} {
		run(t, clone, "switch", "-q", b)
		run(t, clone, "commit", "-q", "--allow-empty", "-m", "local "+b)
	}
	run(t, clone, "switch", "-q", "busy")

	g := Git{Dir: clone}
	head := func(dir string) string {
		s, _ := (Git{Dir: dir}).run(ctx, "log", "-1", "--format=%s")
		return s
	}
	for b, want := range map[string]struct {
		state BranchUpdate
		head  string
	}{
		"behind":   {BranchFastForwarded, "remote behind"},
		"diverged": {BranchDiverged, "local diverged"},
		"ahead":    {BranchCurrent, "local ahead"},
		"same":     {BranchCurrent, "init"},
	} {
		if err := g.Fetch(ctx, "origin", b); err != nil {
			t.Fatal(err)
		}
		wt := filepath.Join(tmp, "wt-"+b)
		state, err := g.AddWorktree(ctx, wt, "origin", b)
		if err != nil || state != want.state {
			t.Errorf("%s: %v %v, want %v", b, state, err, want.state)
		}
		if h := head(wt); h != want.head {
			t.Errorf("%s: worktree at %q, want %q", b, h, want.head)
		}
		if st, _ := (Git{Dir: wt}).run(ctx, "status", "--porcelain"); st != "" {
			t.Errorf("%s: worktree not clean:\n%s", b, st)
		}
	}

	// A branch checked out elsewhere is not moved: the worktree fails before that.
	if err := g.Fetch(ctx, "origin", "busy"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.AddWorktree(ctx, filepath.Join(tmp, "wt-busy"), "origin", "busy"); err == nil {
		t.Error("a worktree for the checked-out branch should fail")
	}
	if h := head(clone); h != "init" {
		t.Errorf("checked-out branch moved to %q", h)
	}
}

// Checking out a branch that exists locally brings it up to date with the remote's when it is
// only behind, as git pull --ff-only would.
func TestCheckoutExistingBranch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	ctx := context.Background()
	tmp := t.TempDir()
	origin, clone := filepath.Join(tmp, "origin"), filepath.Join(tmp, "clone")
	if err := os.MkdirAll(origin, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(dir, name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run(t, origin, "init", "-q", "-b", "main")
	write(origin, "f.txt", "base\n")
	run(t, origin, "add", ".")
	run(t, origin, "commit", "-q", "-m", "init")
	branches := []string{"behind", "current", "diverged", "dirty"}
	for _, b := range branches {
		run(t, origin, "branch", b)
	}
	run(t, tmp, "clone", "-q", origin, clone)
	for _, b := range branches {
		run(t, clone, "branch", "-q", "--track", b, "origin/"+b)
	}
	// The remote moves on; the local branches are now stale.
	for _, b := range branches {
		run(t, origin, "switch", "-q", b)
		write(origin, "f.txt", "remote "+b+"\n")
		run(t, origin, "commit", "-q", "-am", "remote "+b)
	}
	run(t, origin, "switch", "-q", "main")
	run(t, clone, "switch", "-q", "diverged")
	run(t, clone, "commit", "-q", "--allow-empty", "-m", "local diverged")

	g := Git{Dir: clone}
	head := func() string {
		s, _ := g.run(ctx, "log", "-1", "--format=%s")
		return s
	}
	for _, b := range branches {
		if err := g.Fetch(ctx, "origin", b); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		branch, on string // on: the branch checked out before
		want       BranchUpdate
		head       string
	}{
		{"behind", "main", BranchFastForwarded, "remote behind"},
		{"current", "current", BranchFastForwarded, "remote current"}, // re-running checkout to update
		{"diverged", "main", BranchDiverged, "local diverged"},
	} {
		run(t, clone, "switch", "-q", c.on)
		u, err := g.Checkout(ctx, "origin", c.branch)
		if err != nil || u != c.want {
			t.Errorf("%s: %v %v, want %v", c.branch, u, err, c.want)
		}
		if h := head(); h != c.head {
			t.Errorf("%s: at %q, want %q", c.branch, h, c.head)
		}
		if st, _ := g.run(ctx, "status", "--porcelain"); st != "" {
			t.Errorf("%s: not clean:\n%s", c.branch, st)
		}
	}

	// Local changes the fast-forward would overwrite stop it, after the switch.
	run(t, clone, "switch", "-q", "dirty")
	write(clone, "f.txt", "mine\n")
	if _, err := g.Checkout(ctx, "origin", "dirty"); err == nil || !strings.Contains(err.Error(), "checked out dirty but could not fast-forward it to origin/dirty") {
		t.Errorf("dirty: %v", err)
	}
	if h := head(); h != "init" {
		t.Errorf("dirty: moved to %q", h)
	}
	if b, _ := os.ReadFile(filepath.Join(clone, "f.txt")); string(b) != "mine\n" {
		t.Errorf("dirty: local change lost: %q", b)
	}
}

func TestBranchFromDefault(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	ctx := context.Background()
	tmp := t.TempDir()
	origin, clone := filepath.Join(tmp, "origin"), filepath.Join(tmp, "clone")
	if err := os.MkdirAll(origin, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, origin, "init", "-q", "-b", "trunk")
	run(t, origin, "commit", "-q", "--allow-empty", "-m", "init")
	run(t, tmp, "clone", "-q", origin, clone)
	run(t, clone, "switch", "-q", "-c", "elsewhere")

	g := Git{Dir: clone}
	def, err := g.DefaultBranch(ctx, "origin")
	if err != nil || def != "trunk" {
		t.Fatalf("default %q %v", def, err)
	}
	created, err := g.SwitchNewBranch(ctx, "feature/1-x", "origin/trunk")
	if err != nil || !created {
		t.Fatalf("create: %v %v", created, err)
	}
	if b, _ := g.CurrentBranch(ctx); b != "feature/1-x" {
		t.Errorf("on %q", b)
	}
	if up, err := g.run(ctx, "config", "--get", "branch.feature/1-x.merge"); err == nil {
		t.Errorf("new branch should not track the base, tracks %q", up)
	}
	run(t, clone, "switch", "-q", "elsewhere")
	created, err = g.SwitchNewBranch(ctx, "feature/1-x", "origin/trunk")
	if err != nil || created {
		t.Fatalf("existing branch should just be switched to: %v %v", created, err)
	}
	if b, _ := g.CurrentBranch(ctx); b != "feature/1-x" {
		t.Errorf("on %q", b)
	}

	// Without origin/HEAD, fall back to a well-known branch name that exists on the remote.
	run(t, clone, "remote", "set-head", "origin", "--delete")
	if _, err := g.DefaultBranch(ctx, "origin"); err == nil {
		t.Error("trunk is not a well-known name; expected an error asking for --base")
	}
}

func TestPush(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	ctx := context.Background()
	tmp := t.TempDir()
	origin, clone, other := filepath.Join(tmp, "origin"), filepath.Join(tmp, "clone"), filepath.Join(tmp, "other")
	if err := os.MkdirAll(origin, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, origin, "init", "-q", "--bare", "-b", "main")
	run(t, tmp, "clone", "-q", origin, clone)
	run(t, clone, "commit", "-q", "--allow-empty", "-m", "init")
	run(t, clone, "push", "-q", "origin", "main")
	run(t, clone, "switch", "-q", "-c", "feature/a")
	run(t, clone, "config", "log.showSignature", "true")
	run(t, clone, "commit", "-q", "--allow-empty", "-m", "Add a thing")

	g := Git{Dir: clone, NoPrompt: true}
	run(t, clone, "commit", "-q", "--allow-empty", "-m", "Then another")
	if s, err := g.CommitSubjects(ctx, "origin/main"); err != nil || strings.Join(s, "|") != "Add a thing|Then another" {
		t.Fatalf("subjects %q %v", s, err)
	}
	if s, err := g.CommitSubjects(ctx, "HEAD"); err != nil || s != nil {
		t.Fatalf("no commits: %q %v", s, err)
	}

	push := func(want PushResult) {
		t.Helper()
		if got, err := g.Push(ctx, "origin", "feature/a"); err != nil || got != want {
			t.Fatalf("push = %v, %v; want %v", got, err, want)
		}
	}
	push(PushCreated)
	if up, err := g.run(ctx, "rev-parse", "--abbrev-ref", "@{upstream}"); err != nil || up != "origin/feature/a" {
		t.Errorf("upstream %q %v", up, err)
	}
	push(PushUpToDate)
	run(t, clone, "commit", "-q", "--allow-empty", "-m", "More")
	push(PushUpdated)

	// Someone else pushes to the branch: the remote is ahead, then the branches have diverged.
	run(t, tmp, "clone", "-q", "-b", "feature/a", origin, other)
	run(t, other, "commit", "-q", "--allow-empty", "-m", "Theirs")
	run(t, other, "push", "-q", "origin", "feature/a")
	push(PushRejected)
	run(t, clone, "commit", "-q", "--allow-empty", "-m", "Mine")
	push(PushRejected)
	run(t, clone, "fetch", "-q", "origin")
	push(PushRejected) // non-fast-forward rather than fetch first, now the clone knows the commit

	// A refusal by the server is an error, not a rejection to skip past.
	hook := filepath.Join(origin, "hooks", "pre-receive")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho no pushes today >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, clone, "switch", "-q", "-c", "feature/b")
	if _, err := g.Push(ctx, "origin", "feature/b"); err == nil || !strings.Contains(err.Error(), "no pushes today") {
		t.Errorf("hook refusal: %v", err)
	}
}

// The remote comes from config, which a repository's own config file can set. A remote that
// looks like an option must be refused, not run as one.
func TestRemoteIsNotAnOption(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	ctx := context.Background()
	tmp := t.TempDir()
	origin, clone := filepath.Join(tmp, "origin"), filepath.Join(tmp, "clone")
	if err := os.MkdirAll(origin, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, origin, "init", "-q", "-b", "main")
	run(t, origin, "commit", "-q", "--allow-empty", "-m", "init")
	run(t, tmp, "clone", "-q", origin, clone)

	marker := filepath.Join(tmp, "ran")
	remote := "--upload-pack=touch " + filepath.ToSlash(marker) + ";"
	g := Git{Dir: clone, NoPrompt: true}
	if err := g.Fetch(ctx, remote, "main"); err == nil {
		t.Error("fetch: expected an error")
	}
	if _, err := g.Push(ctx, remote, "main"); err == nil {
		t.Error("push: expected an error")
	}
	if _, err := g.RemoteURL(ctx, remote); err == nil {
		t.Error("remote get-url: expected an error")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a remote starting with - ran a command")
	}
}

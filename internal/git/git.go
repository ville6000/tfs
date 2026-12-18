// Package git wraps the git commands the CLI needs.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Git runs git in Dir (the current directory when empty).
type Git struct {
	Dir string
	// NoPrompt keeps git and ssh from asking for a password or passphrase on the terminal, for
	// running under a full-screen UI that owns it. Commands that need one fail instead.
	NoPrompt bool
}

// Error is a failed git invocation.
type Error struct {
	Args     []string
	ExitCode int
	Stderr   string
}

func (e *Error) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if msg == "" {
		msg = fmt.Sprintf("exit code %d", e.ExitCode)
	}
	return fmt.Sprintf("git %s: %s", strings.Join(e.Args, " "), msg)
}

// run runs git and returns its trimmed stdout, which is also returned when git fails.
func (g Git) run(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = g.Dir
	if g.NoPrompt {
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		detachFromTerminal(cmd)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	out := strings.TrimSpace(stdout.String())
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			return out, fmt.Errorf("could not run git: %w", err)
		}
		return out, &Error{Args: args, ExitCode: ee.ExitCode(), Stderr: stderr.String()}
	}
	return out, nil
}

// Root returns the top-level directory of the repository.
func (g Git) Root(ctx context.Context) (string, error) {
	return g.run(ctx, "rev-parse", "--show-toplevel")
}

// Editor returns the editor command git uses for commit messages (GIT_EDITOR, core.editor,
// VISUAL, EDITOR, then git's default), a shell command such as "code --wait".
func (g Git) Editor(ctx context.Context) (string, error) {
	return g.run(ctx, "var", "GIT_EDITOR")
}

// CurrentBranch returns the checked-out branch name ("HEAD" when detached).
func (g Git) CurrentBranch(ctx context.Context) (string, error) {
	return g.run(ctx, "rev-parse", "--abbrev-ref", "HEAD")
}

// RemoteURL returns the URL of a remote.
func (g Git) RemoteURL(ctx context.Context, remote string) (string, error) {
	return g.run(ctx, "remote", "get-url", "--", remote)
}

// CommitSubjects returns the subjects of the non-merge commits in HEAD but not in base,
// oldest first.
func (g Git) CommitSubjects(ctx context.Context, base string) ([]string, error) {
	// --no-show-signature: log.showSignature would mix gpg output into the subjects.
	out, err := g.run(ctx, "log", "--reverse", "--no-merges", "--no-show-signature", "--format=%s", base+"..HEAD")
	if err != nil || out == "" {
		return nil, err
	}
	return strings.Split(out, "\n"), nil
}

// PushResult is what a push did to the remote branch.
type PushResult int

// Push results.
const (
	PushUpToDate PushResult = iota // the remote branch already had the commit
	PushCreated                    // the remote branch was created
	PushUpdated                    // the remote branch was fast-forwarded
	PushRejected                   // the remote branch has commits the local one lacks; nothing was pushed
)

// Push pushes branch to the same-named branch on remote, never forced. A branch new on the
// remote gets it as its upstream. When the remote branch has commits the local branch lacks the
// push is refused, which is reported as PushRejected rather than an error.
func (g Git) Push(ctx context.Context, remote, branch string) (PushResult, error) {
	ref := "refs/heads/" + branch
	out, err := g.run(ctx, "push", "--porcelain", "--", remote, ref+":"+ref)
	// --porcelain prints "<flag>\t<from>:<to>\t<summary>" for each ref.
	for _, line := range strings.Split(out, "\n") {
		flag, rest, ok := strings.Cut(line, "\t")
		if !ok || !strings.HasPrefix(rest, ref+":"+ref+"\t") {
			continue
		}
		switch strings.TrimSpace(flag) {
		case "=":
			return PushUpToDate, nil
		case "*":
			return PushCreated, g.setUpstream(ctx, remote, branch)
		case "": // fast-forward
			return PushUpdated, nil
		case "!":
			if strings.Contains(rest, "(fetch first)") || strings.Contains(rest, "(non-fast-forward)") {
				return PushRejected, nil
			}
		}
	}
	if err == nil {
		err = fmt.Errorf("git push did not report on %s: %s", ref, out)
	}
	return PushUpToDate, err
}

// setUpstream makes remote's branch the upstream of the local branch, as push --set-upstream
// does, without needing a remote-tracking ref.
func (g Git) setUpstream(ctx context.Context, remote, branch string) error {
	if _, err := g.run(ctx, "config", "branch."+branch+".remote", remote); err != nil {
		return err
	}
	_, err := g.run(ctx, "config", "branch."+branch+".merge", "refs/heads/"+branch)
	return err
}

// Fetch fetches a branch from a remote, updating the remote-tracking ref.
func (g Git) Fetch(ctx context.Context, remote, branch string) error {
	// "--": the remote comes from config, which a repository can set; "--upload-pack=<cmd>" as
	// a remote must not become an option that runs <cmd>.
	_, err := g.run(ctx, "fetch", "--", remote, fmt.Sprintf("+refs/heads/%s:refs/remotes/%s/%s", branch, remote, branch))
	return err
}

// LocalBranchExists reports whether refs/heads/<branch> exists.
func (g Git) LocalBranchExists(ctx context.Context, branch string) bool {
	_, err := g.run(ctx, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

// BranchUpdate is what Checkout or AddWorktree did with the branch it checked out.
type BranchUpdate int

// Branch update outcomes.
const (
	BranchNew           BranchUpdate = iota // created from the remote branch
	BranchCurrent                           // the local branch already had the remote's commits
	BranchFastForwarded                     // the local branch was behind and now matches the remote
	BranchDiverged                          // the local branch and the remote both have commits the other lacks; left as it was
)

// Checkout switches to branch, creating a tracking branch from remote when it does not exist
// locally. An existing local branch that is behind the remote's, fetched beforehand, is
// fast-forwarded; local changes git would have to overwrite to do so make it fail after the
// switch.
func (g Git) Checkout(ctx context.Context, remote, branch string) (BranchUpdate, error) {
	if !g.LocalBranchExists(ctx, branch) {
		_, err := g.run(ctx, "checkout", "-b", branch, "--track", remote+"/"+branch)
		return BranchNew, err
	}
	update, err := g.pendingUpdate(ctx, remote, branch)
	if err != nil {
		return BranchCurrent, err
	}
	if _, err := g.run(ctx, "checkout", branch); err != nil {
		return BranchCurrent, err
	}
	if update != BranchFastForwarded {
		return update, nil
	}
	return g.fastForward(ctx, remote, branch)
}

// AddWorktree adds a worktree at path for an existing remote branch, fetched beforehand. When
// the branch exists locally and is behind the remote's, it is fast-forwarded in the new worktree.
func (g Git) AddWorktree(ctx context.Context, path, remote, branch string) (BranchUpdate, error) {
	if !g.LocalBranchExists(ctx, branch) {
		_, err := g.run(ctx, "worktree", "add", "--track", "-b", branch, path, remote+"/"+branch)
		return BranchNew, err
	}
	update, err := g.pendingUpdate(ctx, remote, branch)
	if err != nil {
		return BranchCurrent, err
	}
	if err := g.AddWorktreeLocalBranch(ctx, path, branch); err != nil {
		return BranchCurrent, err
	}
	if update != BranchFastForwarded {
		return update, nil
	}
	// The branch is now checked out in the new worktree, and only there (or adding the worktree
	// would have failed).
	return Git{Dir: path, NoPrompt: g.NoPrompt}.fastForward(ctx, remote, branch)
}

// pendingUpdate tells how the local branch compares with remote's: BranchCurrent when it has all
// the remote's commits, BranchFastForwarded when it is only behind, so fast-forwarding it is
// safe, and BranchDiverged otherwise.
func (g Git) pendingUpdate(ctx context.Context, remote, branch string) (BranchUpdate, error) {
	local, upstream := "refs/heads/"+branch, "refs/remotes/"+remote+"/"+branch
	if hasRemote, err := g.isAncestor(ctx, upstream, local); err != nil || hasRemote {
		return BranchCurrent, err
	}
	behind, err := g.isAncestor(ctx, local, upstream)
	if err != nil || !behind {
		return BranchDiverged, err
	}
	return BranchFastForwarded, nil
}

// fastForward moves the branch checked out in g.Dir, and its files, to remote's branch.
func (g Git) fastForward(ctx context.Context, remote, branch string) (BranchUpdate, error) {
	if _, err := g.run(ctx, "merge", "--ff-only", "--quiet", "refs/remotes/"+remote+"/"+branch); err != nil {
		return BranchCurrent, fmt.Errorf("checked out %s but could not fast-forward it to %s/%s: %w", branch, remote, branch, err)
	}
	return BranchFastForwarded, nil
}

// isAncestor reports whether commit a is an ancestor of commit b, or the same commit.
func (g Git) isAncestor(ctx context.Context, a, b string) (bool, error) {
	_, err := g.run(ctx, "merge-base", "--is-ancestor", a, b)
	var e *Error
	if errors.As(err, &e) && e.ExitCode == 1 {
		return false, nil
	}
	return err == nil, err
}

// AddWorktreeLocalBranch adds a worktree at path for an existing local branch, left as it is.
func (g Git) AddWorktreeLocalBranch(ctx context.Context, path, branch string) error {
	_, err := g.run(ctx, "worktree", "add", path, branch)
	return err
}

// AddWorktreeNewBranch adds a worktree at path with a new branch from base, or from HEAD when
// base is empty.
func (g Git) AddWorktreeNewBranch(ctx context.Context, path, branch, base string) error {
	// --no-track: the new branch must not track the base (e.g. origin/main) for pushes.
	args := []string{"worktree", "add", "--no-track", "-b", branch, path}
	if base != "" {
		args = append(args, base)
	}
	_, err := g.run(ctx, args...)
	return err
}

// DefaultBranch returns the remote's default branch name (e.g. "main"), from the remote's HEAD
// when the clone knows it, otherwise the first of main/master/develop that exists on the remote.
func (g Git) DefaultBranch(ctx context.Context, remote string) (string, error) {
	if ref, err := g.run(ctx, "symbolic-ref", "--quiet", "--short", "refs/remotes/"+remote+"/HEAD"); err == nil && ref != "" {
		return strings.TrimPrefix(ref, remote+"/"), nil
	}
	for _, b := range []string{"main", "master", "develop"} {
		if _, err := g.run(ctx, "show-ref", "--verify", "--quiet", "refs/remotes/"+remote+"/"+b); err == nil {
			return b, nil
		}
	}
	return "", fmt.Errorf("cannot tell the default branch of %s; run `git remote set-head %s --auto` or pass --base", remote, remote)
}

// SwitchNewBranch creates branch from base and switches to it. When branch already exists it
// only switches to it, and created is false.
func (g Git) SwitchNewBranch(ctx context.Context, branch, base string) (created bool, err error) {
	if g.LocalBranchExists(ctx, branch) {
		_, err := g.run(ctx, "switch", branch)
		return false, err
	}
	// --no-track: the new branch must not track the base (e.g. origin/main) for pushes.
	_, err = g.run(ctx, "switch", "--no-track", "-c", branch, base)
	return err == nil, err
}

// SiblingPath returns <parent of repo root>/<name>, the default location for new worktrees.
func (g Git) SiblingPath(ctx context.Context, name string) (string, error) {
	root, err := g.Root(ctx)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(root), name), nil
}

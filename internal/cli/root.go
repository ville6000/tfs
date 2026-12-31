// Package cli defines the tfs command tree.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/ville6000/tfs/internal/ado"
	"github.com/ville6000/tfs/internal/browser"
	"github.com/ville6000/tfs/internal/config"
	"github.com/ville6000/tfs/internal/domain"
	"github.com/ville6000/tfs/internal/git"
	"github.com/ville6000/tfs/internal/tui"
)

// App carries state shared by all commands.
type App struct {
	in      io.Reader
	out     io.Writer
	errOut  io.Writer
	noTUI   bool
	jsonOut bool
	project string

	cfg    *config.Config
	client *ado.Client

	// These show the config wizard's forms; tests replace them.
	askWizardScope     func(project *bool, projectPath, globalPath string) error
	runWizard          func(*tui.WizardValues, tui.WizardOptions) error
	runWorklogDefaults func(*tui.WorklogDefaultValues, []domain.WorklogType) error
	// storeSecret stores the 7pace login; nil uses the Keychain. Tests replace it.
	storeSecret func(account, secret string) error
}

// Execute runs the CLI and returns the process exit code.
func Execute(version string) int {
	app := &App{in: os.Stdin, out: os.Stdout, errOut: os.Stderr}
	root := app.rootCmd(version)
	if err := root.Execute(); err != nil {
		if errors.Is(err, tui.ErrAborted) {
			return 130
		}
		fmt.Fprintln(app.errOut, "error:", err)
		return 1
	}
	return 0
}

func (a *App) rootCmd(version string) *cobra.Command {
	root := &cobra.Command{
		Use:   "tfs",
		Short: "A terminal client for Azure DevOps Server work items, boards and pull requests",
		Long: `tfs is a terminal client for on-premises Azure DevOps Server (formerly TFS).

On its own in a terminal, tfs opens the home screen: pull requests waiting for your review
(including those assigned to your groups), release approvals, and your own pull requests,
builds and work items.

Browse, create and update work items, view the backlog hierarchy, list and check out pull
requests, and create git worktrees straight from a work item. Lists, trees and detail views
are interactive when run in a terminal; pass --no-tui or --json for scripting.

Authentication uses a personal access token, stored in the macOS Keychain with
'tfs auth login' or read from the TFS_PAT environment variable.
Run 'tfs config wizard' to get started.`,
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
		// On its own, tfs opens the home screen once a server is configured: in a terminal, or
		// as static output when --no-tui or --json asks for it. Otherwise it shows this help.
		RunE: func(cmd *cobra.Command, _ []string) error {
			if (a.interactive() || a.noTUI || a.jsonOut) && a.configured() {
				return a.home(cmd.Context())
			}
			return cmd.Help()
		},
	}
	root.SetOut(a.out)
	root.PersistentFlags().BoolVar(&a.noTUI, "no-tui", false, "print static output instead of the interactive view")
	root.PersistentFlags().BoolVar(&a.jsonOut, "json", false, "print JSON (implies --no-tui)")
	root.PersistentFlags().StringVarP(&a.project, "project", "p", "", "team project (default: defaultProject config, then the git remote)")
	root.AddCommand(a.homeCmd(), a.activityCmd(), a.worklogCmd(), a.workItemCmd(), a.pullRequestCmd(), a.buildCmd(), a.releaseCmd(), a.boardCmd(), a.configCmd(), a.authCmd())
	return root
}

func (a *App) config() (*config.Config, error) {
	cfg, err := a.loadConfig()
	if err != nil {
		return nil, err
	}
	if len(cfg.Warnings) > 0 { // interactive views call this in the background, so write only once
		for _, w := range cfg.Warnings {
			fmt.Fprintln(a.errOut, "warning:", w)
		}
		cfg.Warnings = nil
	}
	return cfg, nil
}

// loadConfig is config without printing the warnings, for use before a command runs.
func (a *App) loadConfig() (*config.Config, error) {
	if a.cfg == nil {
		cfg, err := config.Load()
		if err != nil {
			return nil, err
		}
		a.cfg = cfg
	}
	return a.cfg, nil
}

// require returns an error that says how to turn the feature on when it is off. Everything is
// off while the configuration cannot be read.
func (a *App) require(f config.Feature) error {
	cfg, err := a.loadConfig()
	if err != nil {
		return err
	}
	return cfg.Require(f)
}

// enabled reports whether the feature is on, and so may be shown.
func (a *App) enabled(f config.Feature) bool { return f == "" || a.require(f) == nil }

func (a *App) api() (*ado.Client, error) {
	if a.client != nil {
		return a.client, nil
	}
	cfg, err := a.config()
	if err != nil {
		return nil, err
	}
	conn, err := cfg.Connection()
	if err != nil {
		return nil, err
	}
	// TFS_PAT isn't bound to a server like a stored token, so say when TFS_COLLECTION_URL sends it
	// somewhere other than the global collectionUrl. Connection refuses a project config that does.
	if os.Getenv(config.EnvPAT) != "" {
		if global, err := config.Origin(cfg.Global.CollectionURL); err == nil && global != conn.Origin {
			fmt.Fprintf(a.errOut, "warning: sending %s to %s, not the global collectionUrl's server %s\n", config.EnvPAT, conn.Origin, global)
		}
	}
	a.client = ado.New(conn.CollectionURL, conn.APIVersion, conn.PAT)
	a.client.UserIdentity = cfg.String("userIdentity")
	if path, err := cacheFile("users.json"); err == nil {
		cache := fileCache[[]domain.User]{path}
		a.client.LoadUsers, a.client.UpdateUsers = cache.load, cache.update
	}
	return a.client, nil
}

// resolveProject returns --project, the configured default, or the project of the git remote.
func (a *App) resolveProject(ctx context.Context) (string, error) {
	if p := strings.TrimSpace(a.project); p != "" {
		return p, nil
	}
	cfg, err := a.config()
	if err != nil {
		return "", err
	}
	if p := cfg.String("defaultProject"); p != "" {
		return p, nil
	}
	if remote, err := (git.Git{}).RemoteURL(ctx, cfg.String("remote")); err == nil {
		if ref, err := domain.ParseRemote(remote); err == nil {
			return ref.Project, nil
		}
	}
	return "", errors.New("no project: pass --project, or set one with `tfs config set defaultProject <name>`")
}

func (a *App) interactive() bool {
	return !a.noTUI && !a.jsonOut && term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd())
}

// stdin is where commands read piped input, such as a '-' argument or a token.
func (a *App) stdin() io.Reader {
	if a.in == nil {
		return os.Stdin
	}
	return a.in
}

// readStdin reads the text for what (such as "description") from stdin, without its final line
// breaks. Empty input is an error, so an empty or closed stdin never clears a field or posts an
// empty comment by accident. On a terminal it first says how to end the input.
func (a *App) readStdin(what string) (string, error) {
	in := a.stdin()
	if f, ok := in.(*os.File); ok && term.IsTerminal(f.Fd()) {
		eof := "Ctrl-D"
		if runtime.GOOS == "windows" {
			eof = "Ctrl-Z and Enter"
		}
		fmt.Fprintf(a.errOut, "Type the %s, then press %s on an empty line:\n", what, eof)
	}
	b, err := io.ReadAll(in)
	if err != nil {
		return "", fmt.Errorf("could not read the %s from stdin: %w", what, err)
	}
	text := strings.TrimRight(string(b), "\r\n")
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("no %s on stdin", what)
	}
	return text, nil
}

func (a *App) width() int {
	if f, ok := a.out.(*os.File); ok && term.IsTerminal(f.Fd()) {
		if w, _, err := term.GetSize(f.Fd()); err == nil {
			return w
		}
	}
	return 0
}

func (a *App) styled() bool {
	f, ok := a.out.(*os.File)
	return ok && term.IsTerminal(f.Fd()) && os.Getenv("NO_COLOR") == ""
}

func (a *App) actions() *tui.Actions {
	// git runs without prompts: a password or passphrase prompt would fight the TUI for the
	// terminal, so git fails with an error instead.
	g := git.Git{NoPrompt: true}
	return &tui.Actions{
		Client: a.client,
		Open:   browser.Open,
		Worktree: func(ctx context.Context, w domain.WorkItem) (string, error) {
			return a.workItemWorktree(ctx, g, w, "", "")
		},
		Branch: func(ctx context.Context, w domain.WorkItem) (string, error) {
			return a.workItemBranch(ctx, g, w, "")
		},
		CheckoutPR: func(ctx context.Context, pr domain.PullRequest, worktree bool) (string, error) {
			return a.checkoutPullRequest(ctx, g, pr, worktree, "")
		},
		Team:      a.team,
		PreparePR: a.preparePullRequestForTUI,
		Worklogs:  a.worklogs(),
	}
}

// team returns the configured team, or the project's default team.
func (a *App) team(ctx context.Context, project string) (string, error) {
	cfg, err := a.config()
	if err != nil {
		return "", err
	}
	if t := cfg.String("team"); t != "" {
		return t, nil
	}
	return a.client.DefaultTeam(ctx, project)
}

func (a *App) printf(format string, args ...any) { fmt.Fprintf(a.out, format, args...) }

// parseID parses "123" or "#123" / "!123".
func parseID(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimLeft(strings.TrimSpace(s), "#!"))
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("invalid id %q: must be a positive number", s)
	}
	return n, nil
}

func (a *App) openURL(url string) error {
	a.printf("Opening %s\n", url)
	return browser.Open(url)
}

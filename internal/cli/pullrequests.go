package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ville6000/tfs/internal/ado"
	"github.com/ville6000/tfs/internal/domain"
	"github.com/ville6000/tfs/internal/git"
	"github.com/ville6000/tfs/internal/output"
	"github.com/ville6000/tfs/internal/tui"
	"github.com/ville6000/tfs/internal/ui"
)

func (a *App) pullRequestCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "pr",
		Aliases: []string{"pullrequest", "pullrequests"},
		Short:   "Pull requests: list, show, open, checkout, create, approve, autocomplete",
	}
	cmd.AddCommand(a.prListCmd(), a.prShowCmd(), a.prOpenCmd(), a.prCheckoutCmd(), a.prCreateCmd(),
		a.prApproveCmd(), a.prAutoCompleteCmd())
	return cmd
}

func (a *App) prListCmd() *cobra.Command {
	q := domain.PullRequestQuery{Status: "Active", Top: domain.DefaultPullRequestTop}
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List pull requests (interactive in a terminal)",
		Example: `  tfs pr list
  tfs pr list --status all --creator alice
  tfs pr list --repo my-repo -n 100`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			client, err := a.api()
			if err != nil {
				return err
			}
			if q.Project, err = a.resolveProject(ctx); err != nil {
				return err
			}
			if err := q.Validate(); err != nil {
				return err
			}
			load := func(ctx context.Context) ([]domain.PullRequest, string, error) {
				return client.ListPullRequests(ctx, q)
			}
			if a.interactive() {
				return tui.Run(tui.NewPullRequestList(q.Project+" pull requests", a.actions(), load))
			}
			prs, note, err := load(ctx)
			if err != nil {
				return err
			}
			if a.jsonOut {
				err = output.JSON(a.out, prs)
			} else {
				output.PullRequests(a.out, prs, a.width())
			}
			if note != "" {
				fmt.Fprintln(a.errOut, "note: "+note)
			}
			return err
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&q.Status, "status", q.Status, "Active, Abandoned, Completed or All")
	fl.StringVar(&q.Creator, "creator", "", "only PRs whose author name contains this text")
	fl.StringVar(&q.Repository, "repo", "", "only PRs in this repository (name or id)")
	fl.IntVarP(&q.Top, "top", "n", q.Top, fmt.Sprintf("maximum PRs to fetch (1-%d)", domain.MaxPullRequestTop))
	return cmd
}

func (a *App) pickPullRequest(ctx context.Context, args []string, title string) (domain.PullRequest, error) {
	client, err := a.api()
	if err != nil {
		return domain.PullRequest{}, err
	}
	var id int
	if len(args) == 1 {
		if id, err = parseID(args[0]); err != nil {
			return domain.PullRequest{}, err
		}
	} else {
		if !a.interactive() {
			return domain.PullRequest{}, fmt.Errorf("a pull request id is required")
		}
		project, err := a.resolveProject(ctx)
		if err != nil {
			return domain.PullRequest{}, err
		}
		q := domain.PullRequestQuery{Project: project, Status: "Active", Top: domain.MaxPullRequestTop}
		var picked int
		if id, err = tui.Pick(tui.NewPullRequestPicker(title, a.actions(), func(ctx context.Context) ([]domain.PullRequest, string, error) {
			return client.ListPullRequests(ctx, q)
		}, &picked), &picked); err != nil {
			return domain.PullRequest{}, err
		}
	}
	return client.GetPullRequest(ctx, id)
}

func (a *App) prShowCmd() *cobra.Command {
	var comments bool
	cmd := &cobra.Command{
		Use:   "show [id]",
		Short: "Show a pull request (picker when id is omitted)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			pr, err := a.pickPullRequest(cmd.Context(), args, "select a pull request")
			if err != nil {
				return err
			}
			if a.interactive() {
				// The detail screen loads the comment threads and mentioned users itself.
				return tui.Run(tui.NewPullRequestDetail(a.actions(), pr))
			}
			client, err := a.api()
			if err != nil {
				return err
			}
			if comments {
				if pr.Threads, err = client.PullRequestThreads(cmd.Context(), pr.Project, pr.Repository, pr.ID); err != nil {
					return err
				}
			}
			if err := client.ResolveMentions(cmd.Context(), &pr); err != nil {
				fmt.Fprintln(a.errOut, "warning:", err)
			}
			if a.jsonOut {
				return output.JSON(a.out, pr)
			}
			width := a.width()
			if width == 0 {
				width = 100
			}
			ui.Println(a.out, ui.RenderPullRequest(pr, width, a.styled(), false))
			return nil
		},
	}
	cmd.Flags().BoolVar(&comments, "comments", false, "include comment threads (the interactive view always shows them)")
	return cmd
}

func (a *App) prOpenCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "open [id]",
		Short: "Open a pull request in the browser (picker when id is omitted)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			pr, err := a.pickPullRequest(cmd.Context(), args, "open a pull request")
			if err != nil {
				return err
			}
			return a.openURL(pr.URL)
		},
	}
}

func (a *App) prCheckoutCmd() *cobra.Command {
	var worktree bool
	var path string
	cmd := &cobra.Command{
		Use:   "checkout [id]",
		Short: "Fetch and check out a pull request's source branch",
		Long: `Fetch a pull request's source branch and check it out, or put it in a new worktree with
--worktree.

When the branch already exists locally and is behind the fetched one, it is fast-forwarded, as
git pull --ff-only would. A local branch with commits of its own is left as it is.`,
		Example: `  tfs pr checkout 4567
  tfs pr checkout 4567 --worktree            # ../<repo>-pr-4567
  tfs pr checkout 4567 --worktree --path ../review`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			pr, err := a.pickPullRequest(cmd.Context(), args, "check out a pull request")
			if err != nil {
				return err
			}
			msg, err := a.checkoutPullRequest(cmd.Context(), git.Git{}, pr, worktree || path != "", path)
			if err != nil {
				return err
			}
			a.printf("%s\n", msg)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&worktree, "worktree", "w", false, "create a worktree instead of switching branches")
	cmd.Flags().StringVar(&path, "path", "", "worktree location (implies --worktree)")
	return cmd
}

// checkoutPullRequest checks out pr's source branch with g, or puts it in a new worktree, and
// describes what it did.
func (a *App) checkoutPullRequest(ctx context.Context, g git.Git, pr domain.PullRequest, worktree bool, path string) (string, error) {
	cfg, err := a.config()
	if err != nil {
		return "", err
	}
	branch := pr.SourceBranch
	if strings.TrimSpace(branch) == "" {
		return "", fmt.Errorf("pull request !%d has no source branch", pr.ID)
	}
	remote := cfg.String("remote")
	remoteURL, err := g.RemoteURL(ctx, remote)
	if err != nil {
		return "", err
	}
	// Another repository can have a branch of the same name, with other code. A remote that does
	// not name a repository on the server, such as a mirror, cannot be compared.
	if ref, err := domain.ParseRemote(remoteURL); err == nil && !ref.Is(pr.Project, pr.Repository) {
		return "", fmt.Errorf("pull request !%d is in the repository %s/%s, but %s is %s/%s; run this in a clone of %s",
			pr.ID, pr.Project, pr.Repository, remote, ref.Project, ref.Repository, pr.Repository)
	}
	if err := g.Fetch(ctx, remote, branch); err != nil {
		return "", err
	}
	if !worktree {
		update, err := g.Checkout(ctx, remote, branch)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Checked out %s (!%d)", branch, pr.ID) + updateNote(update, remote, branch), nil
	}
	if path == "" {
		root, err := g.Root(ctx)
		if err != nil {
			return "", err
		}
		path = filepath.Join(filepath.Dir(root), fmt.Sprintf("%s-pr-%d", filepath.Base(root), pr.ID))
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	update, err := g.AddWorktree(ctx, path, remote, branch)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Created worktree %s on %s (!%d)", path, branch, pr.ID) + updateNote(update, remote, branch), nil
}

// updateNote ends a checkout message with what happened to an existing local branch.
func updateNote(u git.BranchUpdate, remote, branch string) string {
	switch u {
	case git.BranchFastForwarded:
		return fmt.Sprintf(", fast-forwarded to %s/%s", remote, branch)
	case git.BranchDiverged:
		return fmt.Sprintf("; the local branch has diverged from %s/%s, so it was left as it was", remote, branch)
	}
	return ""
}

func (a *App) prCreateCmd() *cobra.Command {
	var target, title, description string
	var printOnly, submit, draft, noPush, fillCommits, editor bool
	var workItems []string
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Open the create-pull-request page for the current branch, or create the PR with --submit",
		Long: `Open the create-pull-request page for the current branch in the browser, or create the pull
request on the server with --submit.

The repository and project are read from the git remote (the 'remote' config, default origin).
The target is the repository's default branch unless --target is given.

With --submit:
  - the branch is pushed to the remote first when the remote lacks it or is behind (never
    forced; --no-push skips this). When the remote branch has commits yours lacks, it is not
    pushed and the pull request shows the remote's commits.
  - the title defaults to the branch name without its prefix (feature/42-add-reset → Add reset)
  - --fill-commits adds the branch's commits that are not on the target branch to the
    description as a Markdown list (after --description, when both are given), cut short to
    fit the server's 4000-character limit
  - the work item in the branch name (per the branchTemplate config, e.g. feature/{id}-{slug})
    is linked, unless --work-item names the work items to link instead
  - --editor opens the title (first line) and description in git's editor first. Without
    --description the description starts from the repository's pull request template:
    pull_request_template.md or .txt in .azuredevops, .vsts, docs or the root, or one for the
    target branch in pull_request_template/branches/ there. Save an empty file to cancel.

In the interactive pull request list (tfs pr list), press n to fill in the same details in a
form and create the pull request.`,
		Example: `  tfs pr create
  tfs pr create --target develop
  tfs pr create --submit
  tfs pr create --submit --draft --title "Add reset endpoint" --description "Closes the API part"
  tfs pr create --submit --fill-commits
  tfs pr create --submit --editor
  tfs pr create --submit --work-item 123 --work-item '#124'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !submit {
				for _, f := range []string{"title", "description", "fill-commits", "draft", "work-item", "no-push", "editor"} {
					if cmd.Flags().Changed(f) {
						return fmt.Errorf("--%s requires --submit", f)
					}
				}
			} else if printOnly {
				return fmt.Errorf("--print and --submit cannot be used together")
			}
			ids, err := domain.ParseWorkItemIDs(strings.Join(workItems, ","))
			if err != nil {
				return fmt.Errorf("--work-item: %w", err)
			}
			ctx := cmd.Context()
			client, err := a.api()
			if err != nil {
				return err
			}
			if submit {
				return a.submitPullRequest(ctx, client, submitOptions{
					target: target, title: title, description: description, fillCommits: fillCommits, draft: draft, editor: editor,
					workItems: ids, explicitWorkItems: cmd.Flags().Changed("work-item"), noPush: noPush,
				})
			}
			pc, err := a.pullRequestContext(ctx, client, git.Git{}, target)
			if err != nil {
				return err
			}
			u := domain.PullRequestCreateURL(client.Collection(), pc.ref, pc.source, pc.target, pc.repo.ID)
			if printOnly {
				a.printf("%s\n", u)
				return nil
			}
			a.printf("%s → %s in %s\n", pc.source, pc.target, pc.ref.Repository)
			return a.openURL(u)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&target, "target", "", "target branch (default: the repository's default branch)")
	fl.BoolVar(&printOnly, "print", false, "print the URL instead of opening it")
	fl.BoolVar(&submit, "submit", false, "create the pull request on the server instead of opening the browser")
	fl.StringVar(&title, "title", "", "pull request title (default: from the branch name; with --submit)")
	fl.StringVar(&description, "description", "", "pull request description (with --submit)")
	fl.BoolVar(&fillCommits, "fill-commits", false, "add the branch's commits to the description as a Markdown list (with --submit)")
	fl.BoolVar(&draft, "draft", false, "create the pull request as a draft (with --submit)")
	fl.StringArrayVar(&workItems, "work-item", nil, "work item to link, repeatable or comma-separated (default: the one in the branch name; with --submit)")
	fl.BoolVar(&noPush, "no-push", false, "do not push the branch before creating the pull request (with --submit)")
	fl.BoolVarP(&editor, "editor", "e", false, "write the title and description in git's editor, starting from the pull request template (with --submit)")
	return cmd
}

// prContext is the current branch and the server repository a new pull request is opened in.
type prContext struct {
	g         git.Git
	remote    string
	remoteURL string
	ref       domain.RepositoryRef
	repo      ado.Repository
	source    string
	target    string
}

// localPullRequestContext reads the current branch and the git remote, without the server.
func (a *App) localPullRequestContext(ctx context.Context, g git.Git) (prContext, error) {
	cfg, _ := a.config()
	pc := prContext{g: g, remote: cfg.String("remote")}
	source, err := g.CurrentBranch(ctx)
	if err != nil {
		return pc, err
	}
	if source == "" || source == "HEAD" {
		return pc, fmt.Errorf("not on a branch (detached HEAD); check out the branch to open a pull request from")
	}
	pc.source = source
	if pc.remoteURL, err = g.RemoteURL(ctx, pc.remote); err != nil {
		return pc, err
	}
	pc.ref, err = domain.ParseRemote(pc.remoteURL)
	return pc, err
}

// setTarget sets the target branch, defaulting to the repository's default branch.
func (pc *prContext) setTarget(target string) error {
	if target = domain.TrimRef(strings.TrimSpace(target)); target == "" {
		target = pc.repo.DefaultBranch
	}
	if target == "" {
		target = "main"
	}
	if pc.source == target {
		return fmt.Errorf("the current branch %q is the target branch; nothing to open a pull request for", pc.source)
	}
	pc.target = target
	return nil
}

// pullRequestContext reads the current branch and remote and looks up the repository. target
// defaults to the repository's default branch.
func (a *App) pullRequestContext(ctx context.Context, client *ado.Client, g git.Git, target string) (prContext, error) {
	pc, err := a.localPullRequestContext(ctx, g)
	if err != nil {
		return pc, err
	}
	if pc.repo, err = client.GetRepository(ctx, pc.ref.Project, pc.ref.Repository); err != nil {
		return pc, err
	}
	return pc, pc.setTarget(target)
}

// newPullRequest is pullRequestContext plus a draft for it: a title from the branch name and,
// when linkBranchWorkItem, the branch's work item linked. The repository and the work item are
// looked up at the same time. warning says why a work item named in the branch is not linked.
func (a *App) newPullRequest(ctx context.Context, client *ado.Client, g git.Git, target string, linkBranchWorkItem bool) (prContext, domain.PullRequestDraft, string, error) {
	pc, err := a.localPullRequestContext(ctx, g)
	if err != nil {
		return pc, domain.PullRequestDraft{}, "", err
	}
	cfg, _ := a.config()
	template := cfg.String("branchTemplate")
	type linked struct {
		id      int
		warning string
	}
	workItem := make(chan linked, 1)
	go func() {
		var l linked
		if linkBranchWorkItem {
			l.id, l.warning = branchWorkItem(ctx, client, template, pc.source)
		}
		workItem <- l
	}()
	pc.repo, err = client.GetRepository(ctx, pc.ref.Project, pc.ref.Repository)
	wi := <-workItem
	if err != nil {
		return pc, domain.PullRequestDraft{}, "", err
	}
	if err := pc.setTarget(target); err != nil {
		return pc, domain.PullRequestDraft{}, "", err
	}
	d := domain.PullRequestDraft{
		Project:      pc.ref.Project,
		RepositoryID: pc.repo.ID,
		SourceBranch: pc.source,
		TargetBranch: pc.target,
		Title:        domain.PullRequestTitleFromBranch(template, pc.source),
	}
	if d.Title == "" {
		d.Title = pc.source
	}
	if wi.id > 0 {
		d.WorkItemIDs = []int{wi.id}
	}
	return pc, d, wi.warning, nil
}

// branchWorkItem returns the work item named in the branch per the branch template, or 0 with a
// warning when the branch names one that cannot be read.
func branchWorkItem(ctx context.Context, client *ado.Client, template, branch string) (int, string) {
	id, ok := domain.WorkItemIDFromBranch(template, branch)
	if !ok {
		return 0, ""
	}
	if _, err := client.GetWorkItem(ctx, id); err != nil {
		return 0, fmt.Sprintf("not linking work item #%d from the branch name: %v", id, err)
	}
	return id, ""
}

// branchCommits returns the subjects of the commits on the source branch that are not on the
// remote's target branch. With fetch, or when the clone has no copy of the target branch, the
// target is fetched first.
func branchCommits(ctx context.Context, pc prContext, fetch bool) ([]string, error) {
	base := "refs/remotes/" + pc.remote + "/" + pc.target
	if !fetch {
		if subjects, err := pc.g.CommitSubjects(ctx, base); err == nil {
			return subjects, nil
		}
	}
	fetchErr := pc.g.Fetch(ctx, pc.remote, pc.target)
	subjects, err := pc.g.CommitSubjects(ctx, base)
	if err != nil && fetchErr != nil {
		return nil, fetchErr
	}
	return subjects, err
}

// addCommits appends the branch's commits not on the target to d's description.
func addCommits(ctx context.Context, pc prContext, d *domain.PullRequestDraft) error {
	subjects, err := branchCommits(ctx, pc, true)
	if err != nil {
		return fmt.Errorf("could not list the branch's commits: %w", err)
	}
	d.Description = domain.JoinDescription(d.Description, domain.CommitListMarkdown(subjects))
	return nil
}

// createPullRequest checks the draft, pushes the source branch unless noPush and creates the
// pull request. push is what the push did (PushUpToDate with noPush).
func createPullRequest(ctx context.Context, client *ado.Client, pc prContext, d domain.PullRequestDraft, noPush bool) (pr domain.PullRequest, push git.PushResult, err error) {
	if err := d.Validate(); err != nil {
		return pr, push, err
	}
	if !noPush {
		if push, err = pc.g.Push(ctx, pc.remote, d.SourceBranch); err != nil {
			return pr, push, err
		}
	}
	pr, err = client.CreatePullRequest(ctx, d)
	return pr, push, err
}

// pullRequestTemplate returns the template Azure Repos fills a new pull request into target
// with: the most specific one for the branch, else the default one; "" when there is none.
// shortcut: reads the working tree with exact-case names, where the server reads the default
// branch ignoring case; read it from the server if templates differ between branches.
func pullRequestTemplate(root, target string) string {
	var names []string
	for parts := strings.Split(target, "/"); len(parts) > 0; parts = parts[:len(parts)-1] {
		names = append(names, filepath.Join(append([]string{"pull_request_template", "branches"}, parts...)...))
	}
	names = append(names, "pull_request_template")
	for _, name := range names {
		for _, dir := range []string{".azuredevops", ".vsts", "docs", ""} {
			for _, ext := range []string{".md", ".txt"} {
				if b, err := os.ReadFile(filepath.Join(root, dir, name+ext)); err == nil {
					return strings.TrimSpace(string(b))
				}
			}
		}
	}
	return ""
}

// editPullRequest opens d's title, on the first line, and description in git's editor and reads
// them back into d. It returns the file, kept so a failed create can point to what was written;
// on an error, such as an empty file to cancel, the file is removed.
func editPullRequest(ctx context.Context, g git.Git, d *domain.PullRequestDraft) (file string, err error) {
	editor, err := g.Editor(ctx)
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp("", "tfs-pr-*.md")
	if err != nil {
		return "", err
	}
	file = f.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(file)
		}
	}()
	_, err = f.WriteString(d.Title + "\n\n" + d.Description + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	// The editor is a shell command, as git runs it.
	cmd := exec.CommandContext(ctx, "sh", "-c", editor+` "$@"`, editor, file)
	if runtime.GOOS == "windows" {
		// shortcut: splits on spaces, so an editor path with spaces fails on Windows; parse it like a shell if that comes up.
		fields := strings.Fields(editor)
		cmd = exec.CommandContext(ctx, fields[0], append(fields[1:], file)...)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err = cmd.Run(); err != nil {
		return "", fmt.Errorf("the editor %q failed: %w", editor, err)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	title, body, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	if d.Title, d.Description = strings.TrimSpace(title), strings.TrimSpace(body); d.Title == "" {
		return "", errors.New("the editor left no title; the pull request was not created")
	}
	return file, nil
}

// pushRejectedWarning explains a push left out because the remote branch is ahead.
func pushRejectedWarning(remote, branch string) string {
	return fmt.Sprintf("did not push %s: %s/%s has commits this branch lacks, so the pull request has the remote's commits until you pull and push",
		branch, remote, branch)
}

// submitOptions are the `pr create --submit` flags.
type submitOptions struct {
	target, title, description string
	fillCommits, draft, editor bool
	workItems                  []int
	explicitWorkItems          bool // --work-item given: link workItems instead of the branch's
	noPush                     bool
}

// submitPullRequest creates the pull request for `pr create --submit`.
func (a *App) submitPullRequest(ctx context.Context, client *ado.Client, o submitOptions) (err error) {
	pc, d, warning, err := a.newPullRequest(ctx, client, git.Git{}, o.target, !o.explicitWorkItems)
	if err != nil {
		return err
	}
	if strings.TrimSpace(o.title) != "" {
		d.Title = strings.TrimSpace(o.title)
	}
	d.Description = strings.TrimSpace(o.description)
	if o.editor && d.Description == "" {
		root, _ := pc.g.Root(ctx)
		d.Description = pullRequestTemplate(root, d.TargetBranch)
	}
	if o.fillCommits {
		if err := addCommits(ctx, pc, &d); err != nil {
			return err
		}
	}
	if o.editor {
		file, editErr := editPullRequest(ctx, pc.g, &d)
		if editErr != nil {
			return editErr
		}
		defer func() {
			if err == nil {
				_ = os.Remove(file)
			} else {
				fmt.Fprintf(a.errOut, "The title and description you wrote are kept in %s\n", file)
			}
		}()
	}
	d.IsDraft = o.draft
	if o.explicitWorkItems {
		d.WorkItemIDs = o.workItems
	}
	if warning != "" {
		fmt.Fprintln(a.errOut, "warning:", warning)
	}
	pr, push, err := createPullRequest(ctx, client, pc, d, o.noPush)
	switch push {
	case git.PushCreated, git.PushUpdated:
		fmt.Fprintf(a.errOut, "Pushed %s to %s\n", d.SourceBranch, pc.remote)
	case git.PushRejected:
		fmt.Fprintln(a.errOut, "warning:", pushRejectedWarning(pc.remote, d.SourceBranch))
	}
	if err != nil {
		return err
	}
	if a.jsonOut {
		return output.JSON(a.out, pr)
	}
	kind := "pull request"
	if pr.IsDraft {
		kind = "draft pull request"
	}
	a.printf("Created %s !%d: %s\n", kind, pr.ID, pr.Title)
	a.printf("%s → %s in %s\n", pr.SourceBranch, pr.TargetBranch, pr.Repository)
	if len(d.WorkItemIDs) > 0 {
		a.printf("Linked work items: %s\n", domain.FormatWorkItemIDs(d.WorkItemIDs))
	}
	a.printf("%s\n", pr.URL)
	return nil
}

// preparePullRequestForTUI is the TUI's view of a new pull request for the current branch. git
// runs without prompts, which would fight the TUI for the terminal.
func (a *App) preparePullRequestForTUI(ctx context.Context) (tui.PullRequestPrep, error) {
	pc, d, warning, err := a.newPullRequest(ctx, a.client, git.Git{NoPrompt: true}, "", true)
	if err != nil {
		return tui.PullRequestPrep{}, err
	}
	// Count against the target as last fetched; the list is fetched fresh when it is used.
	subjects, err := branchCommits(ctx, pc, false)
	if err != nil {
		warning = strings.TrimPrefix(warning+"; could not list the branch's commits: "+err.Error(), "; ")
	}
	return tui.PullRequestPrep{Draft: d, Commits: len(subjects), Repository: pc.repo.Name, Warning: warning,
		Create: func(ctx context.Context, d domain.PullRequestDraft, withCommits bool) (domain.PullRequest, string, error) {
			return a.createPullRequestForTUI(ctx, pc, d, withCommits)
		},
	}, nil
}

// createPullRequestForTUI creates the form's draft for pc, the context the form opened with. It
// first checks the branch and remote are unchanged, so a branch switched since then is not
// pushed under the old name.
func (a *App) createPullRequestForTUI(ctx context.Context, pc prContext, d domain.PullRequestDraft, withCommits bool) (domain.PullRequest, string, error) {
	now, err := a.localPullRequestContext(ctx, pc.g)
	switch {
	case err != nil:
		return domain.PullRequest{}, "", err
	case now.source != pc.source:
		return domain.PullRequest{}, "", fmt.Errorf("the current branch changed from %s to %s since the form opened; close it and press n again", pc.source, now.source)
	case now.remoteURL != pc.remoteURL:
		return domain.PullRequest{}, "", fmt.Errorf("the URL of the %s remote changed since the form opened; close it and press n again", pc.remote)
	}
	if err := pc.setTarget(d.TargetBranch); err != nil {
		return domain.PullRequest{}, "", err
	}
	d.TargetBranch = pc.target
	if withCommits {
		if err := addCommits(ctx, pc, &d); err != nil {
			return domain.PullRequest{}, "", err
		}
	}
	pr, push, err := createPullRequest(ctx, a.client, pc, d, false)
	var warning string
	if push == git.PushRejected {
		warning = pushRejectedWarning(pc.remote, d.SourceBranch)
	}
	return pr, warning, err
}

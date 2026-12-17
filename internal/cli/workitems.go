package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/ville6000/tfs/internal/ado"
	"github.com/ville6000/tfs/internal/domain"
	"github.com/ville6000/tfs/internal/git"
	"github.com/ville6000/tfs/internal/output"
	"github.com/ville6000/tfs/internal/tui"
	"github.com/ville6000/tfs/internal/ui"
)

// filterFlags are the type/state filters shared by `wi list` and `wi tree`.
type filterFlags struct {
	types, noTypes, states, noStates []string
	all, open, resolved              bool
	top                              int
	team                             string
}

func (f *filterFlags) register(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringArrayVarP(&f.types, "type", "t", nil, "only these types (slugs ok: user-story); repeatable")
	fl.StringArrayVarP(&f.noTypes, "no-type", "T", nil, "exclude these types; repeatable")
	fl.StringArrayVarP(&f.states, "state", "s", nil, "only these states (slugs ok: in-progress); repeatable")
	fl.StringArrayVarP(&f.noStates, "no-state", "S", nil, "exclude these states; repeatable")
	fl.BoolVar(&f.all, "all", false, "include every state (default hides Closed and Removed)")
	fl.BoolVar(&f.open, "open", false, "only open items (not Resolved/Closed/Done/Completed/Removed)")
	fl.BoolVar(&f.resolved, "resolved", false, "only finished items (Resolved/Closed/Done/Completed)")
	f.registerScope(cmd)
}

// registerScope registers --top and --team (alias --board).
func (f *filterFlags) registerScope(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.IntVarP(&f.top, "top", "n", domain.MaxWorkItemTop, fmt.Sprintf("maximum items to fetch (1-%d)", domain.MaxWorkItemTop))
	fl.StringVar(&f.team, "team", "", "only items on this team's board (alias --board; default: the team config; --team= for the whole project)")
	fl.SetNormalizeFunc(func(_ *pflag.FlagSet, name string) pflag.NormalizedName {
		if name == "board" {
			name = "team"
		}
		return pflag.NormalizedName(name)
	})
}

// scopeTeam returns the team whose board the query is limited to: --team when given (empty means
// the whole project), otherwise the configured team.
func (f *filterFlags) scopeTeam(cmd *cobra.Command, a *App) (string, error) {
	if cmd.Flags().Changed("team") {
		return strings.TrimSpace(f.team), nil
	}
	cfg, err := a.config()
	if err != nil {
		return "", err
	}
	return cfg.String("team"), nil
}

// teamScope fetches the board scope of team, or nil when team is empty.
func teamScope(ctx context.Context, client *ado.Client, project, team string) (*domain.TeamScope, error) {
	if team == "" {
		return nil, nil
	}
	s, err := client.TeamScope(ctx, project, team)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func (f *filterFlags) stateFilters(hideByDefault bool) (inc, exc []string, err error) {
	scope, err := domain.ScopeFromFlags(f.all, f.open, f.resolved, f.states, f.noStates)
	if err != nil {
		return nil, nil, err
	}
	inc, exc = domain.ResolveStateFilters(scope, f.states, f.noStates, hideByDefault)
	return inc, exc, nil
}

func (a *App) workItemCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "wi",
		Aliases: []string{"workitem", "workitems"},
		Short:   "Work items: list, tree, progress, show, create, update, comment, branch, worktree",
	}
	cmd.AddCommand(a.wiListCmd(), a.wiTreeCmd(), a.wiProgressCmd(), a.wiShowCmd(), a.wiOpenCmd(), a.wiCreateCmd(),
		a.wiUpdateCmd(), a.wiCommentCmd(), a.wiBranchCmd(), a.wiWorktreeCmd())
	return cmd
}

func (a *App) wiListCmd() *cobra.Command {
	var f filterFlags
	var assigned string
	var tags []string
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List work items (interactive in a terminal)",
		Example: `  tfs wi list
  tfs wi list -t bug -s active -a @me
  tfs wi list --tag backend --resolved --json
  tfs wi list --board "Team A"`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			client, err := a.api()
			if err != nil {
				return err
			}
			project, err := a.resolveProject(ctx)
			if err != nil {
				return err
			}
			inc, exc, err := f.stateFilters(true)
			if err != nil {
				return err
			}
			q := domain.WorkItemQuery{
				Project: project, Types: domain.ResolveSlugs(f.types), ExcludedTypes: domain.ResolveSlugs(f.noTypes),
				States: inc, ExcludedStates: exc, AssignedTo: assigned, Tags: tags, Top: f.top,
			}
			if err := q.Validate(); err != nil {
				return err
			}
			team, err := f.scopeTeam(cmd, a)
			if err != nil {
				return err
			}
			load := func(ctx context.Context) ([]domain.WorkItem, error) {
				if q.Scope == nil {
					scope, err := teamScope(ctx, client, project, team)
					if err != nil {
						return nil, err
					}
					q.Scope = scope
				}
				return client.ListWorkItems(ctx, q)
			}
			if a.interactive() {
				return tui.Run(tui.NewWorkItemList(project, a.actions(), load))
			}
			items, err := load(ctx)
			if err != nil {
				return err
			}
			if a.jsonOut {
				return output.JSON(a.out, items)
			}
			output.WorkItems(a.out, items, a.width())
			return nil
		},
	}
	f.register(cmd)
	cmd.Flags().StringVarP(&assigned, "assigned-to", "a", "", "filter by assignee ('@me' for yourself)")
	cmd.Flags().StringArrayVar(&tags, "tag", nil, "require tag; repeatable (AND)")
	return cmd
}

func (a *App) wiTreeCmd() *cobra.Command {
	var f filterFlags
	cmd := &cobra.Command{
		Use:   "tree [id]",
		Short: "Show the work item hierarchy (Epic → Feature → Story → Task)",
		Long: `Show the work item hierarchy.

Without an id, the whole project is shown, or with --team (alias --board) the items on that
team's board; with an id, that item with its ancestors and everything below it.
Ancestors of matching items stay visible (dimmed) so the hierarchy stays connected.
Closed and Removed items are hidden unless requested with --all or --state.
Test Case, Test Plan and Test Suite are hidden unless requested with --type.`,
		Example: `  tfs wi tree
  tfs wi tree 1234
  tfs wi tree 1234 --all
  tfs wi tree -t epic -t feature -t user-story
  tfs wi tree -T task -S removed
  tfs wi tree --board "Team A"`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			client, err := a.api()
			if err != nil {
				return err
			}
			id := 0
			if len(args) == 1 {
				if id, err = parseID(args[0]); err != nil {
					return err
				}
			}
			inc, exc, err := f.stateFilters(true)
			if err != nil {
				return err
			}
			types := domain.ResolveSlugs(f.types)
			noTypes := domain.ResolveSlugs(f.noTypes)
			for _, d := range domain.DefaultTreeExcludedTypes {
				if !containsFold(types, d) {
					noTypes = append(noTypes, d)
				}
			}
			filter := domain.NewFilter(types, noTypes, inc, exc)

			var load func(context.Context) (domain.Tree, error)
			actions := a.actions()
			title := ""
			if id > 0 {
				title = fmt.Sprintf("tree #%d", id)
				team, err := f.scopeTeam(cmd, a)
				if err != nil {
					return err
				}
				if team != "" {
					// Read the order from, and reorder on, the backlog of the team asked for.
					actions.Team = func(context.Context, string) (string, error) { return team, nil }
				}
				var orderField *string
				load = func(ctx context.Context) (domain.Tree, error) {
					chain, err := client.AncestorChain(ctx, id)
					if err != nil {
						return domain.Tree{}, err
					}
					project := chain[0].Project
					if orderField == nil {
						f, _ := client.BacklogOrderField(ctx, project, team)
						orderField = &f
					}
					descendants, err := client.Descendants(ctx, project, id, *orderField)
					if err != nil {
						return domain.Tree{}, err
					}
					tree := domain.BuildFocus(chain, descendants, filter)
					tree.Ordered = *orderField != ""
					return tree, nil
				}
			} else {
				project, err := a.resolveProject(ctx)
				if err != nil {
					return err
				}
				title = project + " tree"
				q := domain.WorkItemQuery{Project: project, Types: types, ExcludedTypes: noTypes, States: inc, ExcludedStates: exc, Top: f.top}
				if err := q.Validate(); err != nil {
					return err
				}
				team, err := f.scopeTeam(cmd, a)
				if err != nil {
					return err
				}
				if team != "" {
					title = project + " · " + team + " tree"
					// Reorder on the backlog of the team whose board is shown.
					actions.Team = func(context.Context, string) (string, error) { return team, nil }
				}
				load = func(ctx context.Context) (domain.Tree, error) {
					return projectTree(ctx, client, &q, team, filter)
				}
			}
			return a.showTree(ctx, title, actions, load)
		},
	}
	f.register(cmd)
	return cmd
}

// projectTree loads the hierarchy of the items q matches in its project, limited to the board
// of team when it is set. Siblings follow the backlog order when the server reports which field
// holds it; otherwise they fall back to id order and cannot be reordered. q keeps the board's
// scope and the order field for reloads.
func projectTree(ctx context.Context, client *ado.Client, q *domain.WorkItemQuery, team string, filter domain.Filter) (domain.Tree, error) {
	if q.Scope == nil {
		scope, err := teamScope(ctx, client, q.Project, team)
		if err != nil {
			return domain.Tree{}, err
		}
		q.Scope = scope
	}
	if q.OrderField == "" {
		q.OrderField, _ = client.BacklogOrderField(ctx, q.Project, team)
	}
	items, limited, err := client.ListHierarchy(ctx, *q)
	if err != nil {
		return domain.Tree{}, err
	}
	tree := domain.BuildForest(items, filter)
	tree.Ordered = q.OrderField != ""
	if limited {
		tree.Note = fmt.Sprintf("only the %d most recently changed items were loaded (--top); older ones are not shown", q.Top)
	}
	return tree, nil
}

// showTree shows the tree load returns: interactive in a terminal, else as text or JSON.
func (a *App) showTree(ctx context.Context, title string, actions *tui.Actions, load func(context.Context) (domain.Tree, error)) error {
	if a.interactive() {
		return tui.Run(tui.NewTreeView(title, actions, load))
	}
	tree, err := load(ctx)
	if err != nil {
		return err
	}
	if a.jsonOut {
		return output.JSON(a.out, tree)
	}
	if tree.IsEmpty() {
		fmt.Fprintln(a.errOut, "No work items match.")
		return nil
	}
	output.Tree(a.out, tree)
	if tree.Note != "" {
		fmt.Fprintln(a.errOut, "note: "+tree.Note)
	}
	return nil
}

func (a *App) wiProgressCmd() *cobra.Command {
	var f filterFlags
	cmd := &cobra.Command{
		Use:   "progress",
		Short: "Show epics and features with how many of their features and stories are done",
		Long: `Show the project's epics and features with their progress: how many of an epic's
features, and of a feature's user stories (Product Backlog Items in Scrum, Requirements in
CMMI), are done.

A child is done once its state is in the Completed category, such as Closed or Done; Removed
children are not counted. As on the web backlog, finished (done or removed) epics and features
are hidden but still counted; --all shows them too. With --team (alias --board) only the epics and
features on that team's board are shown, and their children are counted wherever they are.`,
		Example: `  tfs wi progress
  tfs wi progress --board "Team A"
  tfs wi progress --all --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			client, err := a.api()
			if err != nil {
				return err
			}
			project, err := a.resolveProject(ctx)
			if err != nil {
				return err
			}
			q := domain.WorkItemQuery{Project: project, Top: f.top}
			if err := q.Validate(); err != nil {
				return err
			}
			team, err := f.scopeTeam(cmd, a)
			if err != nil {
				return err
			}
			actions := a.actions()
			title := project + " progress"
			if team != "" {
				title = project + " · " + team + " progress"
				actions.Team = func(context.Context, string) (string, error) { return team, nil }
			}
			// The process names the levels and their states, which are read once: without its
			// categories, the standard processes' names are used.
			var levels []domain.ProgressLevel
			var states domain.StateSplits
			var filter domain.Filter
			load := func(ctx context.Context) (domain.Tree, error) {
				if levels == nil {
					cats, err := client.TypeCategories(ctx, project)
					if err != nil {
						cats = nil
					}
					levels = domain.ProgressLevels(cats)
					states = client.SplitStates(ctx, project, domain.ProgressTypes(levels, true))
					q.Types = domain.ProgressTypes(levels, false)
					if !f.all {
						q.ExcludedStates = states.Finished(q.Types)
					}
					filter = domain.NewFilter(q.Types, nil, nil, q.ExcludedStates)
				}
				tree, err := projectTree(ctx, client, &q, team, filter)
				if err != nil {
					return domain.Tree{}, err
				}
				progress, err := client.BacklogProgress(ctx, project, tree.Items(), levels, states)
				if err != nil {
					return domain.Tree{}, err
				}
				tree.SetProgress(progress)
				return tree, nil
			}
			return a.showTree(ctx, title, actions, load)
		},
	}
	cmd.Flags().BoolVar(&f.all, "all", false, "also show finished (done or removed) epics and features")
	f.registerScope(cmd)
	return cmd
}

func containsFold(list []string, v string) bool {
	for _, s := range list {
		if strings.EqualFold(s, v) {
			return true
		}
	}
	return false
}

// pickWorkItem resolves an id argument, or shows a picker of open items when it is omitted.
func (a *App) pickWorkItem(ctx context.Context, args []string, title string) (int, error) {
	if len(args) == 1 {
		return parseID(args[0])
	}
	if !a.interactive() {
		return 0, fmt.Errorf("a work item id is required")
	}
	client, err := a.api()
	if err != nil {
		return 0, err
	}
	project, err := a.resolveProject(ctx)
	if err != nil {
		return 0, err
	}
	q := domain.WorkItemQuery{Project: project, ExcludedStates: domain.DefaultHiddenStates, Top: 200}
	var picked int
	return tui.Pick(tui.NewWorkItemPicker(title, a.actions(), func(ctx context.Context) ([]domain.WorkItem, error) {
		return client.ListWorkItems(ctx, q)
	}, &picked), &picked)
}

func (a *App) wiShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show [id]",
		Short: "Show a work item with description and comments (picker when id is omitted)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			client, err := a.api()
			if err != nil {
				return err
			}
			id, err := a.pickWorkItem(ctx, args, "select a work item")
			if err != nil {
				return err
			}
			if a.interactive() {
				return tui.Run(tui.NewWorkItemDetail(a.actions(), id))
			}
			d, err := client.GetWorkItemDetail(ctx, id)
			if err != nil {
				return err
			}
			if a.jsonOut {
				return output.JSON(a.out, d)
			}
			width := a.width()
			if width == 0 {
				width = 100
			}
			ui.Println(a.out, ui.RenderWorkItem(d, client.Collection(), width, a.styled()))
			return nil
		},
	}
}

func (a *App) wiOpenCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "open [id]",
		Short: "Open a work item in the browser (picker when id is omitted)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.api()
			if err != nil {
				return err
			}
			id, err := a.pickWorkItem(cmd.Context(), args, "open a work item")
			if err != nil {
				return err
			}
			w, err := client.GetWorkItem(cmd.Context(), id)
			if err != nil {
				return err
			}
			return a.openURL(w.URL)
		},
	}
}

func (a *App) wiCreateCmd() *cobra.Command {
	var typ, title, assigned string
	var texts textFields
	var tags []string
	var parent int
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a work item (interactive form when --title is omitted)",
		Example: `  tfs wi create -t bug --title "Login fails on Safari" --repro-steps - < steps.txt
  tfs wi create -t task --title "Write docs" --parent 1234 -a @me
  tfs wi create -t user-story --title "SSO" --acceptance-criteria "Users can sign in with SSO"
  tfs wi create`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if err := texts.read(a, cmd); err != nil {
				return err
			}
			client, err := a.api()
			if err != nil {
				return err
			}
			cfg, _ := a.config()
			project, err := a.resolveProject(ctx)
			if err != nil {
				return err
			}
			if typ == "" && parent > 0 {
				// Pick the type that naturally sits under the parent (Epic → Feature → User Story/PBI
				// → Task) unless the user configured a defaultType.
				if v, _ := cfg.Get("defaultType"); v.Source == "default" {
					if typ, err = childTypeFor(ctx, client, parent); err != nil {
						return err
					}
				}
			}
			if typ == "" {
				typ = cfg.String("defaultType")
			}
			if strings.TrimSpace(title) == "" {
				if !a.interactive() {
					return fmt.Errorf("--title is required")
				}
				v := tui.CreateValues{
					Type: domain.ResolveSlug(typ), Description: texts.desc.text, AcceptanceCriteria: texts.accept.text,
					ReproSteps: texts.repro.text, Tags: strings.Join(tags, ", "), AssignToMe: ado.IsMe(assigned),
				}
				if parent > 0 {
					v.Parent = strconv.Itoa(parent)
				}
				types := []string{"Task", "Bug", "User Story", "Product Backlog Item", "Feature", "Epic", "Issue"}
				if !containsFold(types, v.Type) {
					types = append([]string{v.Type}, types...)
				}
				if err := tui.RunCreateForm(&v, types); err != nil {
					return err
				}
				typ, title = v.Type, v.Title
				texts.desc.text, texts.accept.text, texts.repro.text = v.Description, v.AcceptanceCriteria, v.ReproSteps
				tags = strings.Split(v.Tags, ",")
				if v.AssignToMe {
					assigned = "@me"
				}
				parent = 0
				if v.Parent != "" {
					parent, _ = parseID(v.Parent)
				}
			}
			if assigned != "" {
				if assigned, err = client.ResolveIdentity(ctx, assigned); err != nil {
					return err
				}
			}
			var cleanTags []string
			for _, t := range tags {
				if t = strings.TrimSpace(t); t != "" {
					cleanTags = append(cleanTags, t)
				}
			}
			draft := domain.WorkItemDraft{
				Project: project, Type: domain.ResolveSlug(typ), Title: title, Description: textToHTML(texts.desc.text),
				AcceptanceCriteria: textToHTML(texts.accept.text), ReproSteps: textToHTML(texts.repro.text),
				AssignedTo: assigned, Tags: cleanTags, ParentID: parent,
			}
			if err := draft.Validate(cfg.List("requireParentFor")); err != nil {
				return err
			}
			w, err := client.CreateWorkItem(ctx, draft)
			if err != nil {
				return err
			}
			a.warnBugDescription(w, &texts)
			if a.jsonOut {
				return output.JSON(a.out, w)
			}
			a.printf("Created %s #%d: %s\n%s\n", w.Type, w.ID, w.Title, w.URL)
			return nil
		},
	}
	fl := cmd.Flags()
	fl.StringVarP(&typ, "type", "t", "", "work item type (default: the usual child type of --parent, else defaultType config, else Task)")
	fl.StringVar(&title, "title", "", "title")
	texts.register(fl, false)
	fl.StringVarP(&assigned, "assigned-to", "a", "", "assignee ('@me' for yourself)")
	fl.StringArrayVar(&tags, "tag", nil, "tag; repeatable")
	fl.IntVar(&parent, "parent", 0, "parent work item id")
	return cmd
}

func childTypeFor(ctx context.Context, client *ado.Client, parentID int) (string, error) {
	p, err := client.GetWorkItem(ctx, parentID)
	if err != nil {
		return "", fmt.Errorf("parent: %w", err)
	}
	cats, _ := client.TypeCategories(ctx, p.Project) // fall back to the generic mapping on error
	return domain.ChildTypeOptions(cats, p.Type)[0], nil
}

// textToHTML converts plain text to the HTML rich-text fields expect.
func textToHTML(s string) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}
	return ado.EncodeComment(s)
}

func (a *App) wiUpdateCmd() *cobra.Command {
	var state, title, assigned string
	var texts textFields
	cmd := &cobra.Command{
		Use:   "update <id>",
		Short: "Update a work item's state, title, assignee, description, acceptance criteria or repro steps",
		Example: `  tfs wi update 1234 --state active
  tfs wi update 1234 --assigned-to @me
  tfs wi update 1234 --assigned-to ""   # unassign
  tfs wi update 1234 -d "Needs a migration for existing users"
  tfs wi update 1234 -d - < notes.txt    # read the description from stdin
  tfs wi update 1234 -d ""               # clear the description
  tfs wi update 1234 --acceptance-criteria "Users can sign in with SSO"
  tfs wi update 1234 --repro-steps - < steps.txt   # what a Bug's web form shows`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			id, err := parseID(args[0])
			if err != nil {
				return err
			}
			// Read stdin before any request, so bad input fails without touching the server.
			if err := texts.read(a, cmd); err != nil {
				return err
			}
			client, err := a.api()
			if err != nil {
				return err
			}
			var upd domain.WorkItemUpdate
			if cmd.Flags().Changed("state") {
				s := domain.ResolveSlug(state)
				upd.State = &s
			}
			if cmd.Flags().Changed("title") {
				t := strings.TrimSpace(title)
				if t == "" {
					return fmt.Errorf("--title must not be empty")
				}
				upd.Title = &t
			}
			if cmd.Flags().Changed("assigned-to") {
				who, err := client.ResolveIdentity(ctx, assigned)
				if err != nil {
					return err
				}
				upd.AssignedTo = &who
			}
			upd.Description, upd.AcceptanceCriteria, upd.ReproSteps = texts.desc.html(), texts.accept.html(), texts.repro.html()
			if upd.IsEmpty() {
				return fmt.Errorf("nothing to update: pass --state, --title, --assigned-to, --description, --acceptance-criteria or --repro-steps")
			}
			w, err := client.UpdateWorkItem(ctx, id, upd)
			if err != nil {
				return err
			}
			a.warnBugDescription(w, &texts)
			if a.jsonOut {
				return output.JSON(a.out, w)
			}
			a.printf("Updated #%d: %s · %s · %s\n", w.ID, w.State, ui.OrDash(w.AssignedTo), w.Title)
			return nil
		},
	}
	cmd.Flags().StringVarP(&state, "state", "s", "", "new state (slugs ok)")
	cmd.Flags().StringVar(&title, "title", "", "new title")
	cmd.Flags().StringVarP(&assigned, "assigned-to", "a", "", "new assignee ('@me' for yourself, empty to unassign)")
	texts.register(cmd.Flags(), true)
	return cmd
}

// textField is a plain-text flag for one of a work item's HTML fields. The value '-' reads the
// text from stdin.
type textField struct {
	flag string // flag name; with dashes as spaces, also the field's name in messages
	text string // the flag value; after textFields.read, the text from stdin if it was '-'
	set  bool   // the flag was given
}

// html returns the field's new HTML, or nil when the flag was not given. Empty text clears it.
func (f *textField) html() *string {
	if !f.set {
		return nil
	}
	h := textToHTML(f.text)
	return &h
}

// textFields are the rich-text flags of wi create and wi update.
type textFields struct {
	desc, accept, repro textField
}

// register adds the flags; update says that an empty value clears the field.
func (t *textFields) register(fl *pflag.FlagSet, update bool) {
	usage := func(what string) string {
		if update {
			return "new " + what + " (plain text; '-' reads stdin, \"\" clears)"
		}
		return what + " (plain text; '-' reads stdin)"
	}
	t.desc, t.accept, t.repro = textField{flag: "description"}, textField{flag: "acceptance-criteria"}, textField{flag: "repro-steps"}
	fl.StringVarP(&t.desc.text, t.desc.flag, "d", "", usage("description"))
	fl.StringVar(&t.accept.text, t.accept.flag, "", usage("acceptance criteria"))
	fl.StringVar(&t.repro.text, t.repro.flag, "", usage("Bug repro steps"))
}

// read notes which flags were given and reads stdin for the one set to '-'. Only one flag can
// read stdin per call.
func (t *textFields) read(a *App, cmd *cobra.Command) error {
	var stdin *textField
	for _, f := range []*textField{&t.desc, &t.accept, &t.repro} {
		if f.set = cmd.Flags().Changed(f.flag); !f.set || f.text != "-" {
			continue
		}
		if stdin != nil {
			return fmt.Errorf("only one of --%s and --%s can read stdin ('-')", stdin.flag, f.flag)
		}
		stdin = f
	}
	if stdin == nil {
		return nil
	}
	text, err := a.readStdin(strings.ReplaceAll(stdin.flag, "-", " "))
	if err != nil {
		return err
	}
	stdin.text = text
	return nil
}

// warnBugDescription points out that a Bug's web form shows Repro Steps rather than the
// description, so a description set here is easy to miss there.
func (a *App) warnBugDescription(w domain.WorkItem, t *textFields) {
	if w.Type == "Bug" && strings.TrimSpace(t.desc.text) != "" && strings.TrimSpace(t.repro.text) == "" {
		fmt.Fprintln(a.errOut, "warning: a Bug's web form usually shows Repro Steps, not Description; set those with --repro-steps")
	}
}

func (a *App) wiCommentCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "comment <id> [text|-]",
		Short: "Add a comment (use '-' to read from stdin; form when text is omitted)",
		Example: `  tfs wi comment 1234 "Retested on staging, all green."
  tfs wi comment 1234 - < notes.md`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.api()
			if err != nil {
				return err
			}
			id, err := parseID(args[0])
			if err != nil {
				return err
			}
			var text string
			switch {
			case len(args) == 2 && args[1] == "-":
				if text, err = a.readStdin("comment"); err != nil {
					return err
				}
			case len(args) == 2:
				text = args[1]
			case a.interactive():
				if text, err = tui.PromptText(fmt.Sprintf("Comment on #%d", id)); err != nil {
					return err
				}
			default:
				return fmt.Errorf("comment text is required (or '-' to read stdin)")
			}
			c, err := client.AddComment(cmd.Context(), id, text)
			if err != nil {
				return err
			}
			if a.jsonOut {
				return output.JSON(a.out, c)
			}
			a.printf("Added comment %d to #%d\n", c.ID, id)
			return nil
		},
	}
}

func (a *App) wiBranchCmd() *cobra.Command {
	var base string
	var fromCurrent bool
	cmd := &cobra.Command{
		Use:   "branch [id]",
		Short: "Create a git branch for a work item and switch to it",
		Long: `Create a git branch named after the work item and switch to it.

The branch name comes from the branchTemplate config (default feature/{id}-{slug}). It starts
from the remote's default branch, fetched first so it is up to date, unless --base is given or
--from-current starts it from the current branch.
If the branch already exists, tfs just switches to it.`,
		Example: `  tfs wi branch 1234
  tfs wi branch 1234 --base origin/develop
  tfs wi branch 1234 --from-current
  tfs wi branch          # pick a work item`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			client, err := a.api()
			if err != nil {
				return err
			}
			if fromCurrent {
				if base, err = (git.Git{}).CurrentBranch(ctx); err != nil {
					return err
				}
				if base == "HEAD" {
					return fmt.Errorf("--from-current needs a checked-out branch, but HEAD is detached; pass --base instead")
				}
			}
			id, err := a.pickWorkItem(ctx, args, "create a branch for")
			if err != nil {
				return err
			}
			w, err := client.GetWorkItem(ctx, id)
			if err != nil {
				return err
			}
			msg, err := a.workItemBranch(ctx, git.Git{}, w, base)
			if err != nil {
				return err
			}
			a.printf("%s\n", msg)
			return nil
		},
	}
	cmd.Flags().StringVar(&base, "base", "", "start point (default: the remote's default branch, e.g. origin/main)")
	cmd.Flags().BoolVar(&fromCurrent, "from-current", false, "start from the current branch instead of the remote's default branch")
	cmd.MarkFlagsMutuallyExclusive("base", "from-current")
	return cmd
}

// workItemBranch creates (or switches to) the work item's branch with g and describes what it
// did.
func (a *App) workItemBranch(ctx context.Context, g git.Git, w domain.WorkItem, base string) (string, error) {
	cfg, err := a.config()
	if err != nil {
		return "", err
	}
	if domain.TitleSlug(w.Title) == "" {
		return "", fmt.Errorf("work item #%d has no usable title to derive a branch name from", w.ID)
	}
	branch := domain.BranchName(cfg.String("branchTemplate"), w)
	if g.LocalBranchExists(ctx, branch) {
		if _, err := g.SwitchNewBranch(ctx, branch, ""); err != nil {
			return "", err
		}
		return "Switched to existing branch " + branch, nil
	}
	if base == "" {
		if base, err = latestDefaultBranch(ctx, g, cfg.String("remote")); err != nil {
			return "", err
		}
	}
	if _, err := g.SwitchNewBranch(ctx, branch, base); err != nil {
		return "", err
	}
	return fmt.Sprintf("Switched to new branch %s (from %s)", branch, base), nil
}

// latestDefaultBranch fetches remote's default branch and returns it as a start point for new
// branches, e.g. origin/main.
func latestDefaultBranch(ctx context.Context, g git.Git, remote string) (string, error) {
	def, err := g.DefaultBranch(ctx, remote)
	if err != nil {
		return "", err
	}
	if err := g.Fetch(ctx, remote, def); err != nil {
		return "", err
	}
	return remote + "/" + def, nil
}

func (a *App) wiWorktreeCmd() *cobra.Command {
	var path, base string
	cmd := &cobra.Command{
		Use:   "worktree [id]",
		Short: "Create a git worktree and branch for a work item",
		Long: `Create a git worktree with a new branch named after the work item.

The branch name comes from the branchTemplate config (default feature/{id}-{slug}) and the
worktree is created next to the repository as ../<id>-<slug> unless --path is given. The
branch starts from the remote's default branch, fetched first so it is up to date, unless
--base is given.
If the branch already exists, the worktree gets it as it is.`,
		Example: `  tfs wi worktree 1234
  tfs wi worktree 1234 --base origin/develop
  tfs wi worktree          # pick a work item`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			client, err := a.api()
			if err != nil {
				return err
			}
			id, err := a.pickWorkItem(ctx, args, "create a worktree for")
			if err != nil {
				return err
			}
			w, err := client.GetWorkItem(ctx, id)
			if err != nil {
				return err
			}
			msg, err := a.workItemWorktree(ctx, git.Git{}, w, path, base)
			if err != nil {
				return err
			}
			a.printf("%s\n", msg)
			return nil
		},
	}
	cmd.Flags().StringVar(&path, "path", "", "worktree location (default ../<id>-<slug>)")
	cmd.Flags().StringVar(&base, "base", "", "start point (default: the remote's default branch, e.g. origin/main)")
	return cmd
}

// workItemWorktree creates a worktree with g for the work item's branch and describes what it did.
// A branch that does not exist yet starts from base, or else from the latest default branch of the
// remote.
func (a *App) workItemWorktree(ctx context.Context, g git.Git, w domain.WorkItem, path, base string) (string, error) {
	cfg, err := a.config()
	if err != nil {
		return "", err
	}
	slug := domain.TitleSlug(w.Title)
	if slug == "" {
		return "", fmt.Errorf("work item #%d has no usable title to derive a branch name from", w.ID)
	}
	branch := domain.BranchName(cfg.String("branchTemplate"), w)
	if path == "" {
		if path, err = g.SiblingPath(ctx, fmt.Sprintf("%d-%s", w.ID, slug)); err != nil {
			return "", err
		}
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if g.LocalBranchExists(ctx, branch) {
		if err := g.AddWorktreeLocalBranch(ctx, path, branch); err != nil {
			return "", err
		}
		return fmt.Sprintf("Created worktree %s on existing branch %s", path, branch), nil
	}
	if base == "" {
		if base, err = latestDefaultBranch(ctx, g, cfg.String("remote")); err != nil {
			return "", err
		}
	}
	if err := g.AddWorktreeNewBranch(ctx, path, branch, base); err != nil {
		return "", err
	}
	return fmt.Sprintf("Created worktree %s on new branch %s", path, branch), nil
}

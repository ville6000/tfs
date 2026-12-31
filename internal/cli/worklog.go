package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/ville6000/tfs/internal/ado"
	"github.com/ville6000/tfs/internal/config"
	"github.com/ville6000/tfs/internal/domain"
	"github.com/ville6000/tfs/internal/git"
	"github.com/ville6000/tfs/internal/output"
	"github.com/ville6000/tfs/internal/tui"
)

func (a *App) worklogCmd() *cobra.Command {
	if err := a.require(config.Worklogs); err != nil {
		// Not shown anywhere, and whatever is asked of it is answered with how to turn it on.
		return &cobra.Command{Use: "worklog", Aliases: []string{"worklogs"}, Hidden: true, DisableFlagParsing: true, Long: err.Error(),
			RunE: func(*cobra.Command, []string) error { return err }}
	}
	cmd := &cobra.Command{
		Use:     "worklog",
		Aliases: []string{"worklogs"},
		Short:   "Log your working hours in 7pace Timetracker",
		Long: `Log, show, change and remove your working hours in 7pace Timetracker, on servers that have it.

On its own in a terminal, 'tfs worklog' opens this week's worklogs. Search them, pick another
timeframe or project, and add, duplicate, change or delete worklogs from there. Otherwise it
prints today's, like 'tfs worklog list'.

7pace signs you in with your Windows account, not the personal access token. Store it with
'tfs auth login --7pace', or set TFS_7PACE_USER and TFS_7PACE_PASSWORD.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !a.interactive() {
				from, to := domain.Timeframe("today").Range(time.Now())
				return a.printWorklogs(cmd.Context(), from, to)
			}
			if _, err := a.api(); err != nil {
				return err
			}
			act := a.actions()
			if _, err := act.Worklogs.Open(); err != nil {
				return err
			}
			return tui.Run(tui.NewWorklogList(act))
		},
	}
	cmd.AddCommand(a.worklogAddCmd(), a.worklogListCmd(), a.worklogDeleteCmd(), a.worklogTypesCmd())
	return cmd
}

// worklogs returns what the interactive views need for worklogs, or nil while the feature is off.
func (a *App) worklogs() *tui.Worklogs {
	if !a.enabled(config.Worklogs) {
		return nil
	}
	collection := a.cfg.Global.CollectionURL
	// The settings are read again each time: the views ask in the background, where a.cfg must not
	// change, and another tfs may have changed them.
	settings := func() (*config.Config, error) {
		cfg, err := config.Load()
		if err == nil && !config.SameCollection(cfg.Global.CollectionURL, collection) {
			err = errors.New("the global collectionUrl was changed; start tfs again")
		}
		return cfg, err
	}
	var mu sync.Mutex
	var store *ado.WorklogStore
	return &tui.Worklogs{
		Open: func() (*ado.WorklogStore, error) {
			mu.Lock()
			defer mu.Unlock()
			if store != nil {
				return store, nil
			}
			var err error
			store, err = a.worklogStore()
			return store, err
		},
		Defaults: func() config.WorklogDefaults {
			cfg, err := settings()
			if err != nil {
				return config.WorklogDefaults{}
			}
			return cfg.WorklogDefaults()
		},
		SetDefault: func(item int, name string) error {
			mu.Lock()
			defer mu.Unlock()
			cfg, err := settings()
			if err != nil {
				return err
			}
			if item == 0 {
				_, err = cfg.Set("defaultWorklogType", name, config.ScopeGlobal)
				return err
			}
			items := map[int]string{}
			maps.Copy(items, cfg.WorklogDefaults().Items)
			items[item] = name
			if name == "" {
				delete(items, item)
			}
			_, err = cfg.Set("worklogItemTypes", config.FormatItemTypes(items), config.ScopeGlobal)
			return err
		},
	}
}

// worklogStore opens the store of the user's worklogs, with its cache file.
func (a *App) worklogStore() (*ado.WorklogStore, error) {
	client, login, err := a.sevenPaceClient()
	if err != nil {
		return nil, err
	}
	path, err := worklogCacheFile(a.cfg.String("sevenPaceUrl"))
	if err != nil {
		return ado.NewWorklogStore(client, a.client, login.User, nil, nil), nil
	}
	cache := fileCache[ado.WorklogCache]{path}
	return ado.NewWorklogStore(client, a.client, login.User, cache.load, cache.update), nil
}

// worklogCacheFile returns the path of the cached worklogs of the 7pace at address, which the
// name does not tell.
func worklogCacheFile(address string) (string, error) {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimRight(address, "/"))))
	return cacheFile("worklogs-" + hex.EncodeToString(sum[:8]) + ".json")
}

func removeWorklogCache(address string) error {
	path, err := worklogCacheFile(address)
	if err == nil {
		err = os.Remove(path)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("could not remove the cached worklogs: %w", err)
	}
	return nil
}

func (a *App) worklogDeleteCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete <worklog-id>",
		Aliases: []string{"rm"},
		Short:   "Remove time you logged",
		Long:    "Remove time you logged. 'tfs worklog list' shows the ids.",
		Example: "  tfs worklog delete 3fa85f64-5717-4562-b3fc-2c963f66afa6",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			client, err := a.sevenPace()
			if err != nil {
				return err
			}
			w, err := client.Worklog(ctx, args[0])
			if err != nil {
				return err
			}
			detail := w.Describe()
			if w.Comment != "" {
				detail += "\n" + w.Comment
			}
			if err := a.confirm(yes, "worklog "+args[0], "Delete this worklog?", detail, "Delete"); err != nil {
				return err
			}
			if err := client.DeleteWorklog(ctx, args[0]); err != nil {
				return err
			}
			if a.jsonOut {
				return output.JSON(a.out, w)
			}
			a.printf("Deleted %s\n", w.Describe())
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation")
	return cmd
}

func (a *App) worklogAddCmd() *cobra.Command {
	var typeName, comment, day, at string
	cmd := &cobra.Command{
		Use:   "add [work-item] <length>",
		Short: "Log time on a work item",
		Long: `Log time on a work item, or without one given, on the work item in the name of the current
branch (per the branchTemplate config).

The length is like 45m, 1h30m, 1.5h or 1:30. Time logged for today ended just now, and time
logged for another day started at 12:00, unless --at says when it started.

'tfs worklog types' lists the types. In a terminal you can pick one instead of giving --type.
Elsewhere the default is used: the work item's in worklogItemTypes, or else defaultWorklogType.`,
		Example: `  tfs worklog add 1234 1h30m -t development -m "Status page"
  tfs worklog add 0:45 -t code-review
  tfs worklog add 1234 30m -t meeting --date yesterday --at 09:30`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			length, err := domain.ParseWorklogLength(args[len(args)-1])
			if err != nil {
				return err
			}
			start, err := domain.WorklogStart(day, at, length, time.Now())
			if err != nil {
				return err
			}
			var id int
			if len(args) == 2 {
				id, err = parseID(args[0])
			} else {
				id, err = a.currentWorkItem(ctx)
			}
			if err != nil {
				return err
			}
			sevenPace, err := a.sevenPace()
			if err != nil {
				return err
			}
			client, err := a.api()
			if err != nil {
				return err
			}
			// 7pace may accept any number, so make sure that the work item exists.
			item, err := client.GetWorkItem(ctx, id)
			if err != nil {
				return err
			}
			types, err := sevenPace.WorklogTypes(ctx)
			if err != nil {
				return err
			}
			cfg, err := a.config()
			if err != nil {
				return err
			}
			kind, err := a.pickWorklogType(types, typeName, cfg.WorklogDefaults().For(id))
			if err != nil {
				return err
			}
			w, err := sevenPace.CreateWorklog(ctx, domain.Worklog{Start: start, Seconds: int(length.Seconds()),
				WorkItemID: id, TypeID: kind.ID, Comment: strings.TrimSpace(comment)})
			if err != nil {
				return err
			}
			if a.jsonOut {
				return output.JSON(a.out, w)
			}
			a.printf("Logged %s: %s\nTo undo: tfs worklog delete %s\n", w.Describe(), item.Title, w.ID)
			return nil
		},
	}
	cmd.Flags().StringVarP(&typeName, "type", "t", "", "type of work, such as development or code-review")
	cmd.Flags().StringVarP(&comment, "message", "m", "", "what you did")
	cmd.Flags().StringVar(&day, "date", "", "day of the work: today, yesterday or YYYY-MM-DD (default today)")
	cmd.Flags().StringVar(&at, "at", "", "time the work started, such as 09:30")
	return cmd
}

// currentWorkItem returns the work item in the name of the current branch.
func (a *App) currentWorkItem(ctx context.Context) (int, error) {
	cfg, err := a.config()
	if err != nil {
		return 0, err
	}
	branch, err := (git.Git{}).CurrentBranch(ctx)
	if err != nil {
		return 0, fmt.Errorf("give a work item id; it could not be read from the branch: %w", err)
	}
	id, ok := domain.WorkItemIDFromBranch(cfg.String("branchTemplate"), branch)
	if !ok {
		return 0, fmt.Errorf("give a work item id; the branch %q does not name one", branch)
	}
	return id, nil
}

// pickWorklogType returns the type called name. Without a name it asks for one in a terminal, with
// the first of defaults preselected, and uses that one elsewhere. It is empty when the server has
// no types.
func (a *App) pickWorklogType(types []domain.WorklogType, name string, defaults []string) (domain.WorklogType, error) {
	switch {
	case len(types) == 0 && name != "":
		return domain.WorklogType{}, errors.New("7pace has no worklog types, so leave out --type")
	case len(types) == 0:
		return domain.WorklogType{}, nil
	case name != "":
		return domain.FindWorklogType(types, name)
	}
	var preset domain.WorklogType
	for _, d := range defaults {
		if d == "" {
			continue
		}
		if preset = domain.DefaultWorklogType(types, d); preset.ID != "" {
			break
		}
		fmt.Fprintf(a.errOut, "note: 7pace has no worklog type %q, so that default is not used\n", d)
	}
	if a.interactive() {
		return tui.PickWorklogType(types, preset)
	}
	return domain.FindWorklogType(types, preset.Name)
}

func (a *App) worklogTypesCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "types",
		Short: "List the types time can be logged as, such as Development or Meeting",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := a.sevenPace()
			if err != nil {
				return err
			}
			types, err := client.WorklogTypes(cmd.Context())
			if err != nil {
				return err
			}
			if a.jsonOut {
				return output.JSON(a.out, types)
			}
			if len(types) == 0 {
				fmt.Fprintln(a.errOut, "7pace has no worklog types; time is logged without one")
			}
			for _, t := range types {
				a.printf("%s\n", t.Name)
			}
			return nil
		},
	}
}

func (a *App) worklogListCmd() *cobra.Command {
	var since, until string
	cmd := &cobra.Command{
		Use:     "list [day]",
		Aliases: []string{"ls"},
		Short:   "Show the time you logged on a day, or from one day to another",
		Long: `Show the time you logged on a day (today by default), or from --since through --until.

A day is today, yesterday or a date like 2026-12-14.`,
		Example: `  tfs worklog list
  tfs worklog list yesterday
  tfs worklog list --since 2026-12-07 --until 2026-12-11`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			from, to, err := activityRange(args, since, until, time.Now())
			if err != nil {
				return err
			}
			return a.printWorklogs(cmd.Context(), from, to)
		},
	}
	cmd.Flags().StringVar(&since, "since", "", "first day: today, yesterday or YYYY-MM-DD")
	cmd.Flags().StringVar(&until, "until", "", "last day, with --since (default today)")
	return cmd
}

// printWorklogs prints the worklogs that start from from up to, not including, to.
func (a *App) printWorklogs(ctx context.Context, from, to time.Time) error {
	client, err := a.sevenPace()
	if err != nil {
		return err
	}
	logs, note, err := client.Worklogs(ctx, from, to)
	if err != nil {
		return err
	}
	if note != "" {
		fmt.Fprintln(a.errOut, "note:", note)
	}
	if a.jsonOut {
		return output.JSON(a.out, logs)
	}
	output.Worklogs(a.out, logs, a.width())
	return nil
}

// sevenPace returns a client for the server's 7pace Timetracker.
func (a *App) sevenPace() (*ado.SevenPace, error) {
	client, _, err := a.sevenPaceClient()
	return client, err
}

// sevenPaceClient is sevenPace that also returns the login the client uses.
func (a *App) sevenPaceClient() (*ado.SevenPace, config.SevenPaceLogin, error) {
	var none config.SevenPaceLogin
	if err := a.require(config.Worklogs); err != nil {
		return nil, none, err
	}
	cfg, err := a.config()
	if err != nil {
		return nil, none, err
	}
	address := cfg.String("sevenPaceUrl")
	login, err := cfg.SevenPaceLogin(address)
	if err != nil {
		return nil, none, err
	}
	return ado.NewSevenPace(address, login.User, login.Password), login, nil
}

// askWorklogDefaults is the config wizard's page about the types to offer first when logging time.
// It is left out, saying why, when the types cannot be read.
func (a *App) askWorklogDefaults(ctx context.Context, cfg *config.Config) error {
	if !cfg.Enabled(config.Worklogs) {
		return nil
	}
	var types []domain.WorklogType
	client, err := a.sevenPace()
	if err == nil {
		types, err = client.WorklogTypes(ctx)
	}
	if err != nil {
		fmt.Fprintf(a.errOut, "note: not asking for default worklog types: %v\n", err)
		return nil
	}
	if len(types) == 0 {
		return nil
	}
	d := cfg.WorklogDefaults()
	before := tui.WorklogDefaultValues{Type: d.Type, Items: config.FormatItemTypes(d.Items)}
	v := before
	run := a.runWorklogDefaults
	if run == nil {
		run = tui.RunWorklogDefaults
	}
	if err := run(&v, types); err != nil {
		return err
	}
	items, err := config.ParseItemTypes(v.Items)
	if err != nil {
		return err
	}
	for _, k := range []struct{ name, before, after string }{
		{"defaultWorklogType", before.Type, v.Type},
		{"worklogItemTypes", before.Items, config.FormatItemTypes(items)},
	} {
		if k.after == k.before {
			continue
		}
		path, err := cfg.Set(k.name, k.after, config.ScopeGlobal)
		if err != nil {
			return fmt.Errorf("%s: %w", k.name, err)
		}
		a.printf("Saved %s in %s\n", k.name, path)
	}
	return nil
}

// checkSevenPace asks the server of the global collection whether it has 7pace and saves the
// answer in the global config: the address, or config.NoSevenPace. An address that is already
// known, perhaps set by hand, is kept. Nothing is saved, only warned, when the server could not
// tell.
func (a *App) checkSevenPace(ctx context.Context, cfg *config.Config, client *ado.Client) {
	if known := cfg.String("sevenPaceUrl"); known != "" && known != config.NoSevenPace {
		return
	}
	address, err := client.FindSevenPace(ctx)
	found := "Found 7pace at " + address
	if address == "" {
		address, found = config.NoSevenPace, "The server has no 7pace"
	}
	var path string
	if err == nil {
		path, err = cfg.Set("sevenPaceUrl", address, config.ScopeGlobal)
	}
	if err != nil {
		fmt.Fprintf(a.errOut, "warning: could not check whether the server has 7pace: %v\n", err)
		return
	}
	fmt.Fprintf(a.errOut, "%s (saved in %s)\n", found, path)
	if address != config.NoSevenPace {
		fmt.Fprintln(a.errOut, "Store your Windows login for it with `tfs auth login --7pace`, then log your hours with `tfs worklog`.")
	}
}

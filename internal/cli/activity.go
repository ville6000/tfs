package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/ville6000/tfs/internal/ado"
	"github.com/ville6000/tfs/internal/browser"
	"github.com/ville6000/tfs/internal/domain"
	"github.com/ville6000/tfs/internal/output"
	"github.com/ville6000/tfs/internal/tui"
)

// activityBuilds is how many of the user's builds tfs activity reads.
const activityBuilds = 200

func (a *App) activityCmd() *cobra.Command {
	var since, until string
	cmd := &cobra.Command{
		Use:   "activity [day]",
		Short: "What you did on a day, or from one day to another",
		Long: `What you did in the project on a day (today by default), or from --since through --until:

  Work items     the items you changed and what you did to each: created, a state change
                 such as Active → Resolved, assigned, commented, or edited. Links tools add
                 for you, to a commit, pull request, build or deployment, do not count
  Pull requests  your pull requests that were created, completed or abandoned
  Builds         the builds you queued

A day is today, yesterday or a date like 2026-12-14, in your local time zone. Reviews you
voted on and commits are not included.`,
		Example: `  tfs activity
  tfs activity yesterday
  tfs activity 2026-12-10
  tfs activity --since 2026-12-07 --until 2026-12-11
  tfs activity --since 2026-12-01 --json`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			from, to, err := activityRange(args, since, until, time.Now())
			if err != nil {
				return err
			}
			return a.activity(cmd.Context(), from, to)
		},
	}
	cmd.Flags().StringVar(&since, "since", "", "first day: today, yesterday or YYYY-MM-DD")
	cmd.Flags().StringVar(&until, "until", "", "last day, with --since (default today)")
	return cmd
}

// activityRange turns the day argument or --since and --until into a span of whole days.
func activityRange(args []string, since, until string, now time.Time) (time.Time, time.Time, error) {
	switch {
	case len(args) == 1 && (since != "" || until != ""):
		return time.Time{}, time.Time{}, errors.New("give a day or --since and --until, not both")
	case len(args) == 1:
		return domain.ActivityRange(args[0], args[0], now)
	case until != "" && since == "":
		return time.Time{}, time.Time{}, errors.New("--until needs --since")
	}
	return domain.ActivityRange(cmp.Or(since, "today"), cmp.Or(until, "today"), now)
}

func (a *App) activity(ctx context.Context, since, until time.Time) error {
	client, err := a.api()
	if err != nil {
		return err
	}
	project, err := a.resolveProject(ctx)
	if err != nil {
		return err
	}
	load := func(ctx context.Context) domain.Activity { return loadActivity(ctx, client, project, since, until) }
	if a.interactive() {
		days := since.Format(time.DateOnly)
		if last := until.AddDate(0, 0, -1); last.After(since) {
			days += " – " + last.Format(time.DateOnly)
		}
		builds := &tui.Builds{Client: client, Query: domain.BuildQuery{Project: project}, Open: browser.Open}
		return tui.Run(tui.NewActivity("Activity "+days, a.actions(), builds, load))
	}
	act := load(ctx)
	if a.jsonOut {
		if err := output.JSON(a.out, act); err != nil {
			return err
		}
	} else {
		output.Activity(a.out, act, a.width())
	}
	if len(act.Errors) == 3 {
		return errors.New("could not load your activity: " + act.Errors["workItems"])
	}
	return nil
}

// loadActivity reads the work items, pull requests and builds at once. A section that fails
// leaves its error under its JSON name, so the others still show.
func loadActivity(ctx context.Context, client *ado.Client, project string, since, until time.Time) domain.Activity {
	// Empty sections are empty lists in JSON, not null.
	act := domain.Activity{Project: project, Since: since, Until: until, WorkItems: []domain.WorkItemActivity{},
		PullRequests: []domain.PullRequestActivity{}, Builds: []domain.Build{}}
	var mu sync.Mutex
	var wg sync.WaitGroup
	// Each load fills only its own section, so only notes and errors need the lock.
	run := func(name, scope string, load func() (string, error)) {
		wg.Go(func() {
			note, err := load()
			if err != nil {
				err = scopeHint(ctx, client, err, scope)
			}
			mu.Lock()
			defer mu.Unlock()
			if note != "" {
				act.Notes = append(act.Notes, note)
			}
			if err != nil {
				if act.Errors == nil {
					act.Errors = map[string]string{}
				}
				act.Errors[name] = err.Error()
			}
		})
	}
	run("workItems", `Work Items "Read"`, func() (string, error) {
		items, note, err := client.MyWorkItemActivity(ctx, project, since, until)
		if err == nil {
			act.WorkItems = items
		}
		return note, err
	})
	run("pullRequests", `Code "Read"`, func() (string, error) {
		prs, note, err := client.MyPullRequestActivity(ctx, project, since, until)
		if err == nil {
			act.PullRequests = prs
		}
		return note, err
	})
	run("builds", `Build "Read"`, func() (string, error) {
		me, err := client.MyDisplayName(ctx)
		if err != nil {
			return "", err
		}
		bs, err := client.ListBuilds(ctx, domain.BuildQuery{Project: project, RequestedFor: me, MinTime: since, MaxTime: until, Top: activityBuilds})
		if err != nil {
			return "", err
		}
		act.Builds = bs
		if len(bs) == activityBuilds {
			return fmt.Sprintf("only your newest %d builds were read", activityBuilds), nil
		}
		return "", nil
	})
	wg.Wait()
	slices.Sort(act.Notes) // the sections finish in any order
	return act
}

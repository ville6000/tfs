package tui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/ville6000/tfs/internal/ado"
	"github.com/ville6000/tfs/internal/domain"
)

// Actions are the side effects screens can trigger.
type Actions struct {
	Client *ado.Client
	Open   func(url string) error
	// Worktree creates a worktree for the work item's branch and describes what it did.
	Worktree func(ctx context.Context, w domain.WorkItem) (string, error)
	// Branch creates (or switches to) the work item's branch and describes what it did.
	Branch     func(ctx context.Context, w domain.WorkItem) (string, error)
	CheckoutPR func(ctx context.Context, pr domain.PullRequest, worktree bool) (string, error)
	// PreparePR prefills a new pull request for the current branch.
	PreparePR func(ctx context.Context) (PullRequestPrep, error)

	// Team resolves the team whose backlog is reordered in a project.
	Team func(ctx context.Context, project string) (string, error)

	// Worklogs is nil while the feature is off; nothing about worklogs is shown then.
	Worklogs *Worklogs

	mu         sync.Mutex
	categories map[string][]domain.TypeCategory // per project
	teams      map[string]string                // per project
}

// workItemChangedMsg announces an updated work item to every screen.
type workItemChangedMsg struct{ item domain.WorkItem }

// workItemCreatedMsg announces a new work item created as a child of parentID.
type workItemCreatedMsg struct {
	item     domain.WorkItem
	parentID int
}

// commentAddedMsg announces a new comment on a work item.
type commentAddedMsg struct{ id int }

// fallbackStates is offered when the server cannot list a type's states.
var fallbackStates = []string{"New", "Active", "Resolved", "Closed", "Removed", "To Do", "In Progress", "Done"}

// openURL opens url with open and reports how that went.
func openURL(open func(url string) error, url string) tea.Cmd {
	if err := open(url); err != nil {
		return StatusErr(err)
	}
	return Status("opened " + url)
}

func copyURL(url string) tea.Cmd {
	return tea.Batch(tea.SetClipboard(url), Status("copied "+url))
}

func (a *Actions) changeState(w domain.WorkItem) tea.Cmd {
	return Busy("loading states", func() tea.Msg {
		states, err := a.Client.TypeStates(context.Background(), w.Project, w.Type)
		if err != nil || len(states) == 0 {
			states = fallbackStates
		}
		choice := NewChoice(fmt.Sprintf("State of #%d", w.ID), states, w.State, func(state string) tea.Cmd {
			return a.update(w.ID, "updating state", domain.WorkItemUpdate{State: &state})
		})
		return CmdMsg{Push(choice)}
	})
}

func (a *Actions) update(id int, label string, upd domain.WorkItemUpdate) tea.Cmd {
	return Busy(label, func() tea.Msg {
		item, err := a.Client.UpdateWorkItem(context.Background(), id, upd)
		if err != nil {
			return StatusMsg{Text: err.Error(), Err: true}
		}
		return CmdMsg{tea.Batch(
			func() tea.Msg { return workItemChangedMsg{item} },
			Status(fmt.Sprintf("#%d: %s · %s", item.ID, item.State, ui0(item.AssignedTo))),
		)}
	})
}

func ui0(s string) string {
	if s == "" {
		return "unassigned"
	}
	return s
}

func (a *Actions) assignToMe(w domain.WorkItem) tea.Cmd {
	return Busy("assigning", func() tea.Msg {
		me, err := a.Client.CurrentUser(context.Background())
		if err != nil {
			return StatusMsg{Text: err.Error(), Err: true}
		}
		return CmdMsg{a.update(w.ID, "assigning", domain.WorkItemUpdate{AssignedTo: &me})}
	})
}

func (a *Actions) worktree(w domain.WorkItem) tea.Cmd {
	if a.Worktree == nil {
		return nil
	}
	return Busy("creating worktree", func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
		defer cancel()
		msg, err := a.Worktree(ctx, w)
		if err != nil {
			return StatusMsg{Text: err.Error(), Err: true}
		}
		return StatusMsg{Text: msg}
	})
}

func (a *Actions) branch(w domain.WorkItem) tea.Cmd {
	if a.Branch == nil {
		return nil
	}
	return Busy("creating branch", func() tea.Msg { return a.branchMsg(w) })
}

func (a *Actions) branchMsg(w domain.WorkItem) tea.Msg {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	msg, err := a.Branch(ctx, w)
	if err != nil {
		return StatusMsg{Text: err.Error(), Err: true}
	}
	return StatusMsg{Text: msg}
}

func (a *Actions) comment(id int) tea.Cmd {
	return Push(NewInput(fmt.Sprintf("Comment on #%d", id), "posting comment", func(text string) (tea.Cmd, error) {
		if _, err := a.Client.AddComment(context.Background(), id, text); err != nil {
			return nil, err
		}
		return tea.Batch(
			func() tea.Msg { return commentAddedMsg{id} },
			Status(fmt.Sprintf("comment added to #%d", id)),
		), nil
	}))
}

func (a *Actions) checkout(pr domain.PullRequest, worktree bool) tea.Cmd {
	if a.CheckoutPR == nil {
		return nil
	}
	label := "checking out"
	if worktree {
		label = "creating worktree"
	}
	return Busy(label, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
		defer cancel()
		msg, err := a.CheckoutPR(ctx, pr, worktree)
		if err != nil {
			return StatusMsg{Text: err.Error(), Err: true}
		}
		return StatusMsg{Text: msg}
	})
}

// gitTimeout bounds the actions that run git: a branch or worktree for a work item, checking out a
// pull request, and the new pull request form. git cannot ask for credentials under the TUI,
// but a remote that stops answering must not leave the spinner or the form waiting forever.
const gitTimeout = 5 * time.Minute

func (a *Actions) newPR() tea.Cmd {
	if a.PreparePR == nil {
		return nil
	}
	return Busy("reading the current branch", func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
		defer cancel()
		prep, err := a.PreparePR(ctx)
		if err != nil {
			return StatusMsg{Text: err.Error(), Err: true}
		}
		return CmdMsg{Push(NewCreatePullRequest(a, prep))}
	})
}

// createPR creates the draft of the form with id form, which closes on success and reopens with
// the error otherwise.
func (a *Actions) createPR(form int64, prep PullRequestPrep, d domain.PullRequestDraft, addCommits bool) tea.Cmd {
	return Busy("creating pull request", func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
		defer cancel()
		pr, warning, err := prep.Create(ctx, d, addCommits)
		if err != nil {
			return pullRequestCreateFailedMsg{form: form, err: err}
		}
		text := fmt.Sprintf("created pull request !%d: %s", pr.ID, pr.URL)
		if warning != "" {
			text = fmt.Sprintf("created pull request !%d, but %s", pr.ID, warning)
		}
		return CmdMsg{tea.Batch(
			func() tea.Msg { return pullRequestCreatedMsg{form: form, pr: pr} },
			Status(text),
		)}
	})
}

// childTypes returns the types offered for a new child of parent, most likely first. Categories
// are fetched once per project; when they cannot be read a generic list is used.
func (a *Actions) childTypes(ctx context.Context, parent domain.WorkItem) []string {
	a.mu.Lock()
	cats, ok := a.categories[parent.Project]
	a.mu.Unlock()
	if !ok {
		var err error
		if cats, err = a.Client.TypeCategories(ctx, parent.Project); err != nil {
			cats = nil
		}
		a.mu.Lock()
		if a.categories == nil {
			a.categories = map[string][]domain.TypeCategory{}
		}
		a.categories[parent.Project] = cats
		a.mu.Unlock()
	}
	return domain.ChildTypeOptions(cats, parent.Type)
}

func (a *Actions) newChild(parent domain.WorkItem) tea.Cmd {
	return Busy("loading types", func() tea.Msg {
		types := a.childTypes(context.Background(), parent)
		return CmdMsg{Push(NewCreateChild(a, parent, types))}
	})
}

func (a *Actions) createChild(parent domain.WorkItem, typ, title string, assignToMe bool) tea.Cmd {
	return Busy("creating "+strings.ToLower(typ), func() tea.Msg {
		ctx := context.Background()
		draft := domain.WorkItemDraft{Project: parent.Project, Type: typ, Title: title, ParentID: parent.ID}
		if assignToMe {
			me, err := a.Client.CurrentUser(ctx)
			if err != nil {
				return StatusMsg{Text: err.Error(), Err: true}
			}
			draft.AssignedTo = me
		}
		if err := draft.Validate(nil); err != nil {
			return StatusMsg{Text: err.Error(), Err: true}
		}
		item, err := a.Client.CreateWorkItem(ctx, draft)
		if err != nil {
			return StatusMsg{Text: err.Error(), Err: true}
		}
		if item.ParentID == 0 {
			item.ParentID = parent.ID
		}
		if item.Project == "" {
			item.Project = parent.Project
		}
		return CmdMsg{tea.Batch(
			func() tea.Msg { return workItemCreatedMsg{item: item, parentID: parent.ID} },
			Status(fmt.Sprintf("created %s #%d under #%d", item.Type, item.ID, parent.ID)),
		)}
	})
}

// reorder persists a backlog move and returns the new order values by id.
func (a *Actions) reorder(ctx context.Context, project string, op domain.ReorderOp) (map[int]float64, error) {
	a.mu.Lock()
	team, ok := a.teams[project]
	a.mu.Unlock()
	if !ok {
		if a.Team == nil {
			return nil, fmt.Errorf("no team configured for reordering")
		}
		var err error
		if team, err = a.Team(ctx, project); err != nil {
			return nil, err
		}
		a.mu.Lock()
		if a.teams == nil {
			a.teams = map[string]string{}
		}
		a.teams[project] = team
		a.mu.Unlock()
	}
	return a.Client.ReorderWorkItems(ctx, project, team, op)
}

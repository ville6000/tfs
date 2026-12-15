package tui

import (
	"context"
	"errors"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/ville6000/tfs/internal/domain"
	"github.com/ville6000/tfs/internal/ui"
)

type activityLoadedMsg struct {
	screen int64
	act    domain.Activity
}

// ActivityView lists what the user did over some days: the work items they changed, then their
// pull requests, then their builds.
type ActivityView struct {
	id      int64
	title   string
	act     *Actions
	builds  *Builds
	load    func(context.Context) domain.Activity
	table   Table
	entries []ui.ActivityEntry // by row key
}

// NewActivity creates the activity view; load is called on start and refresh. act serves the
// work item and pull request rows, builds the build rows.
func NewActivity(title string, act *Actions, builds *Builds, load func(context.Context) domain.Activity) *ActivityView {
	t := NewTable([]Column{{Title: "WHEN", Max: 16}, {Title: "ID", Max: 8}, {Title: "TYPE", Max: 14},
		{Title: "WHAT", Max: 40}, {Title: "TITLE", Flex: true}})
	t.SetEmptyText("Loading…")
	return &ActivityView{id: nextID(), title: title, act: act, builds: builds, load: load, table: t}
}

func (v *ActivityView) reload() tea.Cmd {
	return Busy("loading your activity", func() tea.Msg {
		return activityLoadedMsg{screen: v.id, act: v.load(context.Background())}
	})
}

func (v *ActivityView) Init() tea.Cmd    { return v.reload() }
func (v *ActivityView) Title() string    { return v.title }
func (v *ActivityView) Capturing() bool  { return v.table.Filtering() }
func (v *ActivityView) SetSize(w, h int) { v.table.SetSize(w, h) }
func (v *ActivityView) View() string     { return v.table.View() }

func (v *ActivityView) Help() []key.Binding {
	return append([]key.Binding{keyEnter, keyOpen, keyCopy, keyRefresh}, v.table.Help()...)
}

// apply shows a loaded activity; failed sections and notes go to the status line.
func (v *ActivityView) apply(a domain.Activity) tea.Cmd {
	v.entries = ui.ActivityEntries(a)
	rows := make([]Row, len(v.entries))
	for i, e := range v.entries {
		rows[i] = Row{Key: i, Cells: e.Cells, Styles: e.Styles}
	}
	v.table.SetEmptyText("No activity found.")
	v.table.SetRows(rows)
	if f := a.Failures(); len(f) > 0 {
		return StatusErr(errors.New(strings.Join(f, "; ")))
	}
	if len(a.Notes) > 0 {
		return Status(strings.Join(a.Notes, "; "))
	}
	return nil
}

func (v *ActivityView) Update(msg tea.Msg) (Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case activityLoadedMsg:
		if msg.screen != v.id {
			return v, nil
		}
		return v, v.apply(msg.act)
	case tea.KeyPressMsg:
		if v.table.Filtering() {
			break
		}
		if key.Matches(msg, keyRefresh) {
			return v, v.reload()
		}
		if r, ok := v.table.Selected(); ok {
			if cmd := v.action(msg, v.entries[r.Key].Item); cmd != nil {
				return v, cmd
			}
		}
	}
	var cmd tea.Cmd
	v.table, cmd = v.table.Update(msg)
	return v, cmd
}

// action runs the key's action on the selected entry; nil when the key is not one of them.
func (v *ActivityView) action(msg tea.KeyPressMsg, item any) tea.Cmd {
	var url string
	var details func() Screen
	switch e := item.(type) {
	case domain.WorkItem:
		url, details = e.URL, func() Screen { return NewWorkItemDetail(v.act, e.ID) }
	case domain.PullRequest:
		url, details = e.URL, func() Screen { return NewPullRequestDetail(v.act, e) }
	case domain.Build:
		url, details = e.URL, func() Screen { return NewBuildView(v.builds, e.ID) }
	default:
		return nil
	}
	switch {
	case key.Matches(msg, keyEnter):
		return Push(details())
	case key.Matches(msg, keyOpen):
		return v.act.open(url)
	case key.Matches(msg, keyCopy):
		return copyURL(url)
	}
	return nil
}

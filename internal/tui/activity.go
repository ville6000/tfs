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

// ActivityView lists what the user did over some days in three sections: the work items they
// changed, their pull requests and their builds.
type ActivityView struct {
	sectionList
	id     int64
	title  string
	act    *Actions
	builds *Builds
	load   func(context.Context) domain.Activity
}

// NewActivity creates the activity view; load is called on start and refresh. act serves the
// work item and pull request rows, builds the build rows.
func NewActivity(title string, act *Actions, builds *Builds, load func(context.Context) domain.Activity) *ActivityView {
	s := ui.ActivitySections(domain.Activity{}) // work items, pull requests, builds
	sections := newSectionList(
		newSection(s[0].HomeSection, Column{Max: 16}, Column{Max: 8}, Column{Max: 14}, Column{Max: 40}, Column{Flex: true}),
		newSection(s[1].HomeSection, Column{Max: 16}, Column{Max: 8}, Column{Max: 20}, Column{Max: 40}, Column{Flex: true}),
		newSection(s[2].HomeSection, Column{Max: 16}, Column{Max: 8}, Column{Max: 14}, Column{Max: 30}, Column{Flex: true}),
	)
	return &ActivityView{sectionList: sections, id: nextID(), title: title, act: act, builds: builds, load: load}
}

func (v *ActivityView) reload() tea.Cmd {
	return Busy("loading your activity", func() tea.Msg {
		return activityLoadedMsg{screen: v.id, act: v.load(context.Background())}
	})
}

func (v *ActivityView) Init() tea.Cmd   { return v.reload() }
func (v *ActivityView) Title() string   { return v.title }
func (v *ActivityView) Capturing() bool { return false }

func (v *ActivityView) Help() []key.Binding {
	return []key.Binding{keyEnter, keyOpen, keyCopy, keyRefresh, keyNextSection, keyPrevSection, keyUp, keyDown, keyTop, keyBottom}
}

// apply shows a loaded activity; a failed section shows its error, and notes go to the status
// line.
func (v *ActivityView) apply(a domain.Activity) tea.Cmd {
	for si, s := range ui.ActivitySections(a) {
		rows := make([]Row, len(s.Entries))
		entries := make([]any, len(s.Entries))
		for i, e := range s.Entries {
			rows[i], entries[i] = Row{Key: e.ID, Cells: e.Cells, Styles: e.Styles}, e.Item
		}
		var err error
		if s.Err != "" {
			err = errors.New(s.Err)
		}
		v.fill(si, rows, entries, err, "")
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
		if key.Matches(msg, keyRefresh) {
			return v, v.reload()
		}
		if v.navigate(msg) {
			return v, nil
		}
		if e, ok := v.selected(); ok {
			return v, v.action(msg, e)
		}
	}
	return v, nil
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
		return openURL(v.act.Open, url)
	case key.Matches(msg, keyCopy):
		return copyURL(url)
	}
	return nil
}

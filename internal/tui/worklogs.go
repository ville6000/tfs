package tui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/ville6000/tfs/internal/ado"
	"github.com/ville6000/tfs/internal/config"
	"github.com/ville6000/tfs/internal/domain"
	"github.com/ville6000/tfs/internal/ui"
)

var (
	keyWorklogs        = key.NewBinding(key.WithKeys("T"), key.WithHelp("T", "worklogs"))
	keyLogTime         = key.NewBinding(key.WithKeys("t"), key.WithHelp("t", "log time"))
	keyNewWorklog      = key.NewBinding(key.WithKeys("n"), key.WithHelp("n", "new"))
	keyDuplicate       = key.NewBinding(key.WithKeys("d"), key.WithHelp("d", "duplicate"))
	keyChange          = key.NewBinding(key.WithKeys("e", "enter"), key.WithHelp("e", "change"))
	keyDelete          = key.NewBinding(key.WithKeys("x"), key.WithHelp("x", "delete"))
	keyTimeframe       = key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "timeframe"))
	keyProject         = key.NewBinding(key.WithKeys("p"), key.WithHelp("p", "project"))
	keyItemType        = key.NewBinding(key.WithKeys("m"), key.WithHelp("m", "default type of item"))
	keyCollectionType  = key.NewBinding(key.WithKeys("M"), key.WithHelp("M", "default type"))
	keyFuzzyFilter     = key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "search"))
	errNoWorklogItem   = errors.New("this worklog has no work item")
	errWorklogNotFound = errors.New("this worklog was deleted already")
)

// Worklogs is what the screens need to show and change worklogs. All of it runs in the background.
type Worklogs struct {
	// Open returns the store of the user's worklogs, always the same one. It can ask for the
	// login, so it is only called for something that needs it.
	Open func() (*ado.WorklogStore, error)
	// Defaults returns the worklog types to offer first.
	Defaults func() config.WorklogDefaults
	// SetDefault saves the type to offer first for a work item, or for the whole collection when
	// item is 0. An empty name is none.
	SetDefault func(item int, name string) error
}

// worklogsChangedMsg tells every screen that the store has other worklogs than before, or with
// err, that they could not be read.
type worklogsChangedMsg struct{ err error }

// worklogsOpenedMsg brings the store to the list that asked for it.
type worklogsOpenedMsg struct {
	screen int64
	store  *ado.WorklogStore
	err    error
}

// worklogsFilterMsg changes what a list shows.
type worklogsFilterMsg struct {
	screen  int64
	frame   domain.Timeframe
	project string
}

// WorklogList lists the user's worklogs of a timeframe. It shows what is known at once, and then
// reads them again.
type WorklogList struct {
	id      int64
	act     *Actions
	store   *ado.WorklogStore // nil until it is open
	frame   domain.Timeframe
	project string // "" for all
	view    ado.WorklogView
	table   Table
	entries map[int]domain.WorklogEntry // by row key
	keys    map[string]int              // row keys by worklog id
	seconds int
}

// NewWorklogList creates a list of this week's worklogs.
func NewWorklogList(act *Actions) *WorklogList {
	t := NewTable([]Column{
		{Title: "DATE", Max: 10}, {Title: "START", Max: 5}, {Title: "TIME", Max: 5}, {Title: "ITEM", Max: 8},
		{Title: "TYPE", Max: 18}, {Title: "PROJECT", Max: 18}, {Title: "TITLE", Flex: true}, {Title: "COMMENT", Flex: true},
	})
	t.SetFuzzy()
	t.SetEmptyText("Loading…")
	return &WorklogList{id: nextID(), act: act, frame: "this week", table: t, keys: map[string]int{}}
}

func (l *WorklogList) Init() tea.Cmd {
	return Busy("opening worklogs", func() tea.Msg {
		store, err := l.act.Worklogs.Open()
		return worklogsOpenedMsg{screen: l.id, store: store, err: err}
	})
}

func (l *WorklogList) Capturing() bool  { return l.table.Filtering() }
func (l *WorklogList) SetSize(w, h int) { l.table.SetSize(w, h) }
func (l *WorklogList) View() string     { return l.table.View() }

// Title says what the list shows, how much time that is, and when it was read.
func (l *WorklogList) Title() string {
	parts := []string{"Worklogs", string(l.frame)}
	if l.project != "" {
		parts = append(parts, l.project)
	}
	read := l.view.Read
	if !read.IsZero() || len(l.view.Entries) > 0 {
		parts = append(parts, domain.FormatWorklogLength(l.seconds))
	}
	switch {
	case read.IsZero() && len(l.view.Entries) == 0:
	case read.IsZero() || l.view.Note != "":
		parts = append(parts, "incomplete")
	case read.Format(time.DateOnly) == l.store.Now().Format(time.DateOnly):
		parts = append(parts, "updated "+read.Format("15:04"))
	default:
		parts = append(parts, "updated "+read.Format("2006-01-02 15:04"))
	}
	return strings.Join(parts, " · ")
}

func (l *WorklogList) Help() []key.Binding {
	table := l.table.Help()
	table = slices.DeleteFunc(table, func(b key.Binding) bool { return b.Help().Key == keyFilter.Help().Key })
	return append([]key.Binding{keyFuzzyFilter, keyTimeframe, keyProject, keyNewWorklog, keyDuplicate, keyChange, keyDelete,
		keyItemType, keyCollectionType, keyOpen, keyRefresh}, table...)
}

// refresh reads the worklogs of the timeframe. Without force it leaves out what was read already.
func (l *WorklogList) refresh(force bool) tea.Cmd {
	store := l.store
	from, to := l.frame.Range(store.Now())
	return Busy("reading worklogs", func() tea.Msg {
		note, err := store.Refresh(context.Background(), from, to, force)
		changed := func() tea.Msg { return worklogsChangedMsg{err} }
		if err != nil {
			return CmdMsg{tea.Batch(changed, StatusErr(err))}
		}
		if note = cmp.Or(note, store.Entries(from, to).Note); note != "" {
			return CmdMsg{tea.Batch(changed, Status("note: "+note))}
		}
		return changed()
	})
}

// show fills the table from what the store knows now.
func (l *WorklogList) show() {
	from, to := l.frame.Range(l.store.Now())
	l.view = l.store.Entries(from, to)
	l.entries, l.seconds = map[int]domain.WorklogEntry{}, 0
	var rows []Row
	for _, e := range l.view.Entries {
		if l.project != "" && e.Project != l.project {
			continue
		}
		k, ok := l.keys[e.ID]
		if !ok {
			k = len(l.keys)
			l.keys[e.ID] = k
		}
		l.entries[k] = e
		l.seconds += e.Seconds
		rows = append(rows, worklogRow(k, e))
	}
	switch {
	case !l.view.Read.IsZero() && l.project != "":
		l.table.SetEmptyText(fmt.Sprintf("No worklogs %s in %s.", l.frame, l.project))
	case !l.view.Read.IsZero():
		l.table.SetEmptyText(fmt.Sprintf("No worklogs %s.", l.frame))
	default:
		l.table.SetEmptyText("Loading…")
	}
	l.table.SetRows(rows)
}

func worklogRow(k int, e domain.WorklogEntry) Row {
	item := ""
	if e.WorkItemID != 0 {
		item = strconv.Itoa(e.WorkItemID)
	}
	comment := strings.Join(strings.Fields(e.Comment), " ") // can have line breaks
	return Row{
		Key: k,
		Cells: []string{e.Start.Format(time.DateOnly), e.Start.Format("15:04"), domain.FormatWorklogLength(e.Seconds),
			ui.OrDash(item), ui.OrDash(e.Type), ui.OrDash(e.Project), ui.OrDash(e.Title), comment},
		Styles: []lipgloss.Style{ui.Muted, ui.Muted, ui.Bold, ui.ID, ui.Accent, ui.Muted, {}, {}},
		Search: item + " " + e.Title + " " + comment,
	}
}

func (l *WorklogList) selected() (domain.WorklogEntry, bool) {
	r, ok := l.table.Selected()
	if !ok {
		return domain.WorklogEntry{}, false
	}
	e, ok := l.entries[r.Key]
	return e, ok
}

// filter changes what the list shows.
func (l *WorklogList) filter(frame domain.Timeframe, project string) tea.Cmd {
	return func() tea.Msg { return worklogsFilterMsg{screen: l.id, frame: frame, project: project} }
}

func (l *WorklogList) pickTimeframe() tea.Cmd {
	names := make([]string, len(domain.Timeframes))
	for i, f := range domain.Timeframes {
		names[i] = string(f)
	}
	return Push(NewChoice("Timeframe", names, string(l.frame), func(name string) tea.Cmd {
		return l.filter(domain.Timeframe(name), l.project)
	}))
}

func (l *WorklogList) pickProject() tea.Cmd {
	const all = "All projects"
	var names []string
	if l.project != "" {
		names = append(names, l.project)
	}
	for _, e := range l.view.Entries {
		if e.Project != "" {
			names = append(names, e.Project)
		}
	}
	slices.Sort(names)
	names = append([]string{all}, slices.Compact(names)...)
	return Push(NewChoice("Project", names, cmp.Or(l.project, all), func(name string) tea.Cmd {
		if name == all {
			name = ""
		}
		return l.filter(l.frame, name)
	}))
}

func (l *WorklogList) Update(msg tea.Msg) (Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case worklogsOpenedMsg:
		if msg.screen != l.id {
			return l, nil
		}
		if msg.err != nil {
			l.table.SetEmptyText("Failed to load.")
			return l, StatusErr(msg.err)
		}
		l.store = msg.store
		l.show()
		return l, l.refresh(true)
	case worklogsFilterMsg:
		if msg.screen != l.id {
			return l, nil
		}
		l.frame, l.project = msg.frame, msg.project
		l.show()
		return l, l.refresh(false)
	case worklogsChangedMsg:
		if l.store == nil {
			return l, nil
		}
		l.show()
		if msg.err != nil && l.view.Read.IsZero() {
			l.table.SetEmptyText("Failed to load.")
		}
		return l, nil
	case tea.KeyPressMsg:
		if l.table.Filtering() {
			break
		}
		if cmd, ok := l.key(msg); ok {
			return l, cmd
		}
	}
	var cmd tea.Cmd
	l.table, cmd = l.table.Update(msg)
	return l, cmd
}

// key runs the action of a key. ok is false for a key of the table.
func (l *WorklogList) key(msg tea.KeyPressMsg) (cmd tea.Cmd, ok bool) {
	switch {
	case l.store == nil:
		if key.Matches(msg, keyRefresh) {
			return l.Init(), true
		}
		return nil, false
	case key.Matches(msg, keyRefresh):
		store := l.store
		return tea.Sequence(func() tea.Msg { store.ForgetTypes(); return nil }, l.refresh(true)), true
	case key.Matches(msg, keyTimeframe):
		return l.pickTimeframe(), true
	case key.Matches(msg, keyProject):
		return l.pickProject(), true
	case key.Matches(msg, keyNewWorklog):
		return Push(newWorklogItemPicker(l.act, l.store, domain.Worklog{})), true
	case key.Matches(msg, keyCollectionType):
		return l.act.pickDefaultType(0), true
	}
	e, selected := l.selected()
	if !selected {
		return nil, false
	}
	switch {
	case key.Matches(msg, keyDuplicate):
		if e.WorkItemID == 0 {
			return Push(newWorklogItemPicker(l.act, l.store, e.Worklog)), true
		}
		return l.act.logTime(e.Title, e.Worklog), true
	case key.Matches(msg, keyChange):
		return l.act.changeWorklog(e), true
	case key.Matches(msg, keyDelete):
		return l.act.deleteWorklog(e), true
	case key.Matches(msg, keyItemType):
		if e.WorkItemID == 0 {
			return StatusErr(errNoWorklogItem), true
		}
		return l.act.pickDefaultType(e.WorkItemID), true
	case key.Matches(msg, keyOpen):
		if e.URL == "" {
			return StatusErr(errNoWorklogItem), true
		}
		return openURL(l.act.Open, e.URL), true
	}
	return nil, false
}

// worklogKeys returns the keys to show in a screen's help: none while worklogs are off.
func (a *Actions) worklogKeys(keys ...key.Binding) []key.Binding {
	if a.Worklogs == nil {
		return nil
	}
	return keys
}

// worklogsScreen opens the list of worklogs.
func (a *Actions) worklogsScreen() tea.Cmd {
	if a.Worklogs == nil {
		return nil
	}
	return Push(NewWorklogList(a))
}

// logTimeOn opens the form for logging time on a work item.
func (a *Actions) logTimeOn(w domain.WorkItem) tea.Cmd {
	return a.logTime(w.Title, domain.Worklog{WorkItemID: w.ID})
}

// logTime opens the form for logging time, filled in from the worklog like: its work item, called
// title, and whatever else it has.
func (a *Actions) logTime(title string, like domain.Worklog) tea.Cmd {
	if a.Worklogs == nil {
		return nil
	}
	return Busy("reading worklog types", func() tea.Msg {
		form, err := a.worklogForm(title, like)
		if err != nil {
			return StatusMsg{Text: err.Error(), Err: true}
		}
		return CmdMsg{Push(form)}
	})
}

// worklogForm creates the form for logging time; see logTime. It reads the types, so it runs in
// the background.
func (a *Actions) worklogForm(title string, like domain.Worklog) (*WorklogForm, error) {
	store, err := a.Worklogs.Open()
	if err != nil {
		return nil, err
	}
	types, err := store.Types(context.Background())
	if err != nil {
		return nil, err
	}
	return newWorklogForm(store, title, like, types, a.Worklogs.Defaults().For(like.WorkItemID)), nil
}

// checkWorklog reads a worklog again before something is done to it. Unless ok, msg says why
// nothing can be.
func (a *Actions) checkWorklog(id string) (store *ado.WorklogStore, w domain.Worklog, msg tea.Msg, ok bool) {
	store, err := a.Worklogs.Open()
	if err == nil {
		w, err = store.Check(context.Background(), id)
	}
	if errors.Is(err, ado.ErrNoWorklog) {
		return nil, w, CmdMsg{tea.Batch(func() tea.Msg { return worklogsChangedMsg{} }, StatusErr(errWorklogNotFound))}, false
	}
	if err != nil {
		return nil, w, StatusMsg{Text: err.Error(), Err: true}, false
	}
	return store, w, nil, true
}

// changeWorklog opens the form for changing a worklog.
func (a *Actions) changeWorklog(e domain.WorklogEntry) tea.Cmd {
	return Busy("reading the worklog", func() tea.Msg {
		store, w, msg, ok := a.checkWorklog(e.ID)
		if !ok {
			return msg
		}
		types, err := store.Types(context.Background())
		if err != nil {
			return StatusMsg{Text: err.Error(), Err: true}
		}
		return CmdMsg{tea.Batch(func() tea.Msg { return worklogsChangedMsg{} }, Push(newWorklogChange(store, e.Title, w, types)))}
	})
}

// deleteWorklog removes a worklog, after asking.
func (a *Actions) deleteWorklog(e domain.WorklogEntry) tea.Cmd {
	return Busy("reading the worklog", func() tea.Msg {
		store, w, msg, ok := a.checkWorklog(e.ID)
		if !ok {
			return msg
		}
		detail := w.Describe()
		if e.Title != "" {
			detail += "\n" + e.Title
		}
		if w.Comment != "" {
			detail += "\n" + strings.Join(clampLines(w.Comment, 100, 3), "\n")
		}
		ask := NewQuestion("Delete worklog", "Delete this worklog?", detail, "Delete", func() tea.Cmd {
			return Busy("deleting the worklog", func() tea.Msg {
				if err := store.Delete(context.Background(), w.ID); err != nil {
					return StatusMsg{Text: err.Error(), Err: true}
				}
				return CmdMsg{tea.Batch(func() tea.Msg { return worklogsChangedMsg{} }, Status("deleted "+w.Describe()))}
			})
		})
		return CmdMsg{tea.Batch(func() tea.Msg { return worklogsChangedMsg{} }, Push(ask))}
	})
}

// pickDefaultType asks which worklog type to offer first for a work item, or with item 0 for the
// collection, and saves it.
func (a *Actions) pickDefaultType(item int) tea.Cmd {
	what := fmt.Sprintf("Default type of #%d", item)
	if item == 0 {
		what = "Default type of the collection"
	}
	return Busy("reading worklog types", func() tea.Msg {
		store, err := a.Worklogs.Open()
		if err != nil {
			return StatusMsg{Text: err.Error(), Err: true}
		}
		types, err := store.Types(context.Background())
		if err != nil {
			return StatusMsg{Text: err.Error(), Err: true}
		}
		if len(types) == 0 {
			return StatusMsg{Text: "7pace has no worklog types", Err: true}
		}
		const none = "No default"
		names := []string{none}
		for _, t := range types {
			names = append(names, t.Name)
		}
		defaults := a.Worklogs.Defaults()
		current := defaults.Type
		if item != 0 {
			current = defaults.Items[item]
		}
		current = cmp.Or(domain.DefaultWorklogType(types, current).Name, none)
		return CmdMsg{Push(NewChoice(what, names, current, func(name string) tea.Cmd {
			return Busy("saving", func() tea.Msg {
				value := name
				if name == none {
					value = ""
				}
				if err := a.Worklogs.SetDefault(item, value); err != nil {
					return StatusMsg{Text: err.Error(), Err: true}
				}
				return StatusMsg{Text: what + ": " + name}
			})
		}))}
	})
}

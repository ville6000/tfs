package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/ville6000/tfs/internal/ado"
	"github.com/ville6000/tfs/internal/domain"
	"github.com/ville6000/tfs/internal/ui"
)

var (
	keyPickItem         = key.NewBinding(key.WithKeys("enter", "tab"), key.WithHelp("enter", "choose"))
	keySearchCollection = key.NewBinding(key.WithKeys("ctrl+f"), key.WithHelp("ctrl+f", "search the whole collection"))
	errNoSearchText     = errors.New("type a number, or words of a title, to search for")
)

// WorklogItemPicker lists the work items time was logged on before, and the user's own. The form
// for logging time opens on the one that is chosen. What is typed searches the list, and the
// whole collection when asked to.
type WorklogItemPicker struct {
	id        int64
	act       *Actions
	store     *ado.WorklogStore
	like      domain.Worklog // what the form is filled in from
	items     []domain.WorkItem
	found     map[int]string // what the collection was searched for, by the items that gave
	table     Table
	loading   bool         // the user's own items are not here yet
	searching string       // what the collection is searched for now
	sure      bool         // the highlighted item is meant, though another number was typed
	opening   bool         // the form is on its way
	form      *WorklogForm // the one that was opened last
}

// worklogItemsMsg brings work items to the list that asked for them: those that a search for text
// found, or without one, the user's own.
type worklogItemsMsg struct {
	screen int64
	text   string
	items  []domain.WorkItem
	err    error
}

// worklogFormMsg brings the form to the list that its work item was chosen in.
type worklogFormMsg struct {
	screen int64
	form   *WorklogForm
	err    error
}

func newWorklogItemPicker(act *Actions, store *ado.WorklogStore, like domain.Worklog) *WorklogItemPicker {
	t := NewTable([]Column{{Title: "PROJECT", Max: 18}, {Title: "ID", Max: 8}, {Title: "TITLE", Flex: true}})
	t.SetFuzzy()
	t.StartFilter()
	p := &WorklogItemPicker{id: nextID(), act: act, store: store, like: like, found: map[int]string{}, table: t, loading: true}
	p.addRecent()
	return p
}

func (p *WorklogItemPicker) Init() tea.Cmd {
	return Busy("reading your work items", func() tea.Msg {
		items, err := p.act.Client.MyOpenWorkItems(context.Background())
		return worklogItemsMsg{screen: p.id, items: items, err: err}
	})
}

func (p *WorklogItemPicker) Title() string    { return "Log time" }
func (p *WorklogItemPicker) Capturing() bool  { return true }
func (p *WorklogItemPicker) SetSize(w, h int) { p.table.SetSize(w, h-2) }

func (p *WorklogItemPicker) Help() []key.Binding {
	return []key.Binding{keyPickItem, keySearchCollection, keyCancel}
}

func (p *WorklogItemPicker) View() string {
	line := "Work item"
	if p.like.ID == "" {
		line = "1/5  " + line // the form asks for the rest in steps
	}
	t := p.table
	switch {
	case p.searching != "":
		t.SetEmptyText("Searching…")
	case p.text() != "":
		t.SetEmptyText("Nothing here matches; enter searches the whole collection.")
	case p.loading:
		t.SetEmptyText("Loading…")
	default:
		t.SetEmptyText("Type a number, or words of a title, and press enter to search.")
	}
	return line + "\n\n" + t.View()
}

// text returns what was typed.
func (p *WorklogItemPicker) text() string { return strings.TrimSpace(p.table.filter.Value()) }

// show fills the table from the items.
func (p *WorklogItemPicker) show() {
	rows := make([]Row, len(p.items))
	for i, w := range p.items {
		rows[i] = Row{
			Key:    w.ID,
			Cells:  []string{ui.OrDash(w.Project), strconv.Itoa(w.ID), w.Title},
			Styles: []lipgloss.Style{ui.Muted, ui.ID, {}},
			// The server can find more than the letters typed, such as those without accents.
			Search: fmt.Sprintf("#%d %s %s %s", w.ID, w.Title, w.Project, p.found[w.ID]),
		}
	}
	p.table.SetRows(rows)
}

func hasItem(items []domain.WorkItem, id int) bool {
	return slices.ContainsFunc(items, func(w domain.WorkItem) bool { return w.ID == id })
}

// number returns the work item number that was typed, or 0 when it was something else.
func (p *WorklogItemPicker) number() int {
	id, _ := strconv.Atoi(strings.TrimPrefix(p.text(), "#"))
	return id
}

// selectNumber selects the item whose number was typed, when it is one of items. Without this it
// could be below others that have the same digits in their number or title.
func (p *WorklogItemPicker) selectNumber(items []domain.WorkItem) {
	if id := p.number(); hasItem(items, id) {
		p.table.Select(id)
	}
}

// without returns the items that are not in others.
func without(items, others []domain.WorkItem) []domain.WorkItem {
	return slices.DeleteFunc(slices.Clone(items), func(w domain.WorkItem) bool { return hasItem(others, w.ID) })
}

// addRecent puts the items that time was logged on above the others.
func (p *WorklogItemPicker) addRecent() {
	recent := p.store.RecentItems()
	added := without(recent, p.items)
	p.items = slices.Concat(recent, without(p.items, recent))
	p.show()
	p.selectNumber(added)
}

// add puts the user's own items below the others, and those that were searched for above them.
func (p *WorklogItemPicker) add(text string, items []domain.WorkItem) {
	if text == "" {
		items = without(items, p.items)
		p.items = append(p.items, items...)
		p.show()
		p.selectNumber(items)
		return
	}
	p.items = slices.Concat(items, without(p.items, items))
	for _, w := range items {
		p.found[w.ID] += " " + text
	}
	p.show()
	if p.text() == text {
		p.table.Select(items[0].ID)
	}
}

// search looks for what was typed in the whole collection.
func (p *WorklogItemPicker) search() tea.Cmd {
	text := p.text()
	switch text {
	case "":
		return StatusErr(errNoSearchText)
	case p.searching:
		return nil
	}
	p.searching = text
	return Busy("searching the collection", func() tea.Msg {
		items, err := p.act.Client.SearchWorkItems(context.Background(), text)
		return worklogItemsMsg{screen: p.id, text: text, items: items, err: err}
	})
}

// open opens the form for logging time on the item with the id.
func (p *WorklogItemPicker) open(id int) tea.Cmd {
	if p.opening {
		return nil
	}
	p.opening = true
	title := p.items[slices.IndexFunc(p.items, func(w domain.WorkItem) bool { return w.ID == id })].Title
	like := p.like
	like.WorkItemID = id
	return Busy("reading worklog types", func() tea.Msg {
		form, err := p.act.worklogForm(title, like)
		return worklogFormMsg{screen: p.id, form: form, err: err}
	})
}

func (p *WorklogItemPicker) Update(msg tea.Msg) (Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case worklogItemsMsg:
		if msg.screen != p.id {
			return p, nil
		}
		switch msg.text {
		case "":
			p.loading = false
		case p.searching:
			p.searching = ""
		}
		if msg.err != nil {
			return p, StatusErr(msg.err)
		}
		if msg.text != "" && msg.text == p.text() {
			p.sure = true // all there is for it is listed now
		}
		if msg.text != "" && len(msg.items) == 0 {
			return p, StatusErr(fmt.Errorf("no work item has the number or title %q", msg.text))
		}
		p.add(msg.text, msg.items)
		return p, nil
	case worklogsChangedMsg:
		p.addRecent() // the list can be opened before the worklogs were ever read
		return p, nil
	case worklogFormMsg:
		if msg.screen != p.id {
			return p, nil
		}
		p.opening = false
		if msg.err != nil {
			return p, StatusErr(msg.err)
		}
		msg.form.picked = true
		if p.form != nil {
			msg.form.keep(p.form)
		}
		p.form = msg.form
		return p, Push(msg.form)
	case worklogSentMsg:
		if p.form != nil && msg.form == p.form.id && msg.err == nil {
			return p, Pop() // the form closes, and there is nothing left to choose
		}
		return p, nil
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, keyCancel):
			return p, Pop()
		case key.Matches(msg, keySearchCollection):
			return p, p.search()
		case key.Matches(msg, keyPickItem):
			row, ok := p.table.Selected()
			if !ok || p.number() > 0 && row.Key != p.number() && !p.sure {
				return p, p.search()
			}
			return p, p.open(row.Key)
		case key.Matches(msg, keyFilterMove):
			p.sure = true
		}
	}
	before := p.table.filter.Value()
	var cmd tea.Cmd
	p.table, cmd = p.table.Update(msg)
	if p.table.filter.Value() != before {
		p.sure = false
		p.selectNumber(p.items)
	}
	return p, cmd
}

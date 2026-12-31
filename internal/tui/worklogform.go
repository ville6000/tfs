package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ville6000/tfs/internal/ado"
	"github.com/ville6000/tfs/internal/domain"
	"github.com/ville6000/tfs/internal/ui"
)

// WorklogForm logs time on a work item, or changes time that was logged. New time is asked for
// step by step; what is duplicated or changed is filled in already, so all of it is one step. The
// form stays open while the worklog is sent, and reopens with the values entered when 7pace
// refuses it.
type WorklogForm struct {
	id         int64
	store      *ado.WorklogStore
	title      string         // of the work item
	like       domain.Worklog // what the form was filled in from
	change     bool           // like is changed, instead of a new one made
	types      []huh.Option[string]
	step       int       // the step on screen, from 0
	last       bool      // it is the last one
	picked     bool      // the work item was chosen in a list under the form, as a step before these
	form       *huh.Form // of the step on screen
	width      int
	height     int
	submitting bool
	err        error // why the last try failed

	day     string
	at      string
	length  string
	typeID  string
	comment string
	// What length and comment were at first. While they still are, those of like count: the form
	// shows no seconds, and spaces for a tab.
	firstLength  string
	firstComment string
}

// newWorklogForm creates the form for logging time today, filled in from the worklog like.
// defaults are the names of the types to offer first, after the one of like.
func newWorklogForm(store *ado.WorklogStore, title string, like domain.Worklog, types []domain.WorklogType, defaults []string) *WorklogForm {
	f := &WorklogForm{store: store, title: title, like: like, day: "today", types: worklogTypeOptions(types)}
	if !like.Start.IsZero() {
		f.at = like.Start.Format("15:04")
	}
	f.typeID = domain.DefaultWorklogType(types, append([]string{like.TypeID, like.Type}, defaults...)...).ID
	return f.init()
}

// newWorklogChange creates the form for changing the length, type and comment of w.
func newWorklogChange(store *ado.WorklogStore, title string, w domain.Worklog, types []domain.WorklogType) *WorklogForm {
	f := &WorklogForm{store: store, title: title, like: w, change: true, types: worklogTypeOptions(types)}
	f.typeID = domain.DefaultWorklogType(types, w.TypeID).ID
	if f.typeID == "" && len(f.types) > 0 {
		// It has no type, or one that can no longer be chosen. It can stay that way.
		name := w.Type
		if name == "" {
			name = "(no type)"
		}
		f.typeID = w.TypeID
		f.types = append([]huh.Option[string]{huh.NewOption(name, w.TypeID)}, f.types...)
	}
	return f.init()
}

func worklogTypeOptions(types []domain.WorklogType) []huh.Option[string] {
	options := make([]huh.Option[string], len(types))
	for i, t := range types {
		options[i] = huh.NewOption(t.Name, t.ID)
	}
	return options
}

func (f *WorklogForm) init() *WorklogForm {
	f.id = nextID()
	if f.like.Seconds > 0 {
		f.length = domain.FormatWorklogLength(f.like.Seconds)
	}
	area := textarea.New()
	area.SetValue(f.like.Comment)
	f.comment = area.Value()
	f.firstLength, f.firstComment = f.length, f.comment
	f.form = f.newForm()
	return f
}

// inSteps reports whether the form asks for one thing after another.
func (f *WorklogForm) inSteps() bool { return !f.change && f.like.ID == "" }

// steps returns the fields of every step, over f's values.
func (f *WorklogForm) steps() [][]huh.Field {
	length := []huh.Field{huh.NewInput().Title("Length").Description("Like 45m, 1h30m, 1.5h or 1:30").Value(&f.length).Validate(func(string) error {
		_, err := f.seconds()
		return err
	})}
	var typ []huh.Field
	if len(f.types) > 0 {
		rows := 5
		if f.inSteps() {
			rows = 10
		}
		typ = []huh.Field{huh.NewSelect[string]().Title("Type of work").Options(f.types...).Height(min(len(f.types), rows) + 1).Value(&f.typeID)}
	}
	comment := []huh.Field{huh.NewText().Title("Description").Description("What you did (optional)").Lines(3).Value(&f.comment)}
	start := []huh.Field{
		huh.NewInput().Title("Day").Description("today, yesterday or YYYY-MM-DD").Value(&f.day).Validate(func(s string) error {
			_, err := domain.WorklogStart(strings.TrimSpace(s), "", time.Minute, f.store.Now())
			return err
		}),
		huh.NewInput().Title("Start").Description("Like 09:30. Empty: ended just now, or 12:00 on another day").Value(&f.at).Validate(func(s string) error {
			_, err := domain.WorklogStart("", strings.TrimSpace(s), time.Minute, f.store.Now())
			return err
		}),
	}
	switch {
	case f.change:
		return [][]huh.Field{slices.Concat(length, typ, comment)}
	case !f.inSteps():
		return [][]huh.Field{slices.Concat(length, typ, comment, start)}
	case typ == nil:
		return [][]huh.Field{length, comment, start}
	}
	return [][]huh.Field{typ, length, comment, start}
}

// newForm builds the form of the step on screen, so a rebuilt form shows what was entered.
func (f *WorklogForm) newForm() *huh.Form {
	steps := f.steps()
	f.last = f.step == len(steps)-1
	keys := huh.NewDefaultKeyMap()
	if !f.last {
		for _, b := range []*key.Binding{&keys.Select.Submit, &keys.Input.Submit, &keys.Text.Submit} {
			b.SetHelp("enter", "next")
		}
	}
	form := huh.NewForm(huh.NewGroup(steps[f.step]...)).WithTheme(huh.ThemeFunc(huh.ThemeCharm)).WithKeyMap(keys).WithShowHelp(true)
	form.SubmitCmd = func() tea.Msg { return worklogSubmitMsg{f.id} }
	form.CancelCmd = Pop()
	return form
}

// worklogSubmitMsg tells the form with id form that the step on screen was filled in to the end.
type worklogSubmitMsg struct{ form int64 }

// worklogSentMsg tells the form with id form how saving went. A worklog that may have been saved
// counts as saved, since sending it again could log the time twice.
type worklogSentMsg struct {
	form int64
	err  error
}

// seconds returns the length entered.
func (f *WorklogForm) seconds() (int, error) {
	if f.length != "" && f.length == f.firstLength {
		return f.like.Seconds, nil
	}
	d, err := domain.ParseWorklogLength(f.length)
	return int(d.Seconds()), err
}

// worklog returns the worklog entered.
func (f *WorklogForm) worklog() (domain.Worklog, error) {
	w := f.like
	var err error
	if w.Seconds, err = f.seconds(); err != nil {
		return w, err
	}
	w.TypeID = f.typeID
	if f.comment != f.firstComment {
		w.Comment = strings.TrimSpace(f.comment)
	}
	if !f.change {
		w.ID = ""
		w.Start, err = domain.WorklogStart(strings.TrimSpace(f.day), strings.TrimSpace(f.at), time.Duration(w.Seconds)*time.Second, f.store.Now())
	}
	return w, err
}

// keep takes over what was entered in old, a form for the same or another work item. The type
// depends on the work item, so it is kept for the same one only.
func (f *WorklogForm) keep(old *WorklogForm) {
	f.length, f.comment, f.day, f.at = old.length, old.comment, old.day, old.at
	if f.like.WorkItemID == old.like.WorkItemID {
		f.typeID = old.typeID
	}
	f.form = f.newForm()
}

// submit sends what was entered.
func (f *WorklogForm) submit() tea.Cmd {
	if types, ok := f.form.GetFocusedField().(*huh.Select[string]); ok {
		// Filtering the types highlights another one without choosing it.
		if id, ok := types.Hovered(); ok {
			f.typeID = id
		}
	}
	w, err := f.worklog()
	if err != nil {
		f.err = err
		f.layout()
		return nil
	}
	f.submitting, f.err = true, nil
	f.layout()
	return Busy("saving", func() tea.Msg {
		ctx := context.Background()
		var saved domain.Worklog
		var err error
		done := "logged "
		if f.change {
			done = "changed to "
			saved, err = f.store.Change(ctx, f.like, w)
		} else {
			saved, err = f.store.Add(ctx, w)
		}
		sent := worklogSentMsg{form: f.id}
		_, maybe := errors.AsType[*ado.MaybeSavedError](err)
		if err != nil && !maybe {
			sent.err = err
			return sent
		}
		status := Status(done + saved.Describe())
		switch {
		case maybe:
			// Show what 7pace has now.
			if _, readErr := f.store.Refresh(ctx, w.Start, w.Start.Add(time.Second), true); readErr != nil {
				err = fmt.Errorf("%w; the list could not be read again", err)
			}
			status = StatusErr(err)
		case f.change && saved == f.like:
			status = Status("nothing changed")
		}
		return CmdMsg{tea.Batch(func() tea.Msg { return sent }, func() tea.Msg { return worklogsChangedMsg{} }, status)}
	})
}

func (f *WorklogForm) Init() tea.Cmd   { return f.form.Init() }
func (f *WorklogForm) Capturing() bool { return true }

func (f *WorklogForm) Title() string {
	switch {
	case f.change:
		return "Change worklog"
	case f.picked:
		return fmt.Sprintf("#%d", f.like.WorkItemID) // below it is "Log time"
	}
	return "Log time"
}

func (f *WorklogForm) Help() []key.Binding {
	switch {
	case f.submitting:
		return nil
	case f.step > 0 || f.picked:
		return []key.Binding{keySubmit, keyBack}
	}
	return []key.Binding{keySubmit, keyCancel}
}

func (f *WorklogForm) SetSize(w, h int) {
	f.width, f.height = w, h
	f.layout()
}

// layout gives the form the height the header leaves. There is an empty line below the header, and
// one above the form's help that huh does not count.
func (f *WorklogForm) layout() {
	f.form = f.form.WithWidth(max(20, f.width-2)).WithHeight(max(5, f.height-len(f.headerLines())-2))
}

// chosen says which step is on screen, out of how many, and what was entered in those before it.
func (f *WorklogForm) chosen(what string) string {
	var values []string // one for each step but the last, which has none after it
	if len(f.types) > 0 {
		i := slices.IndexFunc(f.types, func(o huh.Option[string]) bool { return o.Value == f.typeID })
		values = append(values, f.types[max(0, i)].Key)
	}
	seconds, _ := f.seconds() // valid, or its step is still on screen or to come
	values = append(values, domain.FormatWorklogLength(seconds), strings.Join(strings.Fields(f.comment), " "))
	step, steps := f.step+1, len(values)+1
	if f.picked {
		step, steps = step+1, steps+1
	}
	at, rest := fmt.Sprintf("%d/%d  ", step, steps), ""
	for _, v := range values[:f.step] {
		if v != "" {
			rest += " · " + v
		}
	}
	room := f.width - ansi.StringWidth(at) - ansi.StringWidth(rest) // a long title is cut for the rest
	return at + ansi.Truncate(what, max(30, room), "…") + rest
}

// headerLines says what the time is for, and any error.
func (f *WorklogForm) headerLines() []string {
	what := "No work item"
	if f.like.WorkItemID != 0 {
		what = strings.TrimSpace(ui.ID.Render(fmt.Sprintf("#%d", f.like.WorkItemID)) + " " + f.title)
	}
	switch {
	case f.change:
		what = f.like.Start.Format("2006-01-02 15:04") + "  " + what
	case f.inSteps():
		what = f.chosen(what)
	}
	lines := []string{ansi.Truncate(what, max(20, f.width), "…")}
	if f.err != nil {
		lines = append(lines, styleLines(ui.Danger, clampLines("Not saved: "+f.err.Error(), f.width, 3))...)
	}
	return lines
}

func (f *WorklogForm) View() string {
	header := strings.Join(f.headerLines(), "\n") + "\n\n"
	if f.submitting {
		return header + ui.Muted.Render("Saving…")
	}
	return header + f.form.View()
}

func (f *WorklogForm) Update(msg tea.Msg) (Screen, tea.Cmd) {
	switch msg := msg.(type) {
	case worklogSentMsg:
		if msg.form != f.id {
			return f, nil
		}
		if msg.err == nil {
			return f, Pop()
		}
		f.submitting, f.err = false, msg.err
		return f, f.reopen()
	case worklogSubmitMsg:
		if msg.form != f.id || f.submitting {
			return f, nil
		}
		if !f.last {
			return f, f.move(1)
		}
		if cmd := f.submit(); cmd != nil {
			return f, cmd
		}
		return f, f.reopen() // a completed form takes no more input
	case tea.KeyPressMsg:
		switch {
		case f.submitting:
		case key.Matches(msg, keyCancel) && key.Matches(msg, f.form.KeyBinds()...):
			// It ends the filter of the types.
		case key.Matches(msg, keyCancel) && f.step > 0:
			return f, f.move(-1)
		case key.Matches(msg, keyCancel):
			return f, Pop()
		case key.Matches(msg, keySubmit):
			return f, f.submit()
		}
	}
	if f.submitting {
		return f, nil // the form closes or reopens when the server answers
	}
	m, cmd := f.form.Update(msg)
	if form, ok := m.(*huh.Form); ok {
		f.form = form
	}
	return f, cmd
}

// move shows the step that is by steps further on.
func (f *WorklogForm) move(by int) tea.Cmd {
	f.step, f.err = f.step+by, nil
	return f.reopen()
}

func (f *WorklogForm) reopen() tea.Cmd {
	f.form = f.newForm()
	f.layout()
	return f.form.Init()
}

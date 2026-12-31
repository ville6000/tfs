package tui

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ville6000/tfs/internal/ado"
	"github.com/ville6000/tfs/internal/config"
	"github.com/ville6000/tfs/internal/domain"
)

func TestWorklogAdd(t *testing.T) {
	f, act := startWorklogs(t, sampleWorklogs()...)
	f.defaults = config.WorklogDefaults{Type: "Development", Items: map[int]string{43: "Meeting"}}
	app := openWorklogs(act)

	// The work item is asked for first, so its default type is known.
	keys(app, "n")
	typeKeys(app, "#43")
	keys(app, "enter")
	form := top[*WorklogForm](t, app)
	if form.typeID != fakeTypes[1].ID || form.day != "today" || form.at != "" || form.length != "" || form.comment != "" {
		t.Errorf("form = %+v", form)
	}

	// What cannot be sent is not.
	keys(app, "ctrl+s")
	if top[*WorklogForm](t, app); form.err == nil || len(f.sent()) != 0 {
		t.Errorf("sent without a length; error %v", form.err)
	}
	form.length, form.comment = "45m", " Stand-up "

	// Refused: the form is still there, with everything that was typed.
	f.set(func() { f.refuse = true })
	keys(app, "ctrl+s")
	view := ansi.Strip(app.View().Content)
	if top[*WorklogForm](t, app); len(f.sent()) != 1 || !strings.Contains(view, "Not saved: 7pace") || !strings.Contains(view, "the period is locked") || form.length != "45m" || form.comment != " Stand-up " {
		t.Errorf("length %q, comment %q after a refusal:\n%s", form.length, form.comment, view)
	}

	// ctrl+s twice sends it once.
	f.set(func() { f.refuse = false })
	_, first := app.Update(press("ctrl+s"))
	if _, second := app.Update(press("ctrl+s")); second != nil {
		t.Error("the second ctrl+s does something")
	}
	keys(app, "esc") // too late
	drive(app, first)
	want := `POST {"timeStamp":"2026-12-31T14:15:00","length":2700,"workItemId":43,"comment":"Stand-up","activityTypeId":"` + fakeTypes[1].ID + `"}`
	if sent := f.sent(); !slices.Equal(sent, []string{want}) {
		t.Errorf("sent %q", sent)
	}
	if got := comments(t, app); !strings.HasPrefix(got, "Stand-up, Daily") || app.status != "logged 0:45 of Meeting on #43 at 2026-12-31 14:15" {
		t.Errorf("list %s, status %q", got, app.status)
	}
}

// checkStep checks the top line of the form on top, and that it asks for field alone.
func checkStep(t *testing.T, app *App, line, field string) {
	t.Helper()
	form := top[*WorklogForm](t, app)
	if got := ansi.Strip(form.headerLines()[0]); got != line {
		t.Errorf("top line %q, want %q", got, line)
	}
	view := ansi.Strip(app.View().Content)
	for _, name := range []string{"Type of work", "Length", "Description", "Day"} {
		if strings.Contains(view, name) != (name == field) {
			t.Errorf("want only %s in:\n%s", field, view)
		}
	}
}

func TestWorklogSteps(t *testing.T) {
	f, act := startWorklogs(t, sampleWorklogs()...)
	f.defaults.Type = "Meeting"
	app := openWorklogs(act)
	open := func() { drive(app, act.logTimeOn(domain.WorkItem{ID: 43, Title: "Dailies"})) }
	shown := func(want string) {
		t.Helper()
		if view := ansi.Strip(app.View().Content); !strings.Contains(view, want) {
			t.Errorf("no %q in:\n%s", want, view)
		}
	}
	open()
	checkStep(t, app, "1/4  #43 Dailies", "Type of work")
	shown("enter next")

	// Without a length it cannot be saved. Going on takes the error away.
	keys(app, "ctrl+s")
	checkStep(t, app, "1/4  #43 Dailies", "Type of work")
	if shown("Not saved: invalid length"); len(f.sent()) != 0 {
		t.Error("sent without a length")
	}
	keys(app, "enter")
	checkStep(t, app, "2/4  #43 Dailies · Meeting", "Length")
	if form := top[*WorklogForm](t, app); form.err != nil {
		t.Errorf("error %v", form.err)
	}

	// A wrong value keeps the step, but not from going back. It is still there after that.
	typeKeys(app, "45x")
	keys(app, "enter")
	checkStep(t, app, "2/4  #43 Dailies · Meeting", "Length")
	keys(app, "esc")
	checkStep(t, app, "1/4  #43 Dailies", "Type of work")
	keys(app, "enter")
	shown("45x")
	keys(app, "backspace", "m", "enter")
	checkStep(t, app, "3/4  #43 Dailies · Meeting · 0:45", "Description")
	keys(app, "esc")
	checkStep(t, app, "2/4  #43 Dailies · Meeting", "Length")
	shown("45m")
	keys(app, "enter")
	typeKeys(app, "Stand-up")
	keys(app, "enter")
	checkStep(t, app, "4/4  #43 Dailies · Meeting · 0:45 · Stand-up", "Day")
	shown("Start")

	// Refused: the same step, with everything that was entered.
	f.set(func() { f.refuse = true })
	keys(app, "enter")
	shown("enter submit")
	keys(app, "enter")
	checkStep(t, app, "4/4  #43 Dailies · Meeting · 0:45 · Stand-up", "Day")
	if shown("the period is locked"); len(f.sent()) != 1 {
		t.Error("want one try")
	}
	f.set(func() { f.refuse = false })
	keys(app, "enter", "enter")
	want := `POST {"timeStamp":"2026-12-31T14:15:00","length":2700,"workItemId":43,"comment":"Stand-up","activityTypeId":"` + fakeTypes[1].ID + `"}`
	if sent := f.sent(); !slices.Equal(sent, []string{want}) || !strings.HasPrefix(comments(t, app), "Stand-up, Daily") {
		t.Errorf("sent %q, list %s", sent, comments(t, app))
	}

	// esc closes it from the first step, and ctrl+s saves from any once there is a length.
	open()
	keys(app, "esc")
	top[*WorklogList](t, app)
	open()
	keys(app, "enter")
	typeKeys(app, "1h")
	keys(app, "esc", "ctrl+s")
	if sent := f.sent(); len(sent) != 1 || !strings.Contains(sent[0], `"length":3600`) {
		t.Errorf("sent %q", sent)
	}
	top[*WorklogList](t, app)
}

// While the types are filtered, esc is for the filter, as the help says.
func TestWorklogStepsTypeFilter(t *testing.T) {
	_, act := startWorklogs(t)
	app := openWorklogs(act)
	drive(app, act.logTimeOn(domain.WorkItem{ID: 43, Title: "Dailies"}))
	keys(app, "/", "e", "e", "esc") // set
	top[*WorklogForm](t, app)
	if view := ansi.Strip(app.View().Content); strings.Contains(view, "Development") || !strings.Contains(view, "Meeting") {
		t.Errorf("not filtered:\n%s", view)
	}
	keys(app, "esc") // cleared
	top[*WorklogForm](t, app)
	if view := ansi.Strip(app.View().Content); !strings.Contains(view, "Development") {
		t.Errorf("still filtered:\n%s", view)
	}
	keys(app, "esc")
	top[*WorklogList](t, app)
}

// The type that is highlighted is the one that is saved, also while the types are filtered.
func TestWorklogFilteredType(t *testing.T) {
	f, act := startWorklogs(t, sampleWorklogs()...)
	f.defaults.Type = "Development"
	app := openWorklogs(act)
	drive(app, act.logTimeOn(domain.WorkItem{ID: 43, Title: "Dailies"}))
	keys(app, "enter")
	typeKeys(app, "1h")
	keys(app, "esc", "/", "m", "e", "e", "ctrl+s")
	if sent := f.sent(); len(sent) != 1 || !strings.Contains(sent[0], fakeTypes[1].ID) {
		t.Errorf("sent %q, want Meeting", sent)
	}
	// The same in the single form.
	keys(app, "g", "d", "enter", "/", "d", "e", "v", "esc", "ctrl+s")
	if sent := f.sent(); len(sent) != 1 || !strings.Contains(sent[0], fakeTypes[0].ID) {
		t.Errorf("sent %q, want Development", sent)
	}
}

func TestWorklogStepsTopLine(t *testing.T) {
	_, act := startWorklogs(t)
	store, _ := act.Worklogs.Open()
	// Without types that step is left out.
	form := newWorklogForm(store, strings.Repeat("Päivä ", 50), domain.Worklog{WorkItemID: 43, Seconds: 60, Comment: "Two\nlines"}, nil, nil)
	form.SetSize(80, 21)
	if lines := form.headerLines(); len(lines) != 1 || ansi.StringWidth(lines[0]) > 80 || !strings.HasPrefix(ansi.Strip(lines[0]), "1/3  #43 Päivä") {
		t.Errorf("%q", lines)
	}
	// The title makes room for what was entered.
	form.step = 2
	if line := form.headerLines()[0]; ansi.StringWidth(line) > 80 || !strings.HasPrefix(ansi.Strip(line), "3/3  #43 Päivä Päivä") || !strings.HasSuffix(ansi.Strip(line), "… · 0:01 · Two lines") {
		t.Errorf("%q", line)
	}
	// The list the work item was chosen in counts as a step.
	form.title, form.picked = "Dailies", true
	if got := ansi.Strip(form.headerLines()[0]); got != "4/4  #43 Dailies · 0:01 · Two lines" {
		t.Errorf("%q", got)
	}

	// On its own there is room for more types than in the single form.
	var types []domain.WorklogType
	for i := range 12 {
		types = append(types, domain.WorklogType{ID: strconv.Itoa(i), Name: "Type " + string(rune('A'+i))})
	}
	form = newWorklogForm(store, "Dailies", domain.Worklog{WorkItemID: 43}, types, nil)
	form.SetSize(80, 21)
	form.Init()
	if view := ansi.Strip(form.View()); !strings.Contains(view, "Type J") {
		t.Errorf("view:\n%s", view)
	}
}

// When the reply is lost, the time may have been logged. The form must not offer to do it again.
func TestWorklogAddWithLostReply(t *testing.T) {
	f, act := startWorklogs(t, sampleWorklogs()...)
	app := openWorklogs(act)
	f.set(func() { f.drop = true })
	keys(app, "d")
	top[*WorklogForm](t, app).comment = "Once"
	keys(app, "ctrl+s")
	if sent := f.sent(); len(sent) != 1 || !strings.HasPrefix(comments(t, app), "Once, Daily") && !strings.HasPrefix(comments(t, app), "Daily, Once") {
		t.Errorf("sent %q, list %s", sent, comments(t, app))
	}
	if !app.statusErr || !strings.Contains(app.status, "may have been logged") {
		t.Errorf("status %q", app.status)
	}
}

// A key pressed again before the form is there must not open a second one: that would be filled in
// and sent as well.
func TestWorklogFormOpensOnce(t *testing.T) {
	f, act := startWorklogs(t, sampleWorklogs()...)
	p := runProgram(t, NewApp(NewWorklogList(act)))
	p.wait("the list", func(a *App) bool {
		l, ok := a.top().(*WorklogList)
		return ok && !l.view.Read.IsZero() && len(a.busy) == 0
	})
	open, gate := act.Worklogs.Open, make(chan struct{})
	act.Worklogs.Open = func() (*ado.WorklogStore, error) {
		<-gate
		return open()
	}
	p.Send(press("d"))
	p.Send(press("d"))
	close(gate)
	p.wait("both answers", func(*App) bool { return p.pushes == 2 })

	field := func(a *App) huh.Field {
		if form, ok := a.top().(*WorklogForm); ok && !form.submitting {
			return form.form.GetFocusedField()
		}
		return nil
	}
	for range 5 { // length, type, description, day, start
		var before huh.Field
		p.look(func(a *App) { before = field(a) })
		p.Send(press("enter"))
		p.wait("the next field", func(a *App) bool { return field(a) != before })
	}
	p.wait("the list again", func(a *App) bool { return len(a.stack) == 1 && a.status != "" })
	if sent := f.sent(); len(sent) != 1 {
		t.Errorf("sent %q", sent)
	}
}

func TestWorklogDuplicate(t *testing.T) {
	f, act := startWorklogs(t, sampleWorklogs()...)
	f.defaults.Type = "Meeting"
	app := openWorklogs(act)
	keys(app, "j", "d", "ctrl+s")
	want := `POST {"timeStamp":"2026-12-31T10:00:00","length":5400,"workItemId":42,"comment":"Layout\n\tand colors","activityTypeId":"` + fakeTypes[0].ID + `"}`
	if sent := f.sent(); !slices.Equal(sent, []string{want}) || !strings.HasPrefix(comments(t, app), "Layout and colors, Daily, Layout and colors") {
		t.Errorf("sent %q, list %s", sent, comments(t, app))
	}
	// Another day, from a worklog without a work item and with a type that is gone.
	keys(app, "G", "d")
	if view := screenText(app); !strings.Contains(view, "Work item") || strings.Contains(view, "1/5") {
		t.Errorf("a duplicate has no steps after the work item:\n%s", view)
	}
	typeKeys(app, "42")
	keys(app, "enter")
	form := top[*WorklogForm](t, app)
	if view := screenText(app); form.typeID != fakeTypes[1].ID || !strings.Contains(view, "Travel") || !strings.Contains(view, "0:10") {
		t.Errorf("type %q, want the default, and the rest filled in:\n%s", form.typeID, view)
	}
	form.day, form.at = " yesterday", "08:15 "
	keys(app, "ctrl+s")
	if sent := f.sent(); len(sent) != 1 || !strings.Contains(sent[0], `"timeStamp":"2026-12-30T08:15:00","length":600,"workItemId":42,"comment":"Travel"`) {
		t.Errorf("sent %q", sent)
	}
}

func TestWorklogChange(t *testing.T) {
	logs := sampleWorklogs()
	logs[1].Length = 5423 // from the timer: not whole minutes
	f, act := startWorklogs(t, logs...)
	app := openWorklogs(act)
	keys(app, "j", "e")
	view := ansi.Strip(app.View().Content)
	for _, want := range []string{"2026-12-30 10:00  #42 Status page", "1:30", "Layout", "and colors"} {
		if !strings.Contains(view, want) {
			t.Errorf("missing %q in:\n%s", want, view)
		}
	}
	if strings.Contains(view, "Start") {
		t.Errorf("the time cannot be changed, but is asked for:\n%s", view)
	}
	keys(app, "ctrl+s")
	if sent := f.sent(); len(sent) != 0 || app.status != "nothing changed" {
		t.Errorf("sent %q, status %q", sent, app.status)
	}
	// Only what was changed is.
	keys(app, "enter")
	top[*WorklogForm](t, app).typeID = fakeTypes[1].ID
	keys(app, "ctrl+s")
	if sent := f.sent(); !slices.Equal(sent, []string{`PATCH {"activityTypeId":"` + fakeTypes[1].ID + `","comment":"Layout\n\tand colors","length":5423}`}) {
		t.Errorf("sent %q", sent)
	}
	keys(app, "e")
	form := top[*WorklogForm](t, app)
	form.length, form.comment = "2h", ""
	keys(app, "ctrl+s")
	if sent := f.sent(); !slices.Equal(sent, []string{`PATCH {"comment":"","length":7200}`}) || app.status != "changed to 2:00 of Meeting on #42 at 2026-12-30 10:00" {
		t.Errorf("sent %q, status %q", sent, app.status)
	}
	if row, _ := top[*WorklogList](t, app).table.Selected(); row.Cells[2] != "2:00" || row.Cells[4] != "Meeting" {
		t.Errorf("row %q", row.Cells)
	}

	// Without a type, or with one that is gone, it can be changed and keep that.
	for key, name := range map[string]string{fakeID(3): "(no type)", fakeID(4): "Old type"} {
		l := top[*WorklogList](t, app)
		l.table.cursor = slices.IndexFunc(l.table.rows, func(r Row) bool { return r.Key == l.keys[key] })
		keys(app, "e")
		if view := ansi.Strip(app.View().Content); !strings.Contains(view, name) || !strings.Contains(view, "Development") {
			t.Errorf("no %q in:\n%s", name, view)
		}
		top[*WorklogForm](t, app).length = "3h"
		keys(app, "ctrl+s")
		if sent := f.sent(); len(sent) != 1 || strings.Contains(sent[0], "activityTypeId") || app.statusErr {
			t.Errorf("%s: sent %q, status %q", name, sent, app.status)
		}
	}

	// It was changed or deleted elsewhere since the list was read.
	f.set(func() { f.logs[fakeID(1)].Comment = "Changed elsewhere" })
	keys(app, "g", "e")
	if form := top[*WorklogForm](t, app); form.comment != "Changed elsewhere" {
		t.Errorf("form shows %q", form.comment)
	}
	keys(app, "esc")
	f.set(func() { delete(f.logs, fakeID(1)) })
	keys(app, "e")
	if got := comments(t, app); strings.Contains(got, "Changed elsewhere") || !strings.Contains(app.status, "deleted already") {
		t.Errorf("list %s, status %q", got, app.status)
	}
}

// Filling the form in to its end does the same as ctrl+s.
func TestWorklogFormToTheEnd(t *testing.T) {
	f, act := startWorklogs(t, sampleWorklogs()...)
	app := openWorklogs(act)
	keys(app, "e")
	form := top[*WorklogForm](t, app)
	form.length = "nonsense"
	drive(app, form.form.SubmitCmd)
	if top[*WorklogForm](t, app); form.err == nil || form.submitting || len(f.sent()) != 0 {
		t.Errorf("error %v", form.err)
	}
	form.length = "1:00"
	drive(app, form.form.SubmitCmd)
	if sent := f.sent(); len(sent) != 1 || !strings.Contains(sent[0], `"length":3600`) {
		t.Errorf("sent %q", sent)
	}
	top[*WorklogList](t, app)
}

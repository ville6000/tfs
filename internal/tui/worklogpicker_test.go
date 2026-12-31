package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ville6000/tfs/internal/config"
	"github.com/ville6000/tfs/internal/domain"
)

// checkPicker checks the numbers of the work items listed on top, and of the selected one.
func checkPicker(t *testing.T, app *App, ids []int, selected int) {
	t.Helper()
	p := top[*WorklogItemPicker](t, app)
	var got []int
	for _, r := range p.table.rows {
		got = append(got, r.Key)
	}
	if row, _ := p.table.Selected(); !slices.Equal(got, ids) || row.Key != selected {
		t.Errorf("listed %v with %d selected, want %v with %d; status %q", got, row.Key, ids, selected, app.status)
	}
}

func screenText(app *App) string { return ansi.Strip(app.View().Content) }

func TestWorklogItemPicker(t *testing.T) {
	f, act := startWorklogs(t, sampleWorklogs()...)
	f.mine = []int{1430, 42}
	app := openWorklogs(act)
	// The list needs nothing of 7pace.
	f.set(func() { f.down = true })
	keys(app, "n")
	// First what time was logged on, then what else is assigned to the user.
	checkPicker(t, app, []int{43, 42, 1430}, 43)
	view := screenText(app)
	for _, want := range []string{"› Log time", "1/5  Work item", "PROJECT", "Team", "Dailies", "Release notes", "ctrl+f"} {
		if !strings.Contains(view, want) {
			t.Errorf("no %q in:\n%s", want, view)
		}
	}
	if app.statusErr {
		t.Errorf("status %q", app.status)
	}
	// It takes what is typed as the search at once, also the keys that do something elsewhere.
	typeKeys(app, "dail")
	checkPicker(t, app, []int{43}, 43)
	keys(app, "enter")
	if checkPicker(t, app, []int{43}, 43); !app.statusErr {
		t.Errorf("without types: status %q", app.status)
	}

	f.set(func() { f.down = false })
	keys(app, "enter")
	form := top[*WorklogForm](t, app)
	if got := ansi.Strip(form.headerLines()[0]); got != "2/5  #43 Dailies" || !strings.Contains(screenText(app), "› Log time › #43") {
		t.Errorf("top line %q in:\n%s", got, screenText(app))
	}
	// What is pasted in the form does not end up in the search below it.
	app.Update(tea.PasteMsg{Content: "x"})
	keys(app, "esc")
	checkPicker(t, app, []int{43}, 43)
	if !strings.Contains(screenText(app), "/ dail") {
		t.Errorf("the search is gone:\n%s", screenText(app))
	}
	keys(app, "esc")
	top[*WorklogList](t, app)
}

// The number of an item selects it, though others have it in their number or title too.
func TestWorklogItemPickerNumber(t *testing.T) {
	f, act := startWorklogs(t)
	f.mine = []int{1430, 43}
	app := openWorklogs(act)
	for _, text := range []string{"43", "#43", "43 "} {
		keys(app, "n")
		typeKeys(app, text)
		if text == "#43" { // 1430 only has it with another digit in between
			checkPicker(t, app, []int{43, 1430}, 43)
		} else {
			checkPicker(t, app, []int{1430, 43}, 43)
		}
		keys(app, "esc")
	}
	// Moving is still possible, and tab chooses as well.
	keys(app, "n", "4", "3", "up")
	checkPicker(t, app, []int{1430, 43}, 1430)
	cmd := update(app, press("tab"))
	drive(app, cmd)
	if form := top[*WorklogForm](t, app); form.like.WorkItemID != 1430 {
		t.Errorf("form for #%d", form.like.WorkItemID)
	}
	keys(app, "esc", "esc")

	// It was typed before the item was there.
	store, _ := act.Worklogs.Open()
	p := newWorklogItemPicker(act, store, domain.Worklog{})
	app.Update(PushMsg{p})
	typeKeys(app, "43")
	checkPicker(t, app, nil, 0)
	drive(app, p.Init())
	checkPicker(t, app, []int{1430, 43}, 43)
}

// A whole number means the item that has it, so another that only contains it is not opened for it.
func TestWorklogItemPickerNumberNotListed(t *testing.T) {
	f, act := startWorklogs(t)
	f.mine = []int{1430}
	app := openWorklogs(act)
	keys(app, "n", "4", "3")
	checkPicker(t, app, []int{1430}, 1430)
	keys(app, "enter")
	checkPicker(t, app, []int{43, 1430}, 43)
	keys(app, "enter")
	if form := top[*WorklogForm](t, app); form.like.WorkItemID != 43 {
		t.Errorf("form for #%d", form.like.WorkItemID)
	}
	keys(app, "esc", "esc")

	// It was the start of a longer one: there is no 143, so what is highlighted is meant.
	keys(app, "n", "1", "4", "3", "enter")
	if checkPicker(t, app, []int{1430}, 1430); !app.statusErr {
		t.Errorf("status %q", app.status)
	}
	keys(app, "enter")
	if form := top[*WorklogForm](t, app); form.like.WorkItemID != 1430 {
		t.Errorf("form for #%d", form.like.WorkItemID)
	}
	keys(app, "esc", "esc")

	// The same goes for one that was moved to.
	for _, move := range []string{"down", "pgdown"} {
		keys(app, "n", "1", "4", move, "enter")
		if form := top[*WorklogForm](t, app); form.like.WorkItemID != 1430 {
			t.Errorf("%s: form for #%d", move, form.like.WorkItemID)
		}
		keys(app, "esc", "esc")
	}
}

// Without a cache the list can be there before the worklogs are.
func TestWorklogItemPickerBeforeWorklogs(t *testing.T) {
	open := func() (app *App, read tea.Cmd) {
		f, act := startWorklogs(t, sampleWorklogs()...)
		f.mine = []int{1430, 42}
		list := NewWorklogList(act)
		app = NewApp(list)
		app.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
		store, err := act.Worklogs.Open()
		read = update(app, worklogsOpenedMsg{screen: list.id, store: store, err: err})
		keys(app, "n")
		return app, read
	}
	app, read := open()
	checkPicker(t, app, []int{1430, 42}, 1430)
	drive(app, read)
	// What time was logged on goes first, but what was highlighted stays so.
	checkPicker(t, app, []int{43, 42, 1430}, 1430)

	// Unless it is the one whose number was typed.
	app, read = open()
	typeKeys(app, "43")
	checkPicker(t, app, []int{1430}, 1430)
	drive(app, read)
	checkPicker(t, app, []int{43, 1430}, 43)
}

// A refusal leaves the form open with what was entered, and the list below it.
func TestWorklogItemPickerRefused(t *testing.T) {
	f, act := startWorklogs(t, sampleWorklogs()...)
	app := openWorklogs(act)
	keys(app, "n", "enter", "enter")
	typeKeys(app, "45m")
	f.set(func() { f.refuse = true })
	keys(app, "ctrl+s")
	form := top[*WorklogForm](t, app)
	if form.err == nil || form.length != "45m" || len(f.sent()) != 1 {
		t.Fatalf("error %v, length %q", form.err, form.length)
	}
	// update leaves out what follows when a form shows its fields again, so ask the list itself.
	if _, cmd := app.stack[1].Update(worklogSentMsg{form: form.id, err: form.err}); cmd != nil {
		t.Error("the list closes, though nothing was saved")
	}
	f.set(func() { f.refuse = false })
	keys(app, "ctrl+s")
	if top[*WorklogList](t, app); len(f.sent()) != 1 {
		t.Error("not sent again")
	}
}

// Going back to choose another work item keeps what was entered, as going back does elsewhere.
func TestWorklogItemPickerOther(t *testing.T) {
	f, act := startWorklogs(t, sampleWorklogs()...)
	f.defaults = config.WorklogDefaults{Type: "Development", Items: map[int]string{42: "Meeting"}}
	app := openWorklogs(act)
	keys(app, "n", "enter", "down", "enter") // Meeting on #43
	typeKeys(app, "45m")
	keys(app, "enter")
	typeKeys(app, "Notes")
	keys(app, "enter")
	form := top[*WorklogForm](t, app)
	form.day, form.at = "yesterday", "08:15"
	keys(app, "esc", "esc", "esc", "esc")

	// The same item again: the type is kept as well.
	keys(app, "enter")
	if form := top[*WorklogForm](t, app); form.like.WorkItemID != 43 || form.typeID != fakeTypes[1].ID || form.length != "45m" {
		t.Errorf("#%d, type %q, length %q", form.like.WorkItemID, form.typeID, form.length)
	}
	keys(app, "up", "esc") // Development
	keys(app, "down", "enter")
	form = top[*WorklogForm](t, app)
	if form.like.WorkItemID != 42 || form.typeID != fakeTypes[1].ID {
		t.Errorf("#%d, type %q, want the default of #42", form.like.WorkItemID, form.typeID)
	}
	keys(app, "enter")
	if view := screenText(app); !strings.Contains(view, "45m") {
		t.Errorf("the length is gone:\n%s", view)
	}
	keys(app, "ctrl+s")
	want := `POST {"timeStamp":"2026-12-30T08:15:00","length":2700,"workItemId":42,"comment":"Notes","activityTypeId":"` + fakeTypes[1].ID + `"}`
	if sent := f.sent(); !slices.Equal(sent, []string{want}) {
		t.Errorf("sent %q", sent)
	}
	top[*WorklogList](t, app)
}

func TestWorklogItemPickerSearch(t *testing.T) {
	f, act := startWorklogs(t, sampleWorklogs()...)
	app := openWorklogs(act)
	keys(app, "n")
	asked := len(f.queries)

	// There is nothing to search for yet.
	if keys(app, "ctrl+f"); len(f.queries) != asked || !app.statusErr {
		t.Errorf("queries %q, status %q", f.queries[asked:], app.status)
	}
	// Nothing matches here, so enter searches the collection.
	typeKeys(app, "build")
	checkPicker(t, app, nil, 0)
	if view := screenText(app); !strings.Contains(view, "enter searches the whole collection") {
		t.Errorf("view:\n%s", view)
	}
	keys(app, "enter")
	checkPicker(t, app, []int{57}, 57)
	keys(app, "esc", "n")

	// Something matches, but it is not what was meant.
	typeKeys(app, "dail")
	checkPicker(t, app, []int{43}, 43)
	keys(app, "ctrl+f")
	checkPicker(t, app, []int{57, 43}, 57)
	keys(app, "esc", "n")

	// Nothing is found: the text stays, to be changed.
	typeKeys(app, "zzz")
	keys(app, "enter")
	if checkPicker(t, app, nil, 0); !app.statusErr || !strings.Contains(screenText(app), "/ zzz") {
		t.Errorf("status %q in:\n%s", app.status, screenText(app))
	}
	keys(app, "esc", "n")

	// The server found it for these letters, so it is shown for them.
	typeKeys(app, "paivakirja")
	keys(app, "enter")
	checkPicker(t, app, []int{77}, 77)
	keys(app, "enter")
	if got := ansi.Strip(top[*WorklogForm](t, app).headerLines()[0]); got != "2/5  #77 Päiväkirja" {
		t.Errorf("top line %q", got)
	}
}

func TestWorklogItemPickerOffline(t *testing.T) {
	f, act := startWorklogs(t, sampleWorklogs()...)
	app := openWorklogs(act)
	f.set(func() { f.offline = true })
	keys(app, "n")
	if checkPicker(t, app, []int{43, 42}, 43); !app.statusErr || !strings.Contains(app.status, "down for maintenance") {
		t.Errorf("status %q", app.status)
	}
	typeKeys(app, "build")
	keys(app, "enter")
	if checkPicker(t, app, nil, 0); !app.statusErr || !strings.Contains(app.status, "down for maintenance") {
		t.Errorf("status %q", app.status)
	}
	f.set(func() { f.offline = false })
	keys(app, "enter")
	checkPicker(t, app, []int{57}, 57)
}

func TestWorklogItemPickerTwice(t *testing.T) {
	_, act := startWorklogs(t, sampleWorklogs()...)
	app := openWorklogs(act)
	keys(app, "n")
	first := update(app, press("enter"))
	if second := update(app, press("enter")); second != nil {
		t.Error("the second enter does something")
	}
	drive(app, first)
	top[*WorklogForm](t, app)
	keys(app, "esc")
	checkPicker(t, app, []int{43, 42}, 43)
	// Left while the types are read: no form opens after that.
	first = update(app, press("enter"))
	keys(app, "esc")
	drive(app, first)
	top[*WorklogList](t, app)
}

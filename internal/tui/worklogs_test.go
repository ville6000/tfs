package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ville6000/tfs/internal/ado"
	"github.com/ville6000/tfs/internal/config"
	"github.com/ville6000/tfs/internal/domain"
)

type fakeWorklog struct {
	ID         string  `json:"id"`
	Timestamp  string  `json:"timestamp"`
	Length     int     `json:"length"`
	WorkItemID int     `json:"workItemId"`
	Comment    string  `json:"comment"`
	Type       *idName `json:"activityType"`
}

type idName struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

var fakeTypes = []idName{{"a0000000-0000-4000-8000-000000000001", "Development"}, {"a0000000-0000-4000-8000-000000000002", "Meeting"}}

func fakeType(id string) *idName {
	for _, t := range fakeTypes {
		if t.ID == id {
			return &t
		}
	}
	return nil
}

func fakeID(n int) string { return fmt.Sprintf("%08d-0000-4000-8000-000000000000", n) }

// worklogFake is a 7pace, and an Azure DevOps Server with a few work items, such as #42 Status
// page and #43 Dailies. It is Thursday 2026-12-31, 15:00.
type worklogFake struct {
	mine    []int    // the open work items assigned to the user
	offline bool     // answer queries for work items with an error
	queries []string // those that were asked

	mu       sync.Mutex
	logs     map[string]*fakeWorklog
	writes   []string // such as "POST {…}"
	refuse   bool     // answer writes with an error
	drop     bool     // carry out writes, but lose the reply
	down     bool     // answer nothing
	opened   int      // how often the store, and so the login, was asked for
	openErr  error
	defaults config.WorklogDefaults
}

func (f *worklogFake) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	sent := f.writes
	f.writes = nil
	return sent
}

func (f *worklogFake) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *worklogFake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reply := func(v any) { _ = json.NewEncoder(w).Encode(map[string]any{"data": v}) }
	id := path.Base(r.URL.Path)
	if r.Method != http.MethodGet {
		body, _ := io.ReadAll(r.Body)
		f.writes = append(f.writes, strings.TrimSpace(r.Method+" "+string(body)))
		var in struct {
			TimeStamp, Comment string
			Length, WorkItemID int
			ActivityTypeID     *string
		}
		_ = json.Unmarshal(body, &in)
		if f.refuse {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"message":"the period is locked"}`)
			return
		}
		switch r.Method {
		case http.MethodPost:
			id = fakeID(100 + len(f.logs))
			f.logs[id] = &fakeWorklog{ID: id, Timestamp: in.TimeStamp, Length: in.Length, WorkItemID: in.WorkItemID, Comment: in.Comment, Type: fakeType(*in.ActivityTypeID)}
		case http.MethodPatch:
			f.logs[id].Length, f.logs[id].Comment = in.Length, in.Comment
			if in.ActivityTypeID != nil {
				f.logs[id].Type = fakeType(*in.ActivityTypeID)
			}
		case http.MethodDelete:
			delete(f.logs, id)
		}
		if f.drop {
			panic(http.ErrAbortHandler)
		}
		reply(map[string]string{"id": id})
		return
	}
	switch {
	case f.down:
		w.WriteHeader(http.StatusInternalServerError)
	case strings.HasSuffix(r.URL.Path, "/activityTypes"):
		reply(map[string]any{"activityTypes": fakeTypes})
	case strings.HasSuffix(r.URL.Path, "/workLogs"):
		logs := []*fakeWorklog{}
		for _, l := range f.logs {
			if l.Timestamp > r.URL.Query().Get("FromTimestamp") && l.Timestamp <= r.URL.Query().Get("ToTimestamp") {
				logs = append(logs, l)
			}
		}
		reply(logs)
	default:
		reply(f.logs[id])
	}
}

func (f *worklogFake) serveWorkItems(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	item := func(id int, title, project string) map[string]any {
		return map[string]any{"id": id, "fields": map[string]any{"System.Title": title, "System.TeamProject": project, "System.WorkItemType": "Task", "System.State": "Active"}}
	}
	items := map[string]map[string]any{
		"42": item(42, "Status page", "Web"), "43": item(43, "Dailies", "Team"), "57": item(57, "Daily build report", "Web"),
		"77": item(77, "Päiväkirja", "Team"), "1430": item(1430, "Release notes", "Web"),
	}
	w.Header().Set("Content-Type", "application/json")
	if strings.HasSuffix(r.URL.Path, "/wiql") {
		body, _ := io.ReadAll(r.Body)
		f.queries = append(f.queries, string(body))
		if f.offline {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"message":"down for maintenance"}`)
			return
		}
		ids := f.mine
		if words := contains.FindAllStringSubmatch(string(body), -1); words != nil {
			ids = nil
			for _, id := range []int{1430, 77, 57, 43, 42} { // the newest change first
				title := items[strconv.Itoa(id)]["fields"].(map[string]any)["System.Title"].(string)
				title = strings.ReplaceAll(strings.ToLower(title), "ä", "a") // a server may ignore accents
				if !slices.ContainsFunc(words, func(w []string) bool { return !strings.Contains(title, w[1]) }) {
					ids = append(ids, id)
				}
			}
		}
		found := make([]map[string]int, len(ids))
		for i, id := range ids {
			found[i] = map[string]int{"id": id}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"workItems": found})
		return
	}
	if ids := r.URL.Query().Get("ids"); ids != "" {
		var found []any
		for id := range strings.SplitSeq(ids, ",") {
			if items[id] != nil {
				found = append(found, items[id])
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"value": found})
		return
	}
	one := items[path.Base(r.URL.Path)]
	if one == nil {
		w.WriteHeader(http.StatusNotFound)
		one = map[string]any{"message": "no such work item"}
	}
	_ = json.NewEncoder(w).Encode(one)
}

// contains finds the words that a query looks for in titles.
var contains = regexp.MustCompile(`CONTAINS '([^']*)'`)

// startWorklogs runs a fake with logs, and returns the actions that use it.
func startWorklogs(t *testing.T, logs ...*fakeWorklog) (*worklogFake, *Actions) {
	t.Helper()
	f := &worklogFake{logs: map[string]*fakeWorklog{}}
	for i, l := range logs {
		l.ID = fakeID(i + 1)
		f.logs[l.ID] = l
	}
	sevenPace := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(sevenPace.Close)
	server := httptest.NewServer(http.HandlerFunc(f.serveWorkItems))
	t.Cleanup(server.Close)
	client := ado.New(server.URL+"/Col", "7.0", "x")
	store := ado.NewWorklogStore(ado.NewSevenPace(sevenPace.URL+"/api/Col/rest", `CORP\me`, "x"), client, `CORP\me`, nil, nil)
	store.Now = func() time.Time { return time.Date(2026, 12, 31, 15, 0, 0, 0, time.Local) }
	return f, &Actions{Client: client, Open: func(string) error { return nil }, Worklogs: &Worklogs{
		Open: func() (*ado.WorklogStore, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.opened++
			if f.openErr != nil {
				return nil, f.openErr
			}
			return store, nil
		},
		Defaults: func() config.WorklogDefaults { return f.defaults },
		SetDefault: func(item int, name string) error {
			if item == 0 {
				f.defaults.Type = name
			} else {
				f.defaults.Items = map[int]string{item: name}
			}
			return nil
		},
	}}
}

func sampleWorklogs() []*fakeWorklog {
	return []*fakeWorklog{
		{Timestamp: "2026-12-31T09:00:00", Length: 900, WorkItemID: 43, Comment: "Daily", Type: &fakeTypes[1]},
		{Timestamp: "2026-12-30T10:00:00", Length: 5400, WorkItemID: 42, Comment: "Layout\n\tand colors", Type: &fakeTypes[0]},
		{Timestamp: "2026-12-29T10:00:00", Length: 1800, WorkItemID: 99, Comment: "Secret", Type: nil},
		{Timestamp: "2026-12-28T10:00:00", Length: 600, Comment: "Travel", Type: &idName{"a0000000-0000-4000-8000-000000000009", "Old type"}},
		{Timestamp: "2026-12-22T10:00:00", Length: 3600, WorkItemID: 42, Comment: "Last week", Type: &fakeTypes[0]},
	}
}

// drive runs cmd, and what follows from it, in app as the program would. It leaves out what
// forms do on their own, such as blinking the cursor.
func drive(app *App, cmd tea.Cmd) {
	for _, msg := range collect(cmd) {
		pkg := reflect.TypeOf(msg).PkgPath()
		if !strings.HasSuffix(pkg, "internal/tui") && !strings.HasSuffix(pkg, "huh/v2") {
			continue
		}
		next := update(app, msg)
		if push, ok := msg.(PushMsg); ok {
			switch push.Screen.(type) {
			case *WorklogList, *WorklogItemPicker:
			default:
				continue
			}
		}
		drive(app, next)
	}
}

// update gives msg to app. When a worklog form shows other fields after it, the command only
// starts their cursor, so it is left out: waiting for a blink takes half a second.
func update(app *App, msg tea.Msg) tea.Cmd {
	form, _ := app.top().(*WorklogForm)
	var before *huh.Form
	if form != nil {
		before = form.form
	}
	_, cmd := app.Update(msg)
	if form != nil && app.top() == Screen(form) && form.form != before {
		return nil
	}
	return cmd
}

// keys presses keys. In a form, only those that leave its field do more than change the form.
func keys(app *App, names ...string) {
	for _, name := range names {
		capturing := app.top().Capturing()
		cmd := update(app, press(name))
		if !capturing || slices.Contains([]string{"ctrl+s", "ctrl+f", "esc", "enter"}, name) {
			drive(app, cmd)
		}
	}
}

// program runs an app for real. There messages arrive in an order of their own, and not each with
// all that follows from it, as with drive.
type program struct {
	*tea.Program
	t      *testing.T
	pushes int // how many screens were to be opened
}

// lookMsg runs a function between two messages of a program.
type lookMsg struct {
	fn   func(*App)
	done chan struct{}
}

func runProgram(t *testing.T, app *App) *program {
	t.Helper()
	p := &program{t: t}
	p.Program = tea.NewProgram(app, tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithoutSignalHandler(), tea.WithWindowSize(120, 40),
		tea.WithFilter(func(m tea.Model, msg tea.Msg) tea.Msg {
			switch msg := msg.(type) {
			case lookMsg:
				msg.fn(m.(*App))
				close(msg.done)
				return nil
			case PushMsg:
				p.pushes++
			}
			return msg
		}))
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = p.Run()
	}()
	t.Cleanup(func() {
		p.Kill()
		<-done
	})
	return p
}

func (p *program) look(fn func(*App)) {
	done := make(chan struct{})
	p.Send(lookMsg{fn, done})
	<-done
}

// wait waits until cond is true.
func (p *program) wait(what string, cond func(*App) bool) {
	p.t.Helper()
	ok := false
	for end := time.Now().Add(10 * time.Second); !ok && time.Now().Before(end); time.Sleep(time.Millisecond) {
		p.look(func(a *App) { ok = cond(a) })
	}
	if !ok {
		p.look(func(a *App) { p.t.Errorf("waited in vain for %s:\n%s", what, screenText(a)) })
		p.t.FailNow()
	}
}

func typeKeys(app *App, text string) {
	for _, r := range text {
		keys(app, string(r))
	}
}

// choose picks a value of the choice on top.
func choose(t *testing.T, app *App, value string) {
	t.Helper()
	c := top[*Choice](t, app)
	c.table.cursor = slices.Index(c.values, value)
	if c.table.cursor < 0 {
		t.Fatalf("no %q in %q", value, c.values)
	}
	keys(app, "enter")
}

// top returns the screen on top, which must be an S.
func top[S Screen](t *testing.T, app *App) S {
	t.Helper()
	s, ok := app.top().(S)
	if !ok {
		t.Fatalf("%T is on top, status %q", app.top(), app.status)
	}
	return s
}

func openWorklogs(act *Actions) *App {
	app := NewApp(NewWorklogList(act))
	app.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	drive(app, app.Init())
	return app
}

// comments lists the rows of the list on top by their comments.
func comments(t *testing.T, app *App) string {
	t.Helper()
	var out []string
	for _, r := range top[*WorklogList](t, app).table.rows {
		out = append(out, r.Cells[len(r.Cells)-1])
	}
	return strings.Join(out, ", ")
}

func TestWorklogList(t *testing.T) {
	f, act := startWorklogs(t, sampleWorklogs()...)
	app := openWorklogs(act)
	view := ansi.Strip(app.View().Content)
	for _, want := range []string{
		"Worklogs · this week · 2:25 · updated 15:00",
		"2026-12-31  09:00  0:15  43    Meeting      Team     Dailies",
		"2026-12-30  10:00  1:30  42    Development  Web      Status page",
		"Layout and colors",
		"2026-12-29  10:00  0:30  99    —            —        —", // cannot be read
		"2026-12-28  10:00  0:10  —     Old type     —        —", // has none
	} {
		if !strings.Contains(view, want) {
			t.Errorf("missing %q in:\n%s", want, view)
		}
	}

	// Searching, by number, title and description, but not by what the other columns have.
	for text, want := range map[string]string{"42": "Layout and colors", "stpg": "Layout and colors", "secret": "Secret", "dly": "Daily", "web": "", "2026": ""} {
		keys(app, "/")
		typeKeys(app, text)
		if got := comments(t, app); got != want {
			t.Errorf("%q finds %q, want %q", text, got, want)
		}
		keys(app, "esc")
	}

	// Timeframe and project. The total follows both.
	keys(app, "f")
	choose(t, app, "this month")
	keys(app, "p")
	if c := top[*Choice](t, app); !slices.Equal(c.values, []string{"All projects", "Team", "Web"}) {
		t.Errorf("projects = %q", c.values)
	}
	choose(t, app, "Web")
	if got, title := comments(t, app), app.top().Title(); got != "Layout and colors, Last week" || !strings.HasPrefix(title, "Worklogs · this month · Web · 2:30") {
		t.Errorf("%s: %s", title, got)
	}
	keys(app, "f")
	choose(t, app, "today")
	if view := ansi.Strip(app.View().Content); !strings.Contains(view, "No worklogs today in Web.") {
		t.Errorf("nothing today:\n%s", view)
	}
	keys(app, "p")
	choose(t, app, "All projects")
	if got := comments(t, app); got != "Daily" {
		t.Errorf("today: %s", got)
	}

	// The selection stays on its worklog when others come and go.
	keys(app, "f")
	choose(t, app, "this week")
	keys(app, "j")
	f.set(func() {
		delete(f.logs, fakeID(1))
		f.logs[fakeID(9)] = &fakeWorklog{ID: fakeID(9), Timestamp: "2026-12-31T11:00:00", Length: 60, WorkItemID: 42, Comment: "New"}
	})
	keys(app, "r")
	if e, _ := top[*WorklogList](t, app).selected(); comments(t, app) != "New, Layout and colors, Secret, Travel" || e.ID != fakeID(2) {
		t.Errorf("after a refresh: %s, selected %+v", comments(t, app), e)
	}
}

// What is known shows before the server answers, and stays when it does not.
func TestWorklogListWhileServerIsDown(t *testing.T) {
	f, act := startWorklogs(t, sampleWorklogs()...)
	openWorklogs(act) // fills the store
	f.set(func() { f.down = true })
	l := NewWorklogList(act)
	l.SetSize(160, 40)
	store, _ := act.Worklogs.Open()
	_, refresh := l.Update(worklogsOpenedMsg{screen: l.id, store: store})
	if len(l.table.rows) != 4 || refresh == nil {
		t.Errorf("%d rows before the refresh", len(l.table.rows))
	}
	app := openWorklogs(act)
	if comments(t, app) != "Daily, Layout and colors, Secret, Travel" || !app.statusErr {
		t.Errorf("after a failed refresh: %s, status %q", comments(t, app), app.status)
	}
	// Part of what was asked for is not passed off as all of it.
	keys(app, "f")
	choose(t, app, "this year")
	if title := app.top().Title(); !strings.HasSuffix(title, "incomplete") || !app.statusErr {
		t.Errorf("title %q, status %q", title, app.status)
	}
	keys(app, "f")
	choose(t, app, "last year")
	if view := ansi.Strip(app.View().Content); !strings.Contains(view, "Failed to load.") || strings.Contains(app.top().Title(), "0:00") {
		t.Errorf("nothing known:\n%s", view)
	}
}

// Without a login the list says so, and r tries again.
func TestWorklogListWithoutLogin(t *testing.T) {
	f, act := startWorklogs(t, sampleWorklogs()...)
	f.openErr = errors.New("no 7pace login")
	app := openWorklogs(act)
	if app.status != "no 7pace login" || !strings.Contains(ansi.Strip(app.View().Content), "Failed to load.") {
		t.Errorf("status %q", app.status)
	}
	keys(app, "n", "f", "x", "M") // nothing to do them with
	top[*WorklogList](t, app)
	f.openErr = nil
	keys(app, "r")
	if len(top[*WorklogList](t, app).table.rows) != 4 {
		t.Errorf("status %q after trying again", app.status)
	}
}

func TestWorklogDelete(t *testing.T) {
	f, act := startWorklogs(t, sampleWorklogs()...)
	app := openWorklogs(act)
	keys(app, "j", "x")
	if view := ansi.Strip(app.View().Content); !strings.Contains(view, "1:30 of Development on #42 at 2026-12-30 10:00") || !strings.Contains(view, "Status page") || !strings.Contains(view, "Layout and colors") {
		t.Errorf("question:\n%s", view)
	}
	keys(app, "esc")
	if sent := f.sent(); len(sent) != 0 || len(top[*WorklogList](t, app).table.rows) != 4 {
		t.Errorf("cancelled, but sent %q", sent)
	}
	keys(app, "x", "ctrl+s")
	if sent := f.sent(); !slices.Equal(sent, []string{"DELETE"}) || comments(t, app) != "Daily, Secret, Travel" || app.statusErr {
		t.Errorf("sent %q, left %s, status %q", sent, comments(t, app), app.status)
	}
	// One that is gone already only leaves the list.
	f.set(func() { delete(f.logs, fakeID(1)) })
	keys(app, "g", "x")
	if sent := f.sent(); len(sent) != 0 || comments(t, app) != "Secret, Travel" || !strings.Contains(app.status, "deleted already") {
		t.Errorf("sent %q, left %s, status %q", sent, comments(t, app), app.status)
	}
	// A refused one stays.
	f.set(func() { f.refuse = true })
	keys(app, "x", "ctrl+s")
	if comments(t, app) != "Secret, Travel" || !strings.Contains(app.status, "the period is locked") {
		t.Errorf("left %s, status %q", comments(t, app), app.status)
	}
}

func TestWorklogDefaultTypes(t *testing.T) {
	f, act := startWorklogs(t, sampleWorklogs()...)
	app := openWorklogs(act)
	keys(app, "M")
	if c := top[*Choice](t, app); !slices.Equal(c.values, []string{"No default", "Development", "Meeting"}) || c.table.cursor != 0 {
		t.Errorf("choice %q at %d", c.values, c.table.cursor)
	}
	choose(t, app, "Development")
	keys(app, "m") // on #43
	choose(t, app, "Meeting")
	if want := (config.WorklogDefaults{Type: "Development", Items: map[int]string{43: "Meeting"}}); !reflect.DeepEqual(f.defaults, want) || app.status != "Default type of #43: Meeting" {
		t.Errorf("defaults = %+v, status %q", f.defaults, app.status)
	}
	keys(app, "m")
	if c := top[*Choice](t, app); c.table.cursor != 2 {
		t.Errorf("the default is not preselected: %d", c.table.cursor)
	}
	choose(t, app, "No default")
	if f.defaults.Items[43] != "" {
		t.Errorf("defaults = %+v", f.defaults)
	}
	keys(app, "G", "m")
	if top[*WorklogList](t, app); !app.statusErr {
		t.Errorf("no work item: status %q", app.status)
	}
}

// t and T are there only with 7pace, and nothing asks for the login before they are pressed.
func TestWorklogKeysElsewhere(t *testing.T) {
	item := domain.WorkItem{ID: 42, Type: "Task", State: "Active", Title: "Status page"}
	screens := func(act *Actions) map[string]Screen {
		home := NewHome("Web", act, &Builds{}, &Releases{}, HomeSources{})
		home.feed(homeLoadedMsg{source: sourceWorkItems, items: []domain.WorkItem{item}})
		list := NewWorkItemList("items", act, nil)
		list.Update(workItemsLoadedMsg{screen: list.id, items: []domain.WorkItem{item}})
		detail := NewWorkItemDetail(act, 42)
		detail.Update(detailLoadedMsg{screen: detail.sid, detail: domain.WorkItemDetail{WorkItem: item}})
		tree := NewTreeView("tree", act, nil)
		tree.Update(treeLoadedMsg{screen: tree.id, tree: domain.Tree{Roots: []*domain.TreeNode{{Item: item}}}})
		return map[string]Screen{"home": home, "list": list, "detail": detail, "tree": tree}
	}
	for name, s := range screens(&Actions{Client: ado.New("https://ado.example.com/DefaultCollection", "7.0", "x")}) {
		s.SetSize(100, 20)
		if help := " " + keyNames(s) + " "; strings.Contains(help, " t ") || strings.Contains(help, " T ") {
			t.Errorf("%s shows %q without 7pace", name, help)
		}
		for _, k := range []string{"t", "T"} {
			if _, cmd := s.Update(press(k)); cmd != nil {
				t.Errorf("%s does something on %s without 7pace", name, k)
			}
		}
	}
	f, act := startWorklogs(t)
	f.defaults = config.WorklogDefaults{Type: "Development", Items: map[int]string{42: "Meeting"}}
	for name, s := range screens(act) {
		s.SetSize(100, 20)
		if f.opened != 0 {
			t.Fatalf("%s asked for the login", name)
		}
		if help := " " + keyNames(s) + " "; !strings.Contains(help, " t ") || strings.Contains(help, " T ") != (name == "home") {
			t.Errorf("%s shows %q", name, help)
		}
		_, cmd := s.Update(press("t"))
		form := screenOf[*WorklogForm](t, cmd)
		if form.like.WorkItemID != 42 || form.typeID != fakeTypes[1].ID || !strings.Contains(ansi.Strip(form.View()), "#42 Status page") {
			t.Errorf("%s: form %+v\n%s", name, form.like, ansi.Strip(form.View()))
		}
		f.opened = 0
	}
	_, cmd := screens(act)["home"].Update(press("T"))
	screenOf[*WorklogList](t, cmd)
}

package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ville6000/tfs/internal/ado"
	"github.com/ville6000/tfs/internal/config"
	"github.com/ville6000/tfs/internal/domain"
	"github.com/ville6000/tfs/internal/tui"
)

const (
	worklogID = "3fa85f64-5717-4562-b3fc-2c963f66afa6"
	devTypeID = "5fa85f64-5717-4562-b3fc-2c963f66afa6"
)

// sevenPaceFake is a server with 7pace, one work item (#42) and the worklogs in logs.
type sevenPaceFake struct {
	types    string              // the reply about worklog types
	logs     string              // the worklogs in the list
	dropPost bool                // drop the connection after receiving a new worklog
	posts    chan map[string]any // the new worklogs received
	deleted  []string
	requests int
}

// posted returns the new worklogs received since the last call.
func (f *sevenPaceFake) posted() []map[string]any {
	var posts []map[string]any
	for len(f.posts) > 0 {
		posts = append(posts, <-f.posts)
	}
	return posts
}

// startSevenPace runs f and configures tfs, with a 7pace login, to use it.
func startSevenPace(t *testing.T, f *sevenPaceFake) {
	t.Helper()
	if f.types == "" {
		f.types = `{"enabled":true,"activityTypes":[{"id":"` + devTypeID + `","name":"Development"},{"id":"6fa85f64-5717-4562-b3fc-2c963f66afa6","name":"Code Review"}]}`
	}
	f.posts = make(chan map[string]any, 10)
	const logs = "/api/Col/rest/workLogs"
	saved := `{"id":"` + worklogID + `","timestamp":"2026-12-02T09:30:00","length":5400,"workItemId":42,"comment":"Status","activityType":{"id":"` + devTypeID + `","name":"Development"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests++
		reply := func(data string) { _, _ = io.WriteString(w, `{"data":`+data+`}`) }
		switch path := r.URL.Path; {
		case path == "/Col/_apis/wit/workitems/42":
			_, _ = io.WriteString(w, `{"id":42,"fields":{"System.Title":"Status page","System.WorkItemType":"Task","System.State":"Active"}}`)
		case path == "/api/Col/rest/activityTypes":
			reply(f.types)
		case path == logs && r.Method == http.MethodPost:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.posts <- body
			if f.dropPost {
				panic(http.ErrAbortHandler)
			}
			reply(`{"id":"` + worklogID + `"}`)
		case path == logs:
			reply("[" + f.logs + "]")
		case path == logs+"/"+worklogID && r.Method == http.MethodDelete:
			f.deleted = append(f.deleted, worklogID)
		case path == logs+"/"+worklogID:
			reply(saved)
		case strings.HasPrefix(path, logs+"/"):
			reply("null") // how 7pace says that it has no such worklog
		default:
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `{"message":"not found"}`)
		}
	}))
	t.Cleanup(srv.Close)
	sevenPaceEnv(t, srv.URL, srv.URL+"/api/Col/rest")
	t.Setenv("TFS_7PACE_USER", `CORP\me`)
	t.Setenv("TFS_7PACE_PASSWORD", "hunter2")
	f.requests = 0
}

func TestWorklogTypes(t *testing.T) {
	f := &sevenPaceFake{}
	startSevenPace(t, f)
	if out, err := runCLI(t, "worklog", "types"); err != nil || out != "Development\nCode Review\n" {
		t.Errorf("types: %q, %v", out, err)
	}
	f.types = `{"enabled":false,"activityTypes":[]}`
	if out, errOut, err := runCLIWith(t, nil, "worklog", "types"); err != nil || out != "" || !strings.Contains(errOut, "no worklog types") {
		t.Errorf("turned off: %q, %q, %v", out, errOut, err)
	}
	if out, err := runCLI(t, "worklog", "types", "--json"); err != nil || strings.TrimSpace(out) != "[]" {
		t.Errorf("turned off as JSON: %q, %v", out, err)
	}
}

func TestWorklogList(t *testing.T) {
	day := time.Now().Format(time.DateOnly)
	entry := func(at string, seconds int, rest string) string {
		return fmt.Sprintf(`{"id":%q,"timestamp":"%sT%s:00","length":%d,%s}`, worklogID, day, at, seconds, rest)
	}
	f := &sevenPaceFake{logs: entry("13:00", 2700, `"workItemId":null,"comment":null,"activityType":null`) + "," +
		entry("09:30", 5400, `"workItemId":42,"comment":"Status\npage","activityType":{"id":"x","name":"Development"}`)}
	startSevenPace(t, f)

	out, err := runCLI(t, "worklog", "list")
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for l := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		lines = append(lines, strings.Join(strings.Fields(l), " "))
	}
	want := []string{
		"DATE START TIME ITEM TYPE ID COMMENT",
		day + " 09:30 1:30 42 Development " + worklogID + " Status page",
		day + " 13:00 0:45 — — " + worklogID,
		"Total 2:15",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("list:\n%s", out)
	}

	out, err = runCLI(t, "worklog", "list", "today", "--json")
	var logs []domain.Worklog
	if jerr := json.Unmarshal([]byte(out), &logs); err != nil || jerr != nil || len(logs) != 2 || logs[0].Seconds != 5400 || logs[0].Type != "Development" {
		t.Errorf("JSON: %v, %v\n%s", err, jerr, out)
	}

	f.logs = ""
	if out, err := runCLI(t, "worklog", "list", "yesterday"); err != nil || !strings.HasSuffix(out, "Total 0:00\n") {
		t.Errorf("empty day: %q, %v", out, err)
	}
	if out, err := runCLI(t, "worklog", "list", "--json"); err != nil || strings.TrimSpace(out) != "[]" {
		t.Errorf("empty day as JSON: %q, %v", out, err)
	}
	if _, err := runCLI(t, "worklog", "list", "--until", "today"); err == nil {
		t.Error("--until without --since should fail")
	}
}

func TestWorklogAdd(t *testing.T) {
	f := &sevenPaceFake{}
	startSevenPace(t, f)

	out, err := runCLI(t, "worklog", "add", "#42", "1h30m", "-t", "development", "-m", " Status ", "--date", "2026-12-02", "--at", "09:30")
	if err != nil || !strings.Contains(out, "Logged 1:30 of Development on #42 at 2026-12-02 09:30: Status page\n") || !strings.Contains(out, "tfs worklog delete "+worklogID) {
		t.Errorf("add: %q, %v", out, err)
	}
	posts := f.posted()
	if len(posts) != 1 || posts[0]["workItemId"] != 42.0 || posts[0]["length"] != 5400.0 || posts[0]["timeStamp"] != "2026-12-02T09:30:00" ||
		posts[0]["activityTypeId"] != devTypeID || posts[0]["comment"] != "Status" {
		t.Errorf("posted %v", posts)
	}

	out, err = runCLI(t, "worklog", "add", "42", "1:30", "-t", "development", "--json")
	var w domain.Worklog
	if jerr := json.Unmarshal([]byte(out), &w); err != nil || jerr != nil || w.ID != worklogID || w.Seconds != 5400 || len(f.posted()) != 1 {
		t.Errorf("JSON: %v, %v\n%s", err, jerr, out)
	}

	// Nothing is posted when something is wrong, and bad input does not even reach the server.
	for _, tc := range []struct {
		name  string
		args  []string
		err   string
		local bool
	}{
		{"unknown work item", []string{"43", "1h", "-t", "development"}, "not found", false},
		{"unknown type", []string{"42", "1h", "-t", "meetings"}, `no worklog type "meetings" (types: Development, Code Review)`, false},
		{"no type", []string{"42", "1h"}, "a worklog type is required (types: Development, Code Review)", false},
		{"no length", []string{"42"}, "invalid length", true},
		{"bad id", []string{"x", "1h", "-t", "development"}, "invalid id", true},
		{"bad day", []string{"42", "1h", "-t", "development", "--date", "monday"}, "invalid day", true},
		{"bad time", []string{"42", "1h", "-t", "development", "--at", "9.30"}, "invalid time", true},
		{"no branch", []string{"1h", "-t", "development"}, "give a work item id", true},
	} {
		f.requests = 0
		_, err := runCLI(t, append([]string{"worklog", "add"}, tc.args...)...)
		if err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.err)
		}
		if posts := f.posted(); len(posts) != 0 || (tc.local && f.requests != 0) {
			t.Errorf("%s: posted %v in %d requests", tc.name, posts, f.requests)
		}
	}

	// A server without types logs without one.
	f.types = `{"enabled":false}`
	if _, err := runCLI(t, "worklog", "add", "42", "1h", "-t", "development"); err == nil || !strings.Contains(err.Error(), "leave out --type") || len(f.posted()) != 0 {
		t.Errorf("type on a server without types: %v", err)
	}
	_, err = runCLI(t, "worklog", "add", "42", "1h")
	posts = f.posted()
	if err != nil || len(posts) != 1 {
		t.Fatalf("without types: %v, posted %v", err, posts)
	}
	if _, sent := posts[0]["activityTypeId"]; sent {
		t.Errorf("sent a type the server does not have: %v", posts[0])
	}

	// A lost answer is not tried again, since the time may have been logged.
	f.dropPost = true
	_, err = runCLI(t, "worklog", "add", "42", "1h")
	if posts := f.posted(); err == nil || !strings.Contains(err.Error(), "look at `tfs worklog list` before trying again") || len(posts) != 1 {
		t.Errorf("lost answer: %v, posted %v", err, posts)
	}
}

func TestWorklogAddFromBranch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	f := &sevenPaceFake{}
	startSevenPace(t, f)
	gitRun(t, ".", "init", "-q", "-b", "feature/42-status-page")
	gitRun(t, ".", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "x")
	if _, err := runCLI(t, "worklog", "add", "0:45", "-t", "Code Review"); err == nil || !strings.Contains(err.Error(), "without its type") {
		t.Errorf("the fake server saves Development, which should be noticed: %v", err)
	}
	if posts := f.posted(); len(posts) != 1 || posts[0]["workItemId"] != 42.0 || posts[0]["length"] != 2700.0 {
		t.Errorf("posted %v", posts)
	}
	gitRun(t, ".", "switch", "-q", "-c", "main")
	if _, err := runCLI(t, "worklog", "add", "0:45", "-t", "development"); err == nil || !strings.Contains(err.Error(), `the branch "main" does not name one`) || len(f.posted()) != 0 {
		t.Errorf("a branch without a work item: %v", err)
	}
}

func TestWorklogDelete(t *testing.T) {
	f := &sevenPaceFake{}
	startSevenPace(t, f)
	for _, tc := range []struct {
		name, id, err string
		yes           bool
		requests      int
	}{
		{"no confirmation", worklogID, "without confirmation; pass --yes", false, 1},
		{"not an id", "42", "invalid worklog id", true, 0},
		{"unknown", devTypeID, "has no such worklog", true, 1},
	} {
		f.requests = 0
		args := []string{"worklog", "delete", tc.id}
		if tc.yes {
			args = append(args, "--yes")
		}
		if _, err := runCLI(t, args...); err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.err)
		}
		if len(f.deleted) != 0 || f.requests != tc.requests {
			t.Errorf("%s: deleted %v in %d requests", tc.name, f.deleted, f.requests)
		}
	}
	out, err := runCLI(t, "worklog", "delete", worklogID, "--yes")
	if err != nil || out != "Deleted 1:30 of Development on #42 at 2026-12-02 09:30\n" || len(f.deleted) != 1 {
		t.Errorf("delete: %q, %v, deleted %v", out, err, f.deleted)
	}
}

// On its own and not in a terminal, tfs worklog prints what tfs worklog list does.
func TestWorklogAlone(t *testing.T) {
	f := &sevenPaceFake{logs: `{"id":"` + worklogID + `","timestamp":"` + time.Now().Format(time.DateOnly) + `T00:00:00","length":60,"workItemId":42}`}
	startSevenPace(t, f)
	alone, err := runCLI(t, "worklog")
	list, listErr := runCLI(t, "worklog", "list")
	if err != nil || listErr != nil || alone != list || !strings.Contains(alone, worklogID) {
		t.Errorf("alone: %v\n%s\nlist: %v\n%s", err, alone, listErr, list)
	}
	if _, err := runCLI(t, "worklog", "lst"); err == nil || !strings.Contains(err.Error(), "unknown command") {
		t.Errorf("mistyped: %v", err)
	}
}

func TestWorklogAddDefaultType(t *testing.T) {
	f := &sevenPaceFake{}
	startSevenPace(t, f)
	set := func(key, value string) {
		t.Helper()
		if _, err := runCLI(t, "config", "set", key, value); err != nil {
			t.Fatal(err)
		}
	}
	add := func(args ...string) (typeID any, errOut string) {
		t.Helper()
		// The fake server saves everything as Development, so other types end in an error.
		_, errOut, _ = runCLIWith(t, nil, append([]string{"worklog", "add", "42", "1h"}, args...)...)
		posts := f.posted()
		if len(posts) != 1 {
			t.Fatalf("posted %v, stderr %q", posts, errOut)
		}
		return posts[0]["activityTypeId"], errOut
	}
	const reviewTypeID = "6fa85f64-5717-4562-b3fc-2c963f66afa6"
	set("defaultWorklogType", "development")
	if got, errOut := add(); got != devTypeID || errOut != "" {
		t.Errorf("the collection's default: %v, %q", got, errOut)
	}
	set("worklogItemTypes", "42=Code Review, 7=Development")
	if got, _ := add(); got != reviewTypeID {
		t.Errorf("the work item's default: %v", got)
	}
	if got, _ := add("-t", "development"); got != devTypeID {
		t.Errorf("--type: %v", got)
	}
	set("worklogItemTypes", "42=Gone")
	if got, errOut := add(); got != devTypeID || !strings.Contains(errOut, `no worklog type "Gone"`) {
		t.Errorf("a default that 7pace does not have: %v, %q", got, errOut)
	}
}

// What the interactive views get: one store, whose cache the next run starts with, until the
// login is removed.
func TestWorklogsOfViews(t *testing.T) {
	today, tomorrow := domain.Timeframe("today").Range(time.Now())
	f := &sevenPaceFake{logs: `{"id":"` + worklogID + `","timestamp":"` + today.Format(time.DateOnly) + `T00:00:00","length":60}`}
	startSevenPace(t, f)
	open := func() *ado.WorklogStore {
		t.Helper()
		app := &App{out: io.Discard, errOut: io.Discard}
		if _, err := app.api(); err != nil {
			t.Fatal(err)
		}
		w := app.actions().Worklogs
		store, err := w.Open()
		if again, _ := w.Open(); err != nil || again != store {
			t.Fatalf("opened %p and %p, %v", store, again, err)
		}
		return store
	}
	store := open()
	if f.requests != 0 {
		t.Errorf("opening sent %d requests", f.requests)
	}
	if note, err := store.Refresh(t.Context(), today, tomorrow, false); note != "" || err != nil {
		t.Fatal(note, err)
	}
	dir, err := cacheFile("")
	if err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "worklogs-*.json"))
	if len(files) != 1 || strings.Contains(files[0], "127") {
		t.Fatalf("cache files %q", files)
	}
	if info, err := os.Stat(files[0]); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Errorf("cache file: %v, %v", info.Mode(), err)
	}
	f.requests = 0
	if v := open().Entries(today, tomorrow); len(v.Entries) != 1 || f.requests != 0 {
		t.Errorf("the next run knows %+v after %d requests", v, f.requests)
	}
	t.Setenv("TFS_7PACE_USER", `CORP\dana`)
	if v := open().Entries(today, tomorrow); len(v.Entries) != 0 {
		t.Errorf("another user sees %+v", v)
	}
	// Where there is no Keychain it says so, but the cache is gone all the same.
	_, _ = runCLI(t, "auth", "logout", "--7pace")
	if _, err := os.Stat(files[0]); !os.IsNotExist(err) {
		t.Errorf("after logout: %v", err)
	}
}

func TestWorklogDefaultsOfViews(t *testing.T) {
	startSevenPace(t, &sevenPaceFake{})
	app := &App{out: io.Discard, errOut: io.Discard}
	w := app.actions().Worklogs
	save := func(item int, name string) {
		t.Helper()
		if err := w.SetDefault(item, name); err != nil {
			t.Fatal(err)
		}
	}
	save(0, "Development")
	save(42, "Meeting")
	// Meanwhile, in another terminal:
	for _, args := range [][]string{{"defaultProject", "Web"}, {"worklogItemTypes", "42=Meeting, 7=Support"}} {
		if _, err := runCLI(t, append([]string{"config", "set", "--global"}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	save(43, "Code Review")
	save(42, "")
	if got := w.Defaults(); got.Type != "Development" || config.FormatItemTypes(got.Items) != "7=Support, 43=Code Review" {
		t.Errorf("defaults = %+v", got)
	}
	if out, err := runCLI(t, "config", "get", "defaultProject"); err != nil || out != "Web\n" {
		t.Errorf("defaultProject = %q, %v", out, err)
	}
	// Work item numbers mean something else in another collection.
	if _, err := runCLI(t, "config", "set", "collectionUrl", "https://ado.example.com/Other", "--global"); err != nil {
		t.Fatal(err)
	}
	if err := w.SetDefault(44, "Meeting"); err == nil || !strings.Contains(err.Error(), "start tfs again") || len(w.Defaults().Items) != 0 {
		t.Errorf("after changing the collection: %v, %+v", err, w.Defaults())
	}
}

// The wizard asks for the default types once 7pace is known, and saves what was changed.
func TestConfigWizardWorklogDefaults(t *testing.T) {
	f := &sevenPaceFake{}
	startSevenPace(t, f)
	run := func(edit func(*tui.WorklogDefaultValues, []domain.WorklogType)) (asked bool, out, errOut string) {
		t.Helper()
		var o, e bytes.Buffer
		app := &App{out: &o, errOut: &e, runWizard: func(*tui.WizardValues, tui.WizardOptions) error { return nil },
			runWorklogDefaults: func(v *tui.WorklogDefaultValues, types []domain.WorklogType) error {
				asked = true
				edit(v, types)
				return nil
			}}
		root := app.rootCmd("test")
		root.SetArgs([]string{"config", "wizard", "--global"})
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		return asked, o.String(), e.String()
	}
	_, out, _ := run(func(v *tui.WorklogDefaultValues, types []domain.WorklogType) {
		if len(types) != 2 || *v != (tui.WorklogDefaultValues{}) {
			t.Errorf("asked with %+v, %+v", v, types)
		}
		v.Type, v.Items = "Development", "1234 = Code Review\n#7=Development"
	})
	if strings.Count(out, "Saved ") != 2 {
		t.Errorf("saved both? %q", out)
	}
	_, out, _ = run(func(v *tui.WorklogDefaultValues, _ []domain.WorklogType) {
		if *v != (tui.WorklogDefaultValues{Type: "Development", Items: "7=Development, 1234=Code Review"}) {
			t.Errorf("asked with %+v", v)
		}
		v.Type = ""
	})
	if !strings.Contains(out, "Saved defaultWorklogType") || strings.Contains(out, "worklogItemTypes") {
		t.Errorf("saved only what changed? %q", out)
	}
	if got, err := runCLI(t, "config", "get", "worklogItemTypes"); err != nil || got != "7=Development, 1234=Code Review\n" {
		t.Errorf("worklogItemTypes = %q, %v", got, err)
	}
	// The rest of the wizard works without the types.
	f.types = `"broken"`
	if asked, _, errOut := run(nil); asked || !strings.Contains(errOut, "not asking for default worklog types") {
		t.Errorf("unreadable types: asked %v, %q", asked, errOut)
	}
	t.Setenv("TFS_7PACE_USER", "")
	t.Setenv("TFS_7PACE_PASSWORD", "")
	if asked, _, errOut := run(nil); asked || !strings.Contains(errOut, "tfs auth login --7pace") {
		t.Errorf("without a login: asked %v, %q", asked, errOut)
	}
}

// Without 7pace, or with another collection than the global one, nothing is sent to 7pace.
func TestWorklogWithoutSevenPace(t *testing.T) {
	f := &sevenPaceFake{}
	startSevenPace(t, f)
	t.Setenv("TFS_COLLECTION_URL", "https://other.example.com/Col")
	if _, err := runCLI(t, "worklog", "list"); err == nil || !strings.Contains(err.Error(), "only used with the global collectionUrl") {
		t.Errorf("other collection: %v", err)
	}
	t.Setenv("TFS_COLLECTION_URL", "")
	if _, err := runCLI(t, "config", "set", "sevenPaceUrl", "none"); err != nil {
		t.Fatal(err)
	}
	if _, err := runCLI(t, "worklog", "list"); err == nil || !strings.Contains(err.Error(), "tfs config wizard --global") {
		t.Errorf("no 7pace: %v", err)
	}
	if f.requests != 0 {
		t.Errorf("%d requests were sent", f.requests)
	}
}

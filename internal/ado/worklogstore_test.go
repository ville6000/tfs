package ado

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ville6000/tfs/internal/domain"
)

// worklogServer is a 7pace with the worklogs in logs, and an Azure DevOps Server with the work
// items 42 and 43. It counts the requests to each.
type worklogServer struct {
	mu       sync.Mutex
	logs     map[string]string // start by id
	requests []string
	items    int
	noItems  bool
	status   int           // answer everything with it, unless 0
	listing  chan struct{} // when set, a list is answered once this is closed
	started  chan struct{} // receives when such a list was asked for
}

func (f *worklogServer) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	sent := f.requests
	f.requests = nil
	return sent
}

func worklogID(n int) string { return fmt.Sprintf("%08d-0000-4000-8000-000000000000", n) }

func startWorklogServer(t *testing.T, starts ...string) (*worklogServer, *SevenPace, *Client) {
	t.Helper()
	f := &worklogServer{logs: map[string]string{}}
	for i, s := range starts {
		f.logs[worklogID(i+1)] = s
	}
	sevenPace, _ := openServer(t, func(r *http.Request, body string) (int, string) {
		id := strings.TrimPrefix(r.URL.Path, "/api/Col/rest/workLogs")
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests = append(f.requests, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/api/Col/rest/"))
		if f.status != 0 {
			return f.status, `{"message":"failed"}`
		}
		id = strings.TrimPrefix(id, "/")
		switch {
		case strings.HasSuffix(r.URL.Path, "/activityTypes"):
			return 200, `{"data":{"activityTypes":[{"id":"` + devType + `","name":"Development"}]}}`
		case r.Method == http.MethodPost:
			var w struct{ TimeStamp string }
			_ = json.Unmarshal([]byte(body), &w)
			id = worklogID(len(f.logs) + 100)
			f.logs[id] = w.TimeStamp
			return 200, `{"data":{"id":"` + id + `"}}`
		case r.Method == http.MethodDelete:
			delete(f.logs, id)
			return 204, ""
		case id != "" && f.logs[id] == "":
			return 200, `{"data":null}`
		case id != "":
			return 200, `{"data":` + worklogJSON(id, f.logs[id], devType) + `}`
		}
		var logs []string
		for id, start := range f.logs {
			if start > r.URL.Query().Get("FromTimestamp") && start <= r.URL.Query().Get("ToTimestamp") {
				logs = append(logs, worklogJSON(id, start, devType))
			}
		}
		if f.listing != nil {
			f.started <- struct{}{}
			f.mu.Unlock()
			<-f.listing
			f.mu.Lock()
		}
		return 200, `{"data":[` + strings.Join(logs, ",") + `]}`
	})
	item := func(id int) map[string]any {
		return map[string]any{"id": id, "fields": map[string]any{"System.Title": fmt.Sprintf("Item %d", id), "System.TeamProject": "Web"}}
	}
	client, _ := server(t, func(r *http.Request, _ string) (int, any) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.items++
		switch {
		case f.noItems:
			return 503, map[string]any{"message": "down"}
		case strings.HasSuffix(r.URL.Path, "/workitems"):
			return 200, map[string]any{"value": []any{item(42)}}
		case strings.HasSuffix(r.URL.Path, "/workitems/42"):
			return 200, item(42)
		}
		return 404, map[string]any{"message": "no such work item"}
	})
	return f, sevenPace, client
}

// memCache stands for the cache file.
type memCache struct {
	mu   sync.Mutex
	data []byte
	fail bool
}

func (m *memCache) load() (c WorklogCache) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_ = json.Unmarshal(m.data, &c)
	return c
}

func (m *memCache) save(fn func(WorklogCache) WorklogCache) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return errors.New("disk full")
	}
	var c WorklogCache
	_ = json.Unmarshal(m.data, &c)
	m.data, _ = json.Marshal(fn(c))
	return nil
}

var (
	december = time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local)
	january  = december.AddDate(0, 1, 0)
)

func testStore(sevenPace *SevenPace, client *Client, file *memCache) *WorklogStore {
	s := NewWorklogStore(sevenPace, client, `CORP\me`, file.load, file.save)
	s.Now = func() time.Time { return time.Date(2026, 12, 31, 15, 0, 0, 0, time.Local) }
	return s
}

// show lists the starts of the entries, and their work items.
func show(v WorklogView) string {
	var b strings.Builder
	for _, e := range v.Entries {
		fmt.Fprintf(&b, "%s %d %s %s\n", e.Start.Format("01-02 15:04"), e.WorkItemID, e.Title, e.Project)
	}
	return b.String()
}

func TestWorklogStoreRefresh(t *testing.T) {
	ctx := context.Background()
	f, sevenPace, client := startWorklogServer(t, "2026-12-30T09:00:00", "2026-12-31T10:00:00", "2026-11-05T08:00:00", "2026-12-01T00:00:00")
	file := &memCache{}
	s := testStore(sevenPace, client, file)
	today := time.Date(2026, 12, 31, 0, 0, 0, 0, time.Local)

	if v := s.Entries(december, january); len(v.Entries) != 0 || !v.Read.IsZero() {
		t.Errorf("before the first read: %+v", v)
	}
	// Today is read as the whole month, so the rest of it is known as well.
	if note, err := s.Refresh(ctx, today, january, false); note != "" || err != nil {
		t.Fatal(note, err)
	}
	want := "12-31 10:00 42 Item 42 Web\n12-30 09:00 42 Item 42 Web\n12-01 00:00 42 Item 42 Web\n"
	if v := s.Entries(december, january); show(v) != want || v.Read.IsZero() {
		t.Errorf("the month, read %v:\n%s", v.Read, show(v))
	}
	if v := s.Entries(today, january); show(v) != "12-31 10:00 42 Item 42 Web\n" {
		t.Errorf("today:\n%s", show(v))
	}
	// A longer time is not complete until all of its months are.
	if v := s.Entries(december.AddDate(0, -1, 0), january); show(v) != want || !v.Read.IsZero() {
		t.Errorf("two months, read %v:\n%s", v.Read, show(v))
	}
	if got := f.sent(); len(got) != 1 {
		t.Errorf("sent %v", got)
	}
	// What was read is not read again, unless asked for.
	if _, err := s.Refresh(ctx, december, january, false); err != nil || len(f.sent()) != 0 {
		t.Errorf("read again: %v", err)
	}
	if _, err := s.Refresh(ctx, december.AddDate(0, -1, 0), january, false); err != nil || len(f.sent()) != 1 {
		t.Errorf("the missing month: %v", err)
	}
	if v := s.Entries(december.AddDate(0, -1, 0), january); !strings.HasSuffix(show(v), "11-05 08:00 42 Item 42 Web\n") || v.Read.IsZero() {
		t.Errorf("two months:\n%s", show(v))
	}

	// The next run starts from the file, and reads once more.
	next := testStore(sevenPace, client, file)
	if v := next.Entries(december, january); show(v) != want || v.Read.IsZero() || len(f.sent()) != 0 {
		t.Errorf("the next run:\n%s", show(v))
	}
	f.mu.Lock()
	delete(f.logs, worklogID(1))
	f.mu.Unlock()
	if _, err := next.Refresh(ctx, december, january, false); err != nil || strings.Contains(show(next.Entries(december, january)), "12-30") {
		t.Errorf("after a refresh: %v\n%s", err, show(next.Entries(december, january)))
	}

	// A failed read keeps what is known.
	f.mu.Lock()
	f.status = 500
	f.mu.Unlock()
	before := show(next.Entries(december, january))
	if _, err := next.Refresh(ctx, december, january, true); err == nil || show(next.Entries(december, january)) != before {
		t.Errorf("failed refresh: %v\n%s", err, show(next.Entries(december, january)))
	}
}

func TestWorklogStoreRecentItems(t *testing.T) {
	f, sevenPace, client := startWorklogServer(t)
	on := func(item int, start time.Time) domain.Worklog {
		return domain.Worklog{ID: worklogID(item), Start: start, WorkItemID: item}
	}
	s := NewWorklogStore(sevenPace, client, `CORP\me`, func() WorklogCache {
		return WorklogCache{
			User: `CORP\me`,
			Months: map[string]WorklogMonth{
				"2026-11": {Worklogs: []domain.Worklog{on(42, december.Add(-time.Hour)), on(43, december.Add(-2*time.Hour))}},
				"2026-12": {Worklogs: []domain.Worklog{on(43, december.Add(9*time.Hour)), on(99, december.Add(10*time.Hour)), on(0, december.Add(11*time.Hour))}},
			},
			Items: map[int]WorklogItem{42: {Title: "Login", Project: "Web", URL: "https://ado.example.com/42"}, 43: {Title: "Dailies", Project: "Team"}},
		}
	}, nil)
	// 99 could not be read, so nothing is known of it, and one worklog is on no work item.
	want := []domain.WorkItem{{ID: 43, Title: "Dailies", Project: "Team"}, {ID: 42, Title: "Login", Project: "Web", URL: "https://ado.example.com/42"}}
	if got := s.RecentItems(); !slices.Equal(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if len(f.sent()) != 0 || f.items != 0 {
		t.Error("asked a server")
	}
}

// The titles and the file are extras: without them the worklogs are still shown.
func TestWorklogStoreWithoutTitlesOrFile(t *testing.T) {
	f, sevenPace, client := startWorklogServer(t, "2026-12-30T09:00:00")
	f.noItems = true
	s := testStore(sevenPace, client, &memCache{})
	if note, err := s.Refresh(context.Background(), december, january, false); err != nil || !strings.Contains(note, "titles") || show(s.Entries(december, january)) != "12-30 09:00 42  \n" {
		t.Errorf("no titles: %q, %v\n%s", note, err, show(s.Entries(december, january)))
	}
	f.noItems = false
	s = testStore(sevenPace, client, &memCache{fail: true})
	if note, err := s.Refresh(context.Background(), december, january, false); err != nil || !strings.Contains(note, "disk full") || show(s.Entries(december, january)) != "12-30 09:00 42 Item 42 Web\n" {
		t.Errorf("no file: %q, %v\n%s", note, err, show(s.Entries(december, january)))
	}
	if err := s.Delete(context.Background(), worklogID(1)); err != nil || len(s.Entries(december, january).Entries) != 0 {
		t.Errorf("delete without a file: %v", err)
	}
}

func TestWorklogStoreChanges(t *testing.T) {
	ctx := context.Background()
	f, sevenPace, client := startWorklogServer(t, "2026-12-30T09:00:00", "2026-12-31T10:00:00")
	file := &memCache{}
	s := testStore(sevenPace, client, file)
	if _, err := s.Refresh(ctx, december, january, false); err != nil {
		t.Fatal(err)
	}
	other := testStore(sevenPace, client, file) // another tfs that was started now

	add := func(start time.Time, item int) (domain.Worklog, error) {
		return s.Add(ctx, domain.Worklog{Start: start, Seconds: 5400, WorkItemID: item, TypeID: devType, Comment: "Status"})
	}
	if _, err := add(december.Add(12*time.Hour), 42); err != nil {
		t.Fatal(err)
	}
	if got := show(s.Entries(december, january)); got != "12-31 10:00 42 Item 42 Web\n12-30 09:00 42 Item 42 Web\n12-01 12:00 42 Item 42 Web\n" {
		t.Errorf("after adding:\n%s", got)
	}
	// One added to a month that was not read must not make that month look complete.
	if _, err := add(december.AddDate(0, -1, 3), 42); err != nil {
		t.Fatal(err)
	}
	if v := s.Entries(december.AddDate(0, -1, 0), december); len(v.Entries) != 0 || !v.Read.IsZero() {
		t.Errorf("November: %+v", v)
	}
	f.sent()
	if _, err := add(december, 9999); err == nil || len(f.sent()) != 0 {
		t.Errorf("a work item that does not exist: %v", err)
	}

	// Both programs keep what the other did.
	if err := other.Delete(ctx, worklogID(1)); err != nil {
		t.Fatal(err)
	}
	if got := show(other.Entries(december, january)); got != "12-31 10:00 42 Item 42 Web\n12-01 12:00 42 Item 42 Web\n" {
		t.Errorf("in the other tfs:\n%s", got)
	}
	if got := show(testStore(sevenPace, client, file).Entries(december, january)); strings.Contains(got, "12-30") || !strings.Contains(got, "12-01") {
		t.Errorf("in the file:\n%s", got)
	}

	// Checking a deleted one forgets it.
	if _, err := s.Check(ctx, worklogID(1)); !errors.Is(err, ErrNoWorklog) || strings.Contains(show(s.Entries(december, january)), "12-30") {
		t.Errorf("gone: %v\n%s", err, show(s.Entries(december, january)))
	}
	// Checking one that was changed elsewhere takes the change over.
	f.mu.Lock()
	f.logs[worklogID(2)] = "2026-12-31T11:30:00"
	f.mu.Unlock()
	if w, err := s.Check(ctx, worklogID(2)); err != nil || w.Start.Hour() != 11 || !strings.HasPrefix(show(s.Entries(december, january)), "12-31 11:30") {
		t.Errorf("changed: %+v, %v\n%s", w, err, show(s.Entries(december, january)))
	}
	// A failed delete keeps it.
	f.mu.Lock()
	f.status = 500
	f.mu.Unlock()
	if err := s.Delete(ctx, worklogID(2)); err == nil || !strings.HasPrefix(show(s.Entries(december, january)), "12-31 11:30") {
		t.Errorf("failed delete: %v", err)
	}
}

// A refresh that began before a worklog was deleted must not bring it back, and what is known
// can be shown while it runs.
func TestWorklogStoreDeleteDuringRefresh(t *testing.T) {
	ctx := context.Background()
	f, sevenPace, client := startWorklogServer(t, "2026-12-30T09:00:00", "2026-12-31T10:00:00")
	s := testStore(sevenPace, client, &memCache{})
	if _, err := s.Refresh(ctx, december, january, false); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.listing, f.started = make(chan struct{}), make(chan struct{}, 1)
	f.mu.Unlock()
	var wg sync.WaitGroup
	wg.Go(func() {
		if _, err := s.Refresh(ctx, december, january, true); err != nil {
			t.Error(err)
		}
	})
	<-f.started
	wg.Go(func() {
		if err := s.Delete(ctx, worklogID(1)); err != nil {
			t.Error(err)
		}
	})
	if n := len(s.Entries(december, january).Entries); n != 2 { // would hang if it waited
		t.Errorf("%d entries during the refresh", n)
	}
	close(f.listing)
	wg.Wait()
	if got := show(s.Entries(december, january)); got != "12-31 10:00 42 Item 42 Web\n" {
		t.Errorf("after both:\n%s", got)
	}
}

func TestWorklogStoreTypes(t *testing.T) {
	ctx := context.Background()
	f, sevenPace, client := startWorklogServer(t)
	file := &memCache{}
	s := testStore(sevenPace, client, file)
	read := func(s *WorklogStore, requests int) {
		t.Helper()
		types, err := s.Types(ctx)
		if got := len(f.sent()); err != nil || len(types) != 1 || types[0].Name != "Development" || got != requests {
			t.Errorf("types = %+v, %v after %d requests, want %d", types, err, got, requests)
		}
	}
	read(s, 1)
	read(s, 0)
	next := testStore(sevenPace, client, file)
	read(next, 0)
	next.Now = func() time.Time { return s.Now().Add(25 * time.Hour) }
	read(next, 1)
	s.ForgetTypes()
	read(s, 1)
}

func TestWorklogStoreOwnsItsCache(t *testing.T) {
	_, sevenPace, client := startWorklogServer(t)
	zone := time.FixedZone("elsewhere", -9*3600)
	stored := WorklogCache{User: `corp\ME`, Items: map[int]WorklogItem{42: {Title: "T"}, 43: {Title: "unused"}},
		Months: map[string]WorklogMonth{
			"2026-12": {Read: december, Worklogs: []domain.Worklog{{ID: worklogID(1), Start: time.Date(2026, 12, 1, 0, 30, 0, 0, zone), WorkItemID: 42}}},
			"2024-12": {Read: december},
		}}
	file := &memCache{}
	file.data, _ = json.Marshal(stored)

	// The clock time counts, in whichever time zone it was stored.
	s := testStore(sevenPace, client, file)
	if got := show(s.Entries(december, january)); got != "12-01 00:30 42 T \n" {
		t.Errorf("entries:\n%s", got)
	}
	// Another Windows user sees none of it, and does not add to it.
	other := NewWorklogStore(sevenPace, client, `CORP\dana`, file.load, file.save)
	other.Now = s.Now
	if v := other.Entries(december, january); len(v.Entries) != 0 || !v.Read.IsZero() {
		t.Errorf("another user: %+v", v)
	}
	// Months and items nobody can ask for are dropped with the next change.
	if _, err := s.Types(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c := file.load(); len(c.Months) != 1 || len(c.Items) != 1 || c.Items[42].Title != "T" {
		t.Errorf("stored %+v", c)
	}
	if _, err := other.Types(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c := file.load(); c.User != `CORP\dana` || len(c.Months) != 0 {
		t.Errorf("after the other user: %+v", c)
	}

	// From the middle of a month, the whole month counts.
	if got := monthsOf(december.AddDate(0, -1, 14), january); !slices.EqualFunc(got, []time.Time{december.AddDate(0, -1, 0), december}, time.Time.Equal) {
		t.Errorf("months = %v", got)
	}
}

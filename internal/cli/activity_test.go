package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestActivityRangeArgs(t *testing.T) {
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.Local)
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.Local) }
	cases := []struct {
		args         []string
		since, until string
		from, to     time.Time
		err          string
	}{
		{nil, "", "", day(15), day(16), ""},
		{[]string{"yesterday"}, "", "", day(14), day(15), ""},
		{[]string{"2026-12-10"}, "", "", day(10), day(11), ""},
		{nil, "2026-12-07", "", day(7), day(16), ""},
		{nil, "2026-12-07", "2026-12-11", day(7), day(12), ""},
		{nil, "", "2026-12-11", time.Time{}, time.Time{}, "--until needs --since"},
		{[]string{"today"}, "yesterday", "", time.Time{}, time.Time{}, "not both"},
	}
	for _, c := range cases {
		from, to, err := activityRange(c.args, c.since, c.until, now)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%v %q %q: error %v, want %q", c.args, c.since, c.until, err, c.err)
			}
			continue
		}
		if err != nil || !from.Equal(c.from) || !to.Equal(c.to) {
			t.Errorf("%v %q %q: %v – %v, %v", c.args, c.since, c.until, from, to, err)
		}
	}
}

func TestActivity(t *testing.T) {
	// Shortly after midnight is today wherever in the day the test runs.
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	stamp := func(d time.Duration) string { return today.Add(d).UTC().Format(time.RFC3339) }
	var buildQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch p := r.URL.Path; {
		case strings.HasSuffix(p, "/_apis/connectionData"):
			reply(map[string]any{"authenticatedUser": map[string]string{"id": "me", "providerDisplayName": "Me"}})
		case strings.HasSuffix(p, "/wiql"):
			reply(map[string]any{"workItems": []map[string]int{{"id": 7}}})
		case strings.HasSuffix(p, "/workitems/7/updates"):
			reply(map[string]any{"value": []any{map[string]any{"rev": 2, "revisedBy": map[string]string{"id": "me"}, "fields": map[string]any{
				"System.ChangedDate": map[string]string{"newValue": stamp(time.Minute)},
				"System.State":       map[string]string{"oldValue": "Active", "newValue": "Resolved"},
			}}}})
		case strings.HasSuffix(p, "/_apis/wit/workitems"):
			reply(map[string]any{"value": []any{map[string]any{"id": 7, "fields": map[string]any{
				"System.Title": "Fix the login page", "System.WorkItemType": "Task", "System.State": "Resolved"}}}})
		case strings.HasSuffix(p, "/_apis/git/pullrequests"):
			reply(map[string]any{"value": []any{map[string]any{"pullRequestId": 40, "status": "active", "title": "Login fix",
				"creationDate": stamp(2 * time.Minute), "repository": map[string]string{"name": "web"}}}})
		case strings.HasSuffix(p, "/_apis/build/builds"):
			buildQuery = r.URL.RawQuery
			reply(map[string]any{"value": []any{map[string]any{"id": 9, "status": "completed", "result": "failed",
				"definition": map[string]any{"id": 1, "name": "web-ci"}, "sourceBranch": "refs/heads/main", "queueTime": stamp(time.Minute)}}})
		default:
			w.WriteHeader(http.StatusNotFound)
			reply(map[string]string{"message": "unexpected " + p})
		}
	}))
	defer srv.Close()

	t.Chdir(t.TempDir())
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("TFS_PAT", "x")
	t.Setenv("TFS_ALLOW_INSECURE", "1")
	if _, err := runCLI(t, "config", "set", "collectionUrl", srv.URL+"/Col"); err != nil {
		t.Fatal(err)
	}

	out, err := runCLI(t, "activity", "--no-tui", "-p", "P")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// Work items first, then pull requests, builds last.
	at := -1
	for _, want := range []string{"Work items (1)", "7   Task  Active → Resolved  Fix the login page",
		"Pull requests (1)", "40  web   created  Login fix", "Builds (1)", "9   ✘ failed  web-ci    main"} {
		i := strings.Index(out, want)
		if i < 0 || i < at {
			t.Fatalf("%q missing or out of order in\n%s", want, out)
		}
		at = i
	}
	if !strings.Contains(buildQuery, "requestedFor=Me") || !strings.Contains(buildQuery, "minTime=") || !strings.Contains(buildQuery, "maxTime=") {
		t.Errorf("builds query %s", buildQuery)
	}

	out, err = runCLI(t, "activity", "yesterday", "--json", "-p", "P")
	if err != nil {
		t.Fatal(err)
	}
	var act struct {
		WorkItems    []any             `json:"workItems"`
		PullRequests []any             `json:"pullRequests"`
		Errors       map[string]string `json:"errors"`
	}
	if err := json.Unmarshal([]byte(out), &act); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// Today's changes are not yesterday's; the build list is the server's, which filters by time.
	if act.WorkItems == nil || len(act.WorkItems) != 0 || len(act.PullRequests) != 0 || act.Errors != nil {
		t.Errorf("yesterday %s", out)
	}
}

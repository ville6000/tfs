package ado

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ville6000/tfs/internal/domain"
)

func TestWorkItemUpdateChanges(t *testing.T) {
	cases := []struct{ update, want string }{
		{`{"rev":1,"fields":{"System.State":{"newValue":"New"}}}`, "created"},
		{`{"rev":3,"fields":{"System.State":{"oldValue":"Active","newValue":"Resolved"},"System.Reason":{"newValue":"Fixed"}}}`, "Active → Resolved"},
		{`{"rev":4,"fields":{"System.AssignedTo":{"newValue":{"displayName":"Alice Smith"}}}}`, "assigned to Alice Smith"},
		{`{"rev":4,"fields":{"System.AssignedTo":{"newValue":"Bob Jones <CORP\\bob>"}}}`, "assigned to Bob Jones"},
		{`{"rev":4,"fields":{"System.AssignedTo":{"oldValue":"Bob Jones <CORP\\bob>"}}}`, "unassigned"},
		{`{"rev":5,"fields":{"System.History":{"newValue":"<div>LGTM</div>"}}}`, "commented"},
		{`{"rev":6,"fields":{"System.Title":{"oldValue":"a","newValue":"b"}}}`, "edited"},
		{`{"rev":7,"fields":{"System.RelatedLinkCount":{"newValue":1}},"relations":{"added":[{"rel":"System.LinkTypes.Related"}]}}`, "edited"},
		// Links a pull request, build or deployment added, and the fields that come with them.
		{`{"rev":8,"fields":{"System.Rev":{"newValue":8},"System.ChangedDate":{"newValue":"2026-12-14T09:00:00Z"},` +
			`"System.Watermark":{"newValue":9},"System.ExternalLinkCount":{"newValue":2}},` +
			`"relations":{"added":[{"rel":"ArtifactLink"}],"removed":[{"rel":"ArtifactLink"}]}}`, ""},
		{`{"rev":9,"fields":{"Microsoft.VSTS.Build.IntegrationBuild":{"newValue":"20261214.3"}}}`, ""},
	}
	for _, c := range cases {
		var u workItemUpdate
		if err := json.Unmarshal([]byte(c.update), &u); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(u.changes(), ", "); got != c.want {
			t.Errorf("%s: got %q, want %q", c.update, got, c.want)
		}
	}
}

func TestMyWorkItemActivity(t *testing.T) {
	since := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	until := since.AddDate(0, 0, 1)
	update := func(rev int, by string, at time.Time, fields string) map[string]any {
		var f map[string]any
		_ = json.Unmarshal([]byte(`{"System.ChangedDate":{"newValue":"`+at.Format(time.RFC3339)+`"}`+fields+`}`), &f)
		// revisedDate is when the next revision replaced this one, so it must not be used.
		return map[string]any{"rev": rev, "revisedBy": map[string]string{"id": by}, "revisedDate": "9999-01-01T00:00:00Z", "fields": f}
	}
	var wiql string
	var skips []string
	c, _ := server(t, func(r *http.Request, body string) (int, any) {
		switch p := r.URL.Path; {
		case strings.HasSuffix(p, "/_apis/connectionData"):
			return 200, map[string]any{"authenticatedUser": map[string]string{"id": "ME"}}
		case strings.HasSuffix(p, "/wiql"):
			wiql = body
			return 200, map[string]any{"workItems": []map[string]int{{"id": 7}, {"id": 8}, {"id": 9}}}
		case strings.HasSuffix(p, "/workitems/7/updates"):
			// A long history: the newest revisions are on the second page.
			skips = append(skips, r.URL.Query().Get("$skip"))
			if r.URL.Query().Get("$skip") == "0" {
				page := make([]any, updatesPage)
				for i := range page {
					page[i] = update(i+1, "me", since.Add(-time.Hour), "")
				}
				return 200, map[string]any{"value": page}
			}
			return 200, map[string]any{"value": []any{
				update(201, "me", since.Add(9*time.Hour), `,"System.State":{"oldValue":"Active","newValue":"Resolved"}`),
				update(202, "alice", since.Add(10*time.Hour), `,"System.History":{"newValue":"thanks"}`),
				update(203, "me", since.Add(11*time.Hour), `,"System.History":{"newValue":"done"}`),
				update(204, "me", since.Add(12*time.Hour), `,"System.History":{"newValue":"really"}`),
				update(205, "me", until.Add(time.Hour), `,"System.Title":{"newValue":"x"}`),
			}}
		case strings.HasSuffix(p, "/workitems/8/updates"):
			return 200, map[string]any{"value": []any{update(1, "me", since.Add(8*time.Hour), "")}}
		case strings.HasSuffix(p, "/workitems/9/updates"):
			return 200, map[string]any{"value": []any{update(5, "alice", since.Add(8*time.Hour), "")}}
		case strings.HasSuffix(p, "/_apis/wit/workitems"):
			if ids := r.URL.Query().Get("ids"); ids != "7,8" {
				return 400, map[string]string{"message": "ids " + ids}
			}
			return 200, map[string]any{"value": []any{
				map[string]any{"id": 7, "fields": map[string]any{"System.Title": "Reset endpoint", "System.WorkItemType": "Task"}},
				map[string]any{"id": 8, "fields": map[string]any{"System.Title": "New bug", "System.WorkItemType": "Bug"}},
			}}
		}
		return 404, map[string]string{"message": "unexpected " + r.URL.Path}
	})
	items, note, err := c.MyWorkItemActivity(context.Background(), "P", since, until)
	if err != nil || note != "" {
		t.Fatalf("err %v, note %q", err, note)
	}
	for _, want := range []string{"[System.ChangedBy] EVER @Me", "[System.ChangedDate] >= '2026-12-13'", "[System.TeamProject] = 'P'"} {
		if !strings.Contains(wiql, want) {
			t.Errorf("query lacks %s: %s", want, wiql)
		}
	}
	if strings.Join(skips, ",") != "0,200" {
		t.Errorf("pages read from %v", skips)
	}
	var got []string
	for _, w := range items {
		got = append(got, fmt.Sprintf("%d %s %s @%s", w.ID, w.Title, strings.Join(w.Changes, ", "), w.Last.Format("15:04")))
	}
	want := "7 Reset endpoint Active → Resolved, commented @12:00|8 New bug created @08:00"
	if strings.Join(got, "|") != want {
		t.Errorf("got  %q\nwant %q", strings.Join(got, "|"), want)
	}
}

func TestMyPullRequestActivity(t *testing.T) {
	since := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	var query string
	c, _ := server(t, func(r *http.Request, _ string) (int, any) {
		if strings.HasSuffix(r.URL.Path, "/_apis/connectionData") {
			return 200, map[string]any{"authenticatedUser": map[string]string{"id": "me-id"}}
		}
		query = r.URL.RawQuery
		return 200, map[string]any{"value": []any{
			map[string]any{"pullRequestId": 5, "status": "completed", "creationDate": "2026-12-01T10:00:00Z", "closedDate": "2026-12-14T15:00:00Z"},
			map[string]any{"pullRequestId": 4, "status": "completed", "creationDate": "2026-12-01T09:00:00Z", "closedDate": "2026-12-02T15:00:00Z"},
		}}
	})
	prs, _, err := c.MyPullRequestActivity(context.Background(), "P", since, since.AddDate(0, 0, 1))
	if err != nil || len(prs) != 1 || prs[0].ID != 5 || strings.Join(prs[0].Changes, ",") != "completed" {
		t.Fatalf("got %+v, %v", prs, err)
	}
	for _, want := range []string{"searchCriteria.creatorId=me-id", "searchCriteria.status=all"} {
		if !strings.Contains(query, want) {
			t.Errorf("query lacks %s: %s", want, query)
		}
	}
}

func TestListBuildsTimeRange(t *testing.T) {
	var query string
	c, _ := server(t, func(r *http.Request, _ string) (int, any) {
		query = r.URL.RawQuery
		return 200, map[string]any{"value": []any{}}
	})
	since := time.Date(2026, 12, 14, 0, 0, 0, 0, time.FixedZone("EET", 2*3600))
	if _, err := c.ListBuilds(context.Background(), domain.BuildQuery{Project: "P", MinTime: since, MaxTime: since.AddDate(0, 0, 1)}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"minTime=2026-12-13T22%3A00%3A00Z", "maxTime=2026-12-14T22%3A00%3A00Z"} {
		if !strings.Contains(query, want) {
			t.Errorf("query lacks %s: %s", want, query)
		}
	}
}

package ado

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ville6000/tfs/internal/domain"
)

type recorded struct {
	Method, Path, Query, ContentType, Auth, Body string
}

func server(t *testing.T, handler func(r *http.Request, body string) (int, any)) (*Client, *[]recorded) {
	t.Helper()
	var reqs []recorded
	var mu sync.Mutex // the client sends some requests in parallel
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		reqs = append(reqs, recorded{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Content-Type"), r.Header.Get("Authorization"), string(b)})
		status, payload := handler(r, string(b))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(payload)
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL+"/Col/", "6.0", "pat"), &reqs
}

func TestBuildWIQL(t *testing.T) {
	q := domain.WorkItemQuery{
		Project: "O'Proj", Types: []string{"Bug"}, ExcludedStates: []string{"Closed", "Removed"},
		AssignedTo: "@me", Tags: []string{"a", "b"},
	}
	want := "SELECT [System.Id] FROM WorkItems WHERE [System.TeamProject] = 'O''Proj' AND " +
		"[System.WorkItemType] IN ('Bug') AND [System.State] NOT IN ('Closed', 'Removed') AND " +
		"[System.AssignedTo] = @Me AND [System.Tags] CONTAINS 'a' AND [System.Tags] CONTAINS 'b' " +
		"ORDER BY [System.ChangedDate] DESC"
	if got := BuildWIQL(q); got != want {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
}

func TestBuildWIQLTeamScope(t *testing.T) {
	q := domain.WorkItemQuery{Project: "P", Scope: &domain.TeamScope{Field: "System.AreaPath", Values: []domain.TeamFieldValue{
		{Value: `P\Team A`, IncludeChildren: true}, {Value: `P\Shared`},
	}}}
	want := "SELECT [System.Id] FROM WorkItems WHERE [System.TeamProject] = 'P' AND " +
		`([System.AreaPath] UNDER 'P\Team A' OR [System.AreaPath] = 'P\Shared') ` +
		"ORDER BY [System.ChangedDate] DESC"
	if got := BuildWIQL(q); got != want {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
}

func TestTeamScope(t *testing.T) {
	c, reqs := server(t, func(*http.Request, string) (int, any) {
		return 200, map[string]any{
			"field":  map[string]string{"referenceName": "System.AreaPath"},
			"values": []map[string]any{{"value": `P\Team A`, "includeChildren": true}},
		}
	})
	s, err := c.TeamScope(context.Background(), "P", "Team A")
	if err != nil || s.Field != "System.AreaPath" || len(s.Values) != 1 || !s.Values[0].IncludeChildren {
		t.Fatalf("scope %+v %v", s, err)
	}
	if p := (*reqs)[0].Path; p != "/Col/P/Team A/_apis/work/teamsettings/teamfieldvalues" {
		t.Errorf("path %s", p)
	}
	c, _ = server(t, func(*http.Request, string) (int, any) { return 404, nil })
	if _, err := c.TeamScope(context.Background(), "P", "Nope"); err == nil || !strings.Contains(err.Error(), `team "Nope" not found`) {
		t.Errorf("missing team: %v", err)
	}
}

func TestListWorkItems(t *testing.T) {
	c, reqs := server(t, func(r *http.Request, body string) (int, any) {
		if strings.HasSuffix(r.URL.Path, "/wiql") {
			return 200, map[string]any{"workItems": []map[string]int{{"id": 2}, {"id": 1}}}
		}
		return 200, map[string]any{"value": []any{
			map[string]any{"id": 1, "fields": map[string]any{"System.Title": "One", "System.WorkItemType": "Bug", "System.State": "New", "System.TeamProject": "P",
				"System.AssignedTo": map[string]string{"displayName": "Alice"}, "System.Parent": 9}},
			map[string]any{"id": 2, "fields": map[string]any{"System.Title": "Two", "System.AssignedTo": "Bob <DOMAIN\\bob>"}},
		}}
	})
	items, err := c.ListWorkItems(context.Background(), domain.WorkItemQuery{Project: "P", Top: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ID != 2 || items[1].ID != 1 {
		t.Fatalf("order not preserved: %+v", items)
	}
	if items[1].AssignedTo != "Alice" || items[0].AssignedTo != "Bob" || items[1].ParentID != 9 {
		t.Errorf("mapping: %+v", items)
	}
	if items[1].URL != c.Collection()+"/P/_workitems/edit/1" {
		t.Errorf("url: %s", items[1].URL)
	}
	r := (*reqs)[0]
	if r.Method != "POST" || r.Path != "/Col/P/_apis/wit/wiql" || !strings.Contains(r.Query, "$top=5") || r.Auth != "Basic OnBhdA==" {
		t.Errorf("wiql request: %+v", r)
	}
	if !strings.Contains((*reqs)[1].Query, "ids=2,1") {
		t.Errorf("batch request: %+v", (*reqs)[1])
	}
}

func TestMyOpenWorkItems(t *testing.T) {
	c, reqs := server(t, func(r *http.Request, _ string) (int, any) {
		if strings.HasSuffix(r.URL.Path, "/wiql") {
			return 200, map[string]any{"workItems": []map[string]int{{"id": 1430}}}
		}
		return 200, map[string]any{"value": []any{
			map[string]any{"id": 1430, "fields": map[string]any{"System.Title": "Release notes", "System.TeamProject": "Web"}},
		}}
	})
	items, err := c.MyOpenWorkItems(context.Background())
	if err != nil || len(items) != 1 || items[0].Title != "Release notes" || items[0].Project != "Web" {
		t.Fatalf("items %+v, %v", items, err)
	}
	// No project in the path or the query: it is about the whole collection.
	r := (*reqs)[0]
	want := `{"query":"SELECT [System.Id] FROM WorkItems WHERE [System.AssignedTo] = @Me AND ` +
		`[System.State] NOT IN ('Resolved', 'Closed', 'Done', 'Completed', 'Removed') ORDER BY [System.ChangedDate] DESC"}`
	if r.Method != "POST" || r.Path != "/Col/_apis/wit/wiql" || !strings.Contains(r.Query, "$top=200") || strings.TrimSpace(r.Body) != want {
		t.Errorf("request: %+v\nwant body %s", r, want)
	}
}

func TestSearchWorkItems(t *testing.T) {
	for _, tt := range []struct{ text, where, ids string }{
		{"status  page", "[System.Title] CONTAINS 'status' AND [System.Title] CONTAINS 'page'", "1430,43"},
		{"o'clock", "[System.Title] CONTAINS 'o''clock'", "1430,43"},
		// The item with the number is read whether or not the query finds it, and comes first.
		{"43", "[System.Title] CONTAINS '43'", "43,1430"},
		{" #43 ", "[System.Title] CONTAINS '43'", "43,1430"},
		{"57", "[System.Title] CONTAINS '57'", "57,1430,43"},
		// No work item has a number that does not fit in 32 bits, and a server may refuse one.
		{"99999999999", "[System.Title] CONTAINS '99999999999'", "1430,43"},
		{"0", "[System.Title] CONTAINS '0'", "1430,43"},
		{"-43", "[System.Title] CONTAINS '-43'", "1430,43"},
		{"#", "[System.Title] CONTAINS '#'", "1430,43"},
		{"  ", "", ""},
	} {
		c, reqs := server(t, func(r *http.Request, _ string) (int, any) {
			if strings.HasSuffix(r.URL.Path, "/wiql") {
				return 200, map[string]any{"workItems": []map[string]int{{"id": 1430}, {"id": 43}}}
			}
			return 200, map[string]any{"value": []any{
				map[string]any{"id": 43, "fields": map[string]any{"System.Title": "Dailies"}},
				nil, // an item that does not exist
			}}
		})
		items, err := c.SearchWorkItems(context.Background(), tt.text)
		if err != nil {
			t.Fatal(err)
		}
		if tt.where == "" {
			if len(items) != 0 || len(*reqs) != 0 {
				t.Errorf("%q: %+v, sent %+v", tt.text, items, *reqs)
			}
			continue
		}
		if len(items) != 1 || items[0].Title != "Dailies" || len(*reqs) != 2 {
			t.Fatalf("%q: %+v, sent %+v", tt.text, items, *reqs)
		}
		var sent struct{ Query string }
		if err := json.Unmarshal([]byte((*reqs)[0].Body), &sent); err != nil {
			t.Fatal(err)
		}
		if want := "SELECT [System.Id] FROM WorkItems WHERE " + tt.where + " ORDER BY [System.ChangedDate] DESC"; sent.Query != want {
			t.Errorf("%q:\n got %s\nwant %s", tt.text, sent.Query, want)
		}
		if r := (*reqs)[0]; r.Path != "/Col/_apis/wit/wiql" || !strings.Contains(r.Query, "$top=50") {
			t.Errorf("%q: request %+v", tt.text, r)
		}
		if q, _ := url.ParseQuery((*reqs)[1].Query); q.Get("ids") != tt.ids {
			t.Errorf("%q: read %s, want %s", tt.text, q.Get("ids"), tt.ids)
		}
	}
}

func TestListHierarchyBackfillsParents(t *testing.T) {
	calls := 0
	c, _ := server(t, func(r *http.Request, _ string) (int, any) {
		if strings.HasSuffix(r.URL.Path, "/wiql") {
			return 200, map[string]any{"workItems": []map[string]int{{"id": 3}}}
		}
		calls++
		switch r.URL.Query().Get("ids") {
		case "3":
			return 200, map[string]any{"value": []any{map[string]any{"id": 3, "fields": map[string]any{"System.Parent": 2}}}}
		case "2":
			return 200, map[string]any{"value": []any{map[string]any{"id": 2, "fields": map[string]any{"System.Parent": 1}}}}
		default: // 1 is unreachable
			return 200, map[string]any{"value": []any{nil}}
		}
	})
	items, limited, err := c.ListHierarchy(context.Background(), domain.WorkItemQuery{Project: "P", Top: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || calls != 3 || limited {
		t.Errorf("items=%d calls=%d limited=%v", len(items), calls, limited)
	}
	// One match fills --top 1, so older matches may have been left out.
	if _, limited, err := c.ListHierarchy(context.Background(), domain.WorkItemQuery{Project: "P", Top: 1}); err != nil || !limited {
		t.Errorf("--top 1: limited=%v %v", limited, err)
	}
}

func TestDescendants(t *testing.T) {
	c, reqs := server(t, func(r *http.Request, _ string) (int, any) {
		if strings.HasSuffix(r.URL.Path, "/wiql") {
			return 200, map[string]any{"workItemRelations": []any{
				map[string]any{"rel": nil, "source": nil, "target": map[string]int{"id": 1}},
				map[string]any{"rel": "System.LinkTypes.Hierarchy-Forward", "source": map[string]int{"id": 1}, "target": map[string]int{"id": 2}},
				map[string]any{"rel": "System.LinkTypes.Hierarchy-Forward", "source": map[string]int{"id": 2}, "target": map[string]int{"id": 3}},
			}}
		}
		return 200, map[string]any{"value": []any{
			map[string]any{"id": 2, "fields": map[string]any{"System.Parent": 1}},
			map[string]any{"id": 3, "fields": map[string]any{"System.Parent": 2}},
		}}
	})
	items, err := c.Descendants(context.Background(), "P", 1, "Microsoft.VSTS.Common.StackRank")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ID != 2 || items[1].ParentID != 2 {
		t.Fatalf("items %+v", items)
	}
	if !strings.Contains((*reqs)[0].Body, "[Source].[System.Id] = 1 AND") || !strings.Contains((*reqs)[0].Body, "MODE (Recursive)") {
		t.Errorf("query %s", (*reqs)[0].Body)
	}
	if q := (*reqs)[1].Query; !strings.Contains(q, "ids=2%2C3") && !strings.Contains(q, "ids=2,3") || !strings.Contains(q, "StackRank") {
		t.Errorf("batch %s", q)
	}
}

func TestErrors(t *testing.T) {
	c, _ := server(t, func(*http.Request, string) (int, any) {
		return 401, map[string]string{"message": "Authorization: Basic abc123 rejected"}
	})
	_, err := c.GetWorkItem(context.Background(), 1)
	if !IsKind(err, ErrUnauthorized) || strings.Contains(err.Error(), "abc123") {
		t.Errorf("err = %v", err)
	}
	c, _ = server(t, func(*http.Request, string) (int, any) { return 404, nil })
	if _, err := c.GetWorkItem(context.Background(), 7); err == nil || !strings.Contains(err.Error(), "#7 not found") {
		t.Errorf("err = %v", err)
	}
}

func TestCreateAndUpdate(t *testing.T) {
	c, reqs := server(t, func(*http.Request, string) (int, any) {
		return 200, map[string]any{"id": 5, "fields": map[string]any{"System.Title": "T"}}
	})
	_, err := c.CreateWorkItem(context.Background(), domain.WorkItemDraft{Project: "P", Type: "User Story", Title: " T ", AcceptanceCriteria: "AC", ReproSteps: "RS", Tags: []string{"a", "b"}, ParentID: 3})
	if err != nil {
		t.Fatal(err)
	}
	r := (*reqs)[0]
	if r.Path != "/Col/P/_apis/wit/workitems/$User%20Story" && r.Path != "/Col/P/_apis/wit/workitems/$User Story" {
		t.Errorf("path %s", r.Path)
	}
	if !strings.Contains(r.Body, `Microsoft.VSTS.Common.AcceptanceCriteria","value":"AC"`) ||
		!strings.Contains(r.Body, `Microsoft.VSTS.TCM.ReproSteps","value":"RS"`) {
		t.Errorf("create acceptance criteria and repro steps: %s", r.Body)
	}
	if r.ContentType != jsonPatch || !strings.Contains(r.Body, `System.Tags","value":"a; b"`) || !strings.Contains(r.Body, "Hierarchy-Reverse") || !strings.Contains(r.Body, "/_apis/wit/workItems/3") {
		t.Errorf("create body: %s", r.Body)
	}
	state := "Active"
	if _, err := c.UpdateWorkItem(context.Background(), 5, domain.WorkItemUpdate{State: &state}); err != nil {
		t.Fatal(err)
	}
	r = (*reqs)[1]
	if r.Method != "PATCH" || strings.TrimSpace(r.Body) != `[{"op":"add","path":"/fields/System.State","value":"Active"}]` {
		t.Errorf("update: %+v", r)
	}
	desc := "a&lt;b<br/>c"
	if _, err := c.UpdateWorkItem(context.Background(), 5, domain.WorkItemUpdate{Description: &desc}); err != nil {
		t.Fatal(err)
	}
	r = (*reqs)[2]
	if r.Method != "PATCH" || r.Path != "/Col/_apis/wit/workitems/5" || strings.TrimSpace(r.Body) != `[{"op":"add","path":"/fields/System.Description","value":"a&lt;b<br/>c"}]` {
		t.Errorf("update description: %+v", r)
	}
	empty := ""
	if _, err := c.UpdateWorkItem(context.Background(), 5, domain.WorkItemUpdate{Description: &empty}); err != nil {
		t.Fatal(err)
	}
	if r = (*reqs)[3]; strings.TrimSpace(r.Body) != `[{"op":"add","path":"/fields/System.Description","value":""}]` {
		t.Errorf("clear description: %+v", r)
	}
	ac := "x"
	if _, err := c.UpdateWorkItem(context.Background(), 5, domain.WorkItemUpdate{AcceptanceCriteria: &ac}); err != nil {
		t.Fatal(err)
	}
	if r = (*reqs)[4]; strings.TrimSpace(r.Body) != `[{"op":"add","path":"/fields/Microsoft.VSTS.Common.AcceptanceCriteria","value":"x"}]` {
		t.Errorf("update acceptance criteria: %+v", r)
	}
	if _, err := c.UpdateWorkItem(context.Background(), 5, domain.WorkItemUpdate{ReproSteps: &ac}); err != nil {
		t.Fatal(err)
	}
	if r = (*reqs)[5]; strings.TrimSpace(r.Body) != `[{"op":"add","path":"/fields/Microsoft.VSTS.TCM.ReproSteps","value":"x"}]` {
		t.Errorf("update repro steps: %+v", r)
	}
}

func TestEncodeComment(t *testing.T) {
	for in, want := range map[string]string{
		"a<b & c":             "a&lt;b &amp; c",
		"one\r\ntwo\n":        "one<br/>two<br/>",
		"if x:\n  y()\n\tz()": "if x:<br/>&nbsp;&nbsp;y()<br/>&nbsp;&nbsp;&nbsp;&nbsp;z()",
		"a  b":                "a  b",
	} {
		if got := EncodeComment(in); got != want {
			t.Errorf("EncodeComment(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAddComment(t *testing.T) {
	c, reqs := server(t, func(r *http.Request, _ string) (int, any) {
		if r.Method == "GET" {
			return 200, map[string]any{"id": 5, "fields": map[string]any{"System.TeamProject": "P"}}
		}
		return 200, map[string]any{"id": 1, "text": "x", "createdBy": map[string]string{"displayName": "Me"}}
	})
	cm, err := c.AddComment(context.Background(), 5, "a<b\nc")
	if err != nil || cm.Author != "Me" {
		t.Fatal(cm, err)
	}
	r := (*reqs)[1]
	if r.Path != "/Col/P/_apis/wit/workItems/5/comments" || !strings.Contains(r.Query, "6.0-preview.3") || strings.TrimSpace(r.Body) != `{"text":"a&lt;b<br/>c"}` {
		t.Errorf("comment: %+v", r)
	}
}

func TestComments(t *testing.T) {
	c, reqs := server(t, func(*http.Request, string) (int, any) {
		return 200, map[string]any{"comments": []any{
			map[string]any{"id": 3, "version": 2, "text": "<p>hi</p>", "createdBy": map[string]string{"displayName": "Alice"},
				"createdDate": "2024-05-01T10:00:00Z", "modifiedBy": map[string]string{"displayName": "Bob"},
				"modifiedDate": "2024-05-02T10:00:00Z", "isDeleted": false, "url": "https://x/comments/3"},
			map[string]any{"id": 4, "text": "x"},
		}}
	})
	got, err := c.Comments(context.Background(), "P", 5)
	if err != nil || len(got) != 2 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if r := (*reqs)[0]; r.Path != "/Col/P/_apis/wit/workItems/5/comments" {
		t.Errorf("request: %s", r.Path)
	}
	full := got[0]
	if full.ID != 3 || full.Author != "Alice" || full.Text != "<p>hi</p>" || full.Version != 2 || full.ModifiedBy != "Bob" ||
		!full.Created.Equal(time.Date(2024, 5, 1, 10, 0, 0, 0, time.UTC)) || !full.Updated.Equal(time.Date(2024, 5, 2, 10, 0, 0, 0, time.UTC)) ||
		full.IsDeleted || full.URL != "https://x/comments/3" {
		t.Errorf("full comment: %+v", full)
	}
	if minimal := got[1]; minimal.Author != "unknown" || minimal.Version != 0 || minimal.ModifiedBy != "" || !minimal.Updated.IsZero() || minimal.URL != "" {
		t.Errorf("minimal comment: %+v", minimal)
	}
}

func TestPullRequests(t *testing.T) {
	c, reqs := server(t, func(*http.Request, string) (int, any) {
		return 200, map[string]any{"value": []any{
			map[string]any{"pullRequestId": 1, "title": "A", "status": "active", "mergeStatus": "conflicts", "sourceRefName": "refs/heads/feature/x", "targetRefName": "refs/heads/main",
				"createdBy": map[string]string{"displayName": "Alice Smith"}, "repository": map[string]any{"name": "Repo"},
				"reviewers": []any{map[string]any{"vote": 10}}},
			map[string]any{"pullRequestId": 2, "title": "B", "createdBy": map[string]string{"displayName": "Bob"}, "repository": map[string]any{"name": "Other"}},
		}}
	})
	prs, note, err := c.ListPullRequests(context.Background(), domain.PullRequestQuery{Project: "P", Status: "active", Top: 10, Creator: "alice"})
	if err != nil || note != "" {
		t.Fatal(note, err)
	}
	if len(prs) != 1 || prs[0].SourceBranch != "feature/x" || prs[0].Approval != domain.ApprovalApproved || !prs[0].HasConflicts() {
		t.Fatalf("prs: %+v", prs)
	}
	if prs[0].URL != c.Collection()+"/P/_git/Repo/pullrequest/1" {
		t.Errorf("fallback url: %s", prs[0].URL)
	}
	if q := (*reqs)[0].Query; !strings.Contains(q, "searchCriteria.status=active") || !strings.Contains(q, "$top=10") {
		t.Errorf("query: %s", q)
	}

	// The server returned as many as asked for, so older pull requests were not searched.
	_, note, err = c.ListPullRequests(context.Background(), domain.PullRequestQuery{Project: "P", Status: "active", Top: 2, Creator: "alice"})
	if err != nil || note != `only the newest 2 pull requests were searched for "alice"; --top searches up to 500` {
		t.Errorf("note %q %v", note, err)
	}

	// --repo asks the repository's own list, by name or id, rather than filtering the project's.
	prs, _, err = c.ListPullRequests(context.Background(), domain.PullRequestQuery{Project: "P", Status: "active", Top: 10, Repository: "web app"})
	if err != nil || len(prs) != 2 {
		t.Fatalf("repo prs: %+v %v", prs, err)
	}
	if p := (*reqs)[len(*reqs)-1].Path; p != "/Col/P/_apis/git/repositories/web app/pullrequests" {
		t.Errorf("repo path %s", p)
	}
}

func TestPullRequestThreads(t *testing.T) {
	c, reqs := server(t, func(*http.Request, string) (int, any) {
		return 200, map[string]any{"count": 2, "value": []any{
			map[string]any{
				"id": 11, "status": "active", "isDeleted": false,
				"publishedDate": "2024-05-01T10:00:00Z", "lastUpdatedDate": "2024-05-02T10:00:00Z",
				"threadContext": map[string]any{"filePath": "/src/main.go",
					"rightFileStart": map[string]int{"line": 42, "offset": 1}, "rightFileEnd": map[string]int{"line": 42, "offset": 9}},
				"properties": map[string]any{},
				"comments": []any{
					map[string]any{"id": 1, "parentCommentId": 0, "author": map[string]string{"displayName": "Alice", "uniqueName": "DOMAIN\\alice"},
						"content": "Why?", "publishedDate": "2024-05-01T10:00:00Z", "lastUpdatedDate": "2024-05-01T11:00:00Z",
						"lastContentUpdatedDate": "2024-05-01T10:30:00Z", "commentType": "text", "isDeleted": false,
						"usersLiked": []any{map[string]string{"displayName": "Bob"}},
						"_links":     map[string]any{"self": map[string]string{"href": "https://x/comments/1"}}},
					map[string]any{"id": 2, "parentCommentId": 1, "content": "Because.", "commentType": "text"},
				},
			},
			map[string]any{"id": 12, "status": "closed", "threadContext": map[string]any{"filePath": "/old.go",
				"leftFileStart": map[string]int{"line": 7, "offset": 1}},
				"comments": []any{map[string]any{"id": 1, "content": "removed", "commentType": "system", "isDeleted": true}}},
		}}
	})
	threads, err := c.PullRequestThreads(context.Background(), "P", "R", 7)
	if err != nil {
		t.Fatal(err)
	}
	if r := (*reqs)[0]; r.Path != "/Col/P/_apis/git/repositories/R/pullRequests/7/threads" || r.Query != "api-version=6.0" {
		t.Errorf("request: %s ? %s", r.Path, r.Query)
	}
	if len(threads) != 2 {
		t.Fatalf("threads: %+v", threads)
	}
	th := threads[0]
	if th.ID != 11 || th.Status != "active" || th.FilePath != "/src/main.go" || th.Line != 42 || th.IsDeleted ||
		!th.Published.Equal(time.Date(2024, 5, 1, 10, 0, 0, 0, time.UTC)) || !th.Updated.Equal(time.Date(2024, 5, 2, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("thread: %+v", th)
	}
	if len(th.Comments) != 2 {
		t.Fatalf("comments: %+v", th.Comments)
	}
	full := th.Comments[0]
	if full.ID != 1 || full.Author != "Alice" || full.Text != "Why?" || full.Type != "text" || full.ParentID != 0 ||
		!full.Created.Equal(time.Date(2024, 5, 1, 10, 0, 0, 0, time.UTC)) ||
		!full.Updated.Equal(time.Date(2024, 5, 1, 11, 0, 0, 0, time.UTC)) ||
		!full.ContentUpdated.Equal(time.Date(2024, 5, 1, 10, 30, 0, 0, time.UTC)) ||
		len(full.LikedBy) != 1 || full.LikedBy[0] != "Bob" || full.URL != "https://x/comments/1" {
		t.Errorf("full comment: %+v", full)
	}
	if reply := th.Comments[1]; reply.ParentID != 1 || reply.Author != "unknown" || !reply.Created.IsZero() || reply.LikedBy != nil || reply.URL != "" {
		t.Errorf("minimal comment: %+v", reply)
	}
	if left := threads[1]; left.Line != 7 || left.Status != "closed" || !left.Resolved || !left.Comments[0].IsDeleted || left.Comments[0].Type != "system" {
		t.Errorf("left-side thread: %+v", left)
	}
	if th.Resolved {
		t.Error("an active thread is not resolved")
	}
	if _, err := c.PullRequestThreads(context.Background(), "P", "R", 0); err == nil {
		t.Error("expected error for id 0")
	}
}

func TestPullRequestThreadsEmpty(t *testing.T) {
	c, _ := server(t, func(*http.Request, string) (int, any) {
		return 200, map[string]any{"count": 0, "value": []any{}}
	})
	threads, err := c.PullRequestThreads(context.Background(), "P", "R", 7)
	if err != nil || threads == nil || len(threads) != 0 {
		t.Errorf("got %#v, %v; want non-nil empty slice", threads, err)
	}
}

func TestCurrentUser(t *testing.T) {
	c, reqs := server(t, func(*http.Request, string) (int, any) {
		return 200, map[string]any{"authenticatedUser": map[string]string{"uniqueName": "DOMAIN\\me"}}
	})
	if u, err := c.ResolveIdentity(context.Background(), "@Me"); err != nil || u != "DOMAIN\\me" {
		t.Errorf("got %q %v", u, err)
	}
	c.UserIdentity = "cached"
	if u, _ := c.ResolveIdentity(context.Background(), "@me"); u != "cached" || len(*reqs) != 1 {
		t.Errorf("cache not used: %q", u)
	}
	if u, _ := c.ResolveIdentity(context.Background(), " bob "); u != "bob" {
		t.Errorf("passthrough: %q", u)
	}
}

func TestCurrentUserServerShape(t *testing.T) {
	c, reqs := server(t, func(*http.Request, string) (int, any) {
		return 200, map[string]any{"authenticatedUser": map[string]any{
			"id": "u1", "providerDisplayName": "Me Myself",
			"properties": map[string]any{"Account": map[string]string{"$type": "System.String", "$value": "DOMAIN\\me"}},
		}}
	})
	ctx := context.Background()
	for range 2 {
		if u, err := c.CurrentUser(ctx); err != nil || u != "DOMAIN\\me" {
			t.Errorf("got %q %v", u, err)
		}
	}
	// The display name comes from the same answer, which is asked for once.
	if name, err := c.MyDisplayName(ctx); err != nil || name != "Me Myself" || len(*reqs) != 1 {
		t.Errorf("display name %q %v after %d requests", name, err, len(*reqs))
	}
}

// Without a unique name or account, the mail address and then the display name identify the user.
func TestCurrentUserFallbacks(t *testing.T) {
	for _, tc := range []struct {
		user map[string]string
		want string
	}{
		{map[string]string{"mailAddress": "me@example.com", "displayName": "Me"}, "me@example.com"},
		{map[string]string{"customDisplayName": "Me Myself"}, "Me Myself"},
	} {
		c, _ := server(t, func(*http.Request, string) (int, any) {
			return 200, map[string]any{"authenticatedUser": tc.user}
		})
		if u, err := c.CurrentUser(context.Background()); err != nil || u != tc.want {
			t.Errorf("%v: got %q %v, want %q", tc.user, u, err, tc.want)
		}
	}
	c, _ := server(t, func(*http.Request, string) (int, any) {
		return 200, map[string]any{"authenticatedUser": map[string]string{"id": "u1"}}
	})
	if _, err := c.CurrentUser(context.Background()); err == nil {
		t.Error("no identity: expected an error")
	}
}

// A failed "who am I" is asked again on the next call, and a successful one is kept.
func TestWhoAmIRetriesAfterFailure(t *testing.T) {
	down := true
	c, reqs := server(t, func(*http.Request, string) (int, any) {
		if down {
			return 503, map[string]string{"message": "unavailable"}
		}
		return 200, map[string]any{"authenticatedUser": map[string]string{"id": "u1", "displayName": "Me"}}
	})
	ctx := context.Background()
	if _, err := c.MyDisplayName(ctx); err == nil {
		t.Fatal("expected an error while the server is down")
	}
	down = false
	for range 2 {
		if name, err := c.MyDisplayName(ctx); err != nil || name != "Me" {
			t.Fatalf("after recovery: %q %v", name, err)
		}
	}
	if len(*reqs) != 2 {
		t.Errorf("%d requests; want one failed and one kept", len(*reqs))
	}
}

func TestTypeCategories(t *testing.T) {
	c, reqs := server(t, func(*http.Request, string) (int, any) {
		return 200, map[string]any{"value": []any{map[string]any{
			"referenceName": "Microsoft.RequirementCategory", "defaultWorkItemType": map[string]string{"name": "User Story"},
			"workItemTypes": []map[string]string{{"name": "User Story"}},
		}}}
	})
	cats, err := c.TypeCategories(context.Background(), "My Proj")
	if err != nil || len(cats) != 1 || cats[0].Default != "User Story" || cats[0].Types[0] != "User Story" {
		t.Fatalf("%+v %v", cats, err)
	}
	if p := (*reqs)[0].Path; p != "/Col/My Proj/_apis/wit/workitemtypecategories" {
		t.Errorf("path %s", p)
	}
}

func TestBacklogOrdering(t *testing.T) {
	c, reqs := server(t, func(r *http.Request, _ string) (int, any) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/backlogconfiguration"):
			return 200, map[string]any{"backlogFields": map[string]any{"typeFields": map[string]string{"Order": "Microsoft.VSTS.Common.BacklogPriority"}}}
		case strings.Contains(r.URL.Path, "/_apis/projects/"):
			return 200, map[string]any{"defaultTeam": map[string]string{"name": "P Team"}}
		case strings.HasSuffix(r.URL.Path, "/workitemsorder"):
			return 200, map[string]any{"count": 1, "value": []map[string]any{{"id": 3, "order": 1500.5}}}
		case strings.HasSuffix(r.URL.Path, "/wiql"):
			return 200, map[string]any{"workItems": []map[string]int{{"id": 3}}}
		}
		return 200, map[string]any{"value": []any{map[string]any{"id": 3, "fields": map[string]any{"Microsoft.VSTS.Common.BacklogPriority": 2.5e9}}}}
	})
	ctx := context.Background()
	field, err := c.BacklogOrderField(ctx, "P", "")
	if err != nil || field != "Microsoft.VSTS.Common.BacklogPriority" {
		t.Fatalf("field %q %v", field, err)
	}
	if p := (*reqs)[0].Path; p != "/Col/P/_apis/work/backlogconfiguration" {
		t.Errorf("config path %s", p)
	}
	team, err := c.DefaultTeam(ctx, "P")
	if err != nil || team != "P Team" {
		t.Fatalf("team %q %v", team, err)
	}
	items, err := c.ListWorkItems(ctx, domain.WorkItemQuery{Project: "P", Top: 1, OrderField: field})
	if err != nil || items[0].Order != 2.5e9 {
		t.Fatalf("order %+v %v", items, err)
	}
	if q := (*reqs)[3].Query; !strings.Contains(q, "Microsoft.VSTS.Common.BacklogPriority") {
		t.Errorf("batch should request the order field: %s", q)
	}
	orders, err := c.ReorderWorkItems(ctx, "P", "P Team", domain.ReorderOp{IDs: []int{3}, ParentID: 1, PreviousID: 2, NextID: 0})
	if err != nil || orders[3] != 1500.5 {
		t.Fatalf("reorder %v %v", orders, err)
	}
	r := (*reqs)[4]
	if r.Method != "PATCH" || r.Path != "/Col/P/P Team/_apis/work/workitemsorder" || !strings.Contains(r.Query, "6.0-preview.1") ||
		strings.TrimSpace(r.Body) != `{"ids":[3],"parentId":1,"previousId":2,"nextId":0}` {
		t.Errorf("reorder request: %+v", r)
	}
}

func TestRedirectOffOriginKeepsToken(t *testing.T) {
	var leaked string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Get("Authorization")
	}))
	t.Cleanup(other.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(srv.Close)

	c := New(srv.URL+"/Col", "6.0", "secret")
	if _, err := c.CurrentUser(context.Background()); err == nil || !strings.Contains(err.Error(), "refusing redirect") {
		t.Errorf("expected the redirect to be refused, got %v", err)
	}
	if leaked != "" {
		t.Errorf("token sent to another server: %q", leaked)
	}
}

func TestSameOriginDefaultPort(t *testing.T) {
	check := sameOrigin("https://ADO.example.com/Col")
	for target, ok := range map[string]bool{
		"https://ado.example.com:443/Col/x": true,
		"https://ado.example.com/Col/x":     true,
		"https://ado.example.com:8443/x":    false,
		"http://ado.example.com/x":          false,
		"https://evil.example.com/x":        false,
	} {
		u, _ := url.Parse(target)
		if err := check(&http.Request{URL: u}, nil); (err == nil) != ok {
			t.Errorf("%s: got %v, want allowed=%v", target, err, ok)
		}
	}
}

func TestCreatePullRequest(t *testing.T) {
	c, reqs := server(t, func(*http.Request, string) (int, any) {
		return 201, map[string]any{"pullRequestId": 9, "title": "T", "isDraft": true,
			"sourceRefName": "refs/heads/feature/1-x", "targetRefName": "refs/heads/main",
			"repository": map[string]any{"name": "Repo", "project": map[string]string{"name": "My P"}}}
	})
	pr, err := c.CreatePullRequest(context.Background(), domain.PullRequestDraft{
		Project: "My P", RepositoryID: "abc", SourceBranch: "feature/1-x", TargetBranch: "refs/heads/main",
		Title: " T ", IsDraft: true, WorkItemIDs: []int{1, 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	if pr.ID != 9 || !pr.IsDraft || pr.SourceBranch != "feature/1-x" || pr.URL != c.Collection()+"/My%20P/_git/Repo/pullrequest/9" {
		t.Errorf("pr: %+v", pr)
	}
	r := (*reqs)[0]
	if r.Method != http.MethodPost || r.Path != "/Col/My P/_apis/git/repositories/abc/pullrequests" || r.ContentType != "application/json" {
		t.Errorf("request: %+v", r)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(r.Body), &body); err != nil {
		t.Fatal(err)
	}
	want := `{"isDraft":true,"sourceRefName":"refs/heads/feature/1-x","targetRefName":"refs/heads/main","title":"T","workItemRefs":[{"id":"1"},{"id":"2"}]}`
	if got, _ := json.Marshal(body); string(got) != want {
		t.Errorf("body:\n got %s\nwant %s", got, want)
	}
}

func TestStripControls(t *testing.T) {
	for in, want := range map[string]string{
		`{"t":"a\u001b]52;c;eA==\u0007b"}`:                `{"t":"a]52;c;eA==b"}`,
		`{"t":"cr\r\nlf\b\f\u000D\u001B[2J\u009b\u007f"}`: `{"t":"cr\nlf[2J"}`,
		"{\"t\":\"del\x7f c1\u0085 \u00e4\"}":             "{\"t\":\"del c1 \u00e4\"}",
		// Escaped backslashes are text, not the start of an escape.
		`{"t":"C:\\new\\b\\u001b \"q\" \/ \t\u00e4\ud83d\ude00"}`: `{"t":"C:\\new\\b\\u001b \"q\" \/ \t\u00e4\ud83d\ude00"}`,
		`[1,true,null,{"a":[]}]`:                                  `[1,true,null,{"a":[]}]`,
	} {
		if got := string(stripControls([]byte(in))); got != want {
			t.Errorf("stripControls(%s)\n got %s\nwant %s", in, got, want)
		}
	}
}

// Text other users write reaches the terminal without its controls, whichever way it is decoded.
func TestResponsesDropControls(t *testing.T) {
	osc52 := "\x1b]52;c;ZWNobyBwd25lZA==\x07"
	c, _ := server(t, func(*http.Request, string) (int, any) {
		return 200, map[string]any{"id": 1, "fields": map[string]any{
			"System.Title": "Hello " + osc52 + "world", "System.State": "New\u009b2J",
			"System.AssignedTo": map[string]string{"displayName": "Eve\x1b[2J"},
		}}
	})
	w, err := c.GetWorkItem(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if w.Title != "Hello ]52;c;ZWNobyBwd25lZA==world" || w.State != "New2J" || w.AssignedTo != "Eve[2J" {
		t.Errorf("controls left: %q %q %q", w.Title, w.State, w.AssignedTo)
	}
	c, _ = server(t, func(*http.Request, string) (int, any) {
		return 400, map[string]string{"message": "bad title " + osc52}
	})
	if _, err := c.GetWorkItem(context.Background(), 1); err == nil || strings.ContainsAny(err.Error(), "\x1b\x07") {
		t.Errorf("error message keeps controls: %q", err)
	}
}

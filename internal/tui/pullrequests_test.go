package tui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/ville6000/tfs/internal/ado"
	"github.com/ville6000/tfs/internal/domain"
)

// A note on what the list leaves out is shown in the status line.
func TestPullRequestListNote(t *testing.T) {
	l := NewPullRequestList("prs", &Actions{}, nil)
	_, cmd := l.Update(pullRequestsLoadedMsg{screen: l.id, note: "only the newest 50 pull requests were searched"})
	if msg, ok := run(cmd).(StatusMsg); !ok || msg.Err || msg.Text != "only the newest 50 pull requests were searched" {
		t.Errorf("status %#v", run(cmd))
	}
	if _, cmd := l.Update(pullRequestsLoadedMsg{screen: l.id}); cmd != nil {
		t.Errorf("no note, no status: %#v", run(cmd))
	}
}

func TestPullRequestListMarks(t *testing.T) {
	l := NewPullRequestList("prs", &Actions{}, func(context.Context) ([]domain.PullRequest, string, error) { return nil, "", nil })
	l.SetSize(120, 10)
	l.Update(pullRequestsLoadedMsg{screen: l.id, prs: []domain.PullRequest{
		{ID: 5, Status: "active", Title: "Fix login", MergeStatus: "conflicts"},
		{ID: 6, Status: "active", Title: "Add reset", IsDraft: true, MergeStatus: "succeeded"},
		{ID: 7, Status: "abandoned", Title: "Old idea", MergeStatus: "conflicts"},
	}})
	view := ansi.Strip(l.View())
	for _, want := range []string{"[conflicts] Fix login", "[draft] Add reset"} {
		if !strings.Contains(view, want) {
			t.Errorf("missing %q in:\n%s", want, view)
		}
	}
	if strings.Contains(view, "[conflicts] Old idea") {
		t.Errorf("an abandoned pull request has nothing to merge:\n%s", view)
	}
}

func TestPullRequestDetailComments(t *testing.T) {
	pr := domain.PullRequest{ID: 7, Title: "T", Repository: "R"}
	d := NewPullRequestDetail(&Actions{}, pr)
	if d.Init() == nil {
		t.Fatal("opening without threads should load them")
	}
	d.SetSize(80, 40)
	if view := ansi.Strip(d.View()); !strings.Contains(view, "Loading comments…") {
		t.Errorf("loading:\n%s", view)
	}

	d.Update(threadsLoadedMsg{screen: d.sid + 1, seq: d.loadSeq, err: errors.New("other screen")})
	if view := ansi.Strip(d.View()); !strings.Contains(view, "Loading comments…") {
		t.Errorf("a message for another screen changed this one:\n%s", view)
	}

	loaded := pr
	loaded.Threads = []domain.CommentThread{
		{ID: 1, Status: "active", Comments: []domain.Comment{{ID: 1, Author: "Alice", Text: "open question"}}},
		{ID: 2, Status: "fixed", Resolved: true, Comments: []domain.Comment{{ID: 1, Author: "Bob", Text: "settled"}}},
	}
	if _, cmd := d.Update(threadsLoadedMsg{screen: d.sid, seq: d.loadSeq, pr: loaded}); cmd != nil {
		t.Error("a clean load needs no status")
	}
	view := ansi.Strip(d.View())
	if !strings.Contains(view, "open question") || strings.Contains(view, "settled") || !strings.Contains(view, "1 comment hidden") || strings.Contains(view, "Loading") {
		t.Errorf("resolved thread should start collapsed:\n%s", view)
	}
	if !strings.Contains(helpText(d.Help()), "e show resolved") || !strings.Contains(helpText(d.Help()), "r refresh") {
		t.Errorf("help: %s", helpText(d.Help()))
	}

	d.Update(press("e"))
	if view := ansi.Strip(d.View()); !strings.Contains(view, "settled") || !strings.Contains(helpText(d.Help()), "e hide resolved") {
		t.Errorf("e should expand resolved threads:\n%s\n%s", view, helpText(d.Help()))
	}
	d.Update(press("e"))
	if view := ansi.Strip(d.View()); strings.Contains(view, "settled") {
		t.Errorf("e again should collapse them:\n%s", view)
	}

	_, cmd := d.Update(threadsLoadedMsg{screen: d.sid, seq: d.loadSeq, pr: loaded, mentionErr: errors.New("could not resolve mentioned users: boom")})
	if msg, ok := cmd().(StatusMsg); !ok || !msg.Err || !strings.Contains(msg.Text, "boom") {
		t.Errorf("mention failure status: %+v", msg)
	}
	if view := ansi.Strip(d.View()); !strings.Contains(view, "open question") {
		t.Errorf("threads should stay after a mention failure:\n%s", view)
	}

	// r starts a newer load; a late answer from the older one must not replace what is shown.
	if _, cmd := d.Update(press("r")); cmd == nil {
		t.Fatal("r should start a load")
	}
	older := pr
	older.Threads = []domain.CommentThread{{ID: 9, Comments: []domain.Comment{{ID: 1, Author: "Old", Text: "stale snapshot"}}}}
	d.Update(threadsLoadedMsg{screen: d.sid, seq: d.loadSeq - 1, pr: older})
	if view := ansi.Strip(d.View()); strings.Contains(view, "stale snapshot") || !strings.Contains(view, "open question") {
		t.Errorf("an older load replaced the newer one:\n%s", view)
	}
	d.Update(threadsLoadedMsg{screen: d.sid, seq: d.loadSeq, pr: older})
	if view := ansi.Strip(d.View()); !strings.Contains(view, "stale snapshot") {
		t.Errorf("the newest load should be applied:\n%s", view)
	}

	// A failed thread load still shows the description's resolved mentions.
	const guid = "ae5d2e8c-1a2b-4c3d-9e8f-0123456789ab"
	withMention := domain.PullRequest{ID: 8, Title: "T", Description: "cc @<" + guid + ">"}
	failed := NewPullRequestDetail(&Actions{}, withMention)
	failed.SetSize(80, 40)
	named := withMention
	named.Mentions = []domain.User{{GUID: guid, DisplayName: "Dana"}}
	_, cmd = failed.Update(threadsLoadedMsg{screen: failed.sid, seq: failed.loadSeq, pr: named, err: errors.New("forbidden")})
	if msg, ok := cmd().(StatusMsg); !ok || !msg.Err {
		t.Errorf("load failure status: %+v", msg)
	}
	if view := ansi.Strip(failed.View()); !strings.Contains(view, "Comments could not be loaded: forbidden") || strings.Contains(view, "Loading") || !strings.Contains(view, "cc @Dana") {
		t.Errorf("load failure:\n%s", view)
	}

	if NewPullRequestDetail(&Actions{}, loaded).Init() != nil {
		t.Error("threads the caller fetched should not be loaded again")
	}
}

func TestPullRequestDetailFetch(t *testing.T) {
	const guid = "ae5d2e8c-1a2b-4c3d-9e8f-0123456789ab"
	threadsFail, prFail := false, false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_apis/git/pullrequests/7") && prFail:
			w.WriteHeader(http.StatusServiceUnavailable)
		case strings.HasSuffix(r.URL.Path, "/_apis/git/pullrequests/7"):
			_ = json.NewEncoder(w).Encode(map[string]any{"pullRequestId": 7, "title": "Renamed", "status": "active",
				"description": "cc @<" + guid + "> and the part that lists cut",
				"repository":  map[string]any{"name": "R", "project": map[string]string{"name": "P"}}})
		case strings.HasSuffix(r.URL.Path, "/threads") && threadsFail:
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "no access"})
		case strings.HasSuffix(r.URL.Path, "/threads"):
			_ = json.NewEncoder(w).Encode(map[string]any{"value": []any{map[string]any{"id": 1, "status": "active", "comments": []any{
				map[string]any{"id": 1, "content": "ping @<" + strings.ToUpper(guid) + ">", "commentType": "text", "author": map[string]string{"displayName": "Alice"}}}}}})
		case strings.HasSuffix(r.URL.Path, "/_apis/identities"):
			_ = json.NewEncoder(w).Encode(map[string]any{"value": []any{map[string]any{"id": guid, "providerDisplayName": "Dana"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	act := &Actions{Client: ado.New(srv.URL+"/Col", "6.0", "pat")}
	pr := domain.PullRequest{ID: 7, Title: "T", Project: "P", Repository: "R", Description: "cc @<" + guid + ">"}

	d := NewPullRequestDetail(act, pr)
	d.SetSize(80, 40)
	d.Init()
	if _, cmd := d.Update(d.fetch(d.pr, d.loadSeq)); cmd != nil {
		t.Errorf("clean fetch reported a status: %+v", cmd())
	}
	if view := ansi.Strip(d.View()); !strings.Contains(view, "ping @Dana") || !strings.Contains(view, "cc @Dana") || !strings.Contains(view, "Alice") {
		t.Errorf("fetched view:\n%s", view)
	}
	// The pull request from the list has a cut description, and may be out of date.
	if view := ansi.Strip(d.View()); !strings.Contains(view, "the part that lists cut") || !strings.Contains(view, "Renamed") {
		t.Errorf("the pull request was not read again:\n%s", view)
	}

	prFail = true
	stale := NewPullRequestDetail(act, pr)
	stale.SetSize(120, 40)
	stale.Init()
	if _, cmd := stale.Update(stale.fetch(stale.pr, stale.loadSeq)); cmd == nil {
		t.Error("a pull request that could not be read again should be reported")
	}
	if view := ansi.Strip(stale.View()); !strings.Contains(view, "description may be cut short") || !strings.Contains(view, "ping @Dana") {
		t.Errorf("a failed read of the pull request should say so and keep the rest:\n%s", view)
	}
	prFail = false

	threadsFail = true
	failed := NewPullRequestDetail(act, pr)
	failed.SetSize(80, 40)
	failed.Init()
	if _, cmd := failed.Update(failed.fetch(failed.pr, failed.loadSeq)); cmd == nil {
		t.Error("a failed fetch should report a status")
	}
	if view := ansi.Strip(failed.View()); !strings.Contains(view, "Comments could not be loaded") || !strings.Contains(view, "cc @Dana") {
		t.Errorf("failed fetch view:\n%s", view)
	}

	// fetch runs off the UI goroutine, so a failed refresh must not write into the comments on screen.
	shown := pr
	shown.Threads = []domain.CommentThread{{ID: 1, Comments: []domain.Comment{{ID: 1, Author: "Alice", Text: "ping @<" + guid + ">"}}}}
	refreshed := NewPullRequestDetail(act, shown)
	refreshed.fetch(refreshed.pr, refreshed.loadSeq)
	if m := refreshed.pr.Threads[0].Comments[0].Mentions; m != nil {
		t.Errorf("a failed refresh wrote into the threads on screen: %+v", m)
	}
}

// Approving or setting auto-complete re-reads the pull request without its threads, and may land
// before or after the comments load; the detail keeps both.
func TestPullRequestDetailChangeKeepsThreads(t *testing.T) {
	pr := domain.PullRequest{ID: 7, Title: "T", Repository: "R"}
	d := NewPullRequestDetail(&Actions{}, pr)
	d.Init()
	d.SetSize(100, 40)
	changed := pr
	changed.AutoCompleteSetBy = "Me"
	loaded := pr
	loaded.Threads = []domain.CommentThread{{ID: 1, Status: "active", Comments: []domain.Comment{{ID: 1, Author: "Alice", Text: "open question"}}}}

	d.Update(pullRequestChangedMsg{changed})
	d.Update(threadsLoadedMsg{screen: d.sid, seq: d.loadSeq, pr: loaded})
	if view := ansi.Strip(d.View()); !strings.Contains(view, "set by Me") || !strings.Contains(view, "open question") {
		t.Errorf("load finishing after the change:\n%s", view)
	}
	d.Update(pullRequestChangedMsg{changed})
	if view := ansi.Strip(d.View()); !strings.Contains(view, "open question") {
		t.Errorf("change after the load dropped the threads:\n%s", view)
	}
}

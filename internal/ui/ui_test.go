package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/ville6000/tfs/internal/domain"
)

func TestHTMLToMarkdownKeepsBreaks(t *testing.T) {
	md := HTMLToMarkdown("<p>Steps:<br>1. open<br>2. look</p>", "")
	out := ansi.Strip(RenderMarkdown(md, 80, true))
	lines := strings.Split(out, "\n")
	var trimmed []string
	for _, l := range lines {
		if l = strings.TrimSpace(l); l != "" {
			trimmed = append(trimmed, l)
		}
	}
	if len(trimmed) != 3 || trimmed[0] != "Steps:" || trimmed[2] != "2. look" {
		t.Errorf("line breaks lost: %q", trimmed)
	}
}

func TestWorkItemMarkdownSections(t *testing.T) {
	md := WorkItemMarkdown(domain.WorkItemDetail{ReproSteps: "Open the app"}, "")
	if !strings.Contains(md, "## Description\n\n_none_") || !strings.Contains(md, "## Repro steps\n\nOpen the app") ||
		strings.Contains(md, "Acceptance criteria") {
		t.Errorf("sections:\n%s", md)
	}
}

func TestFormatLog(t *testing.T) {
	in := "\ufeff2026-10-13T09:00:00.1234567Z ##[section]Starting: npm test\r\n" +
		"2026-10-13T09:00:01.0000000Z ##[command]npm test\n" +
		"2026-10-13T09:00:02Z plain output\n" +
		"##[group]Details\n##[endgroup]\n" +
		"2026-10-13T09:00:03.5Z ##[error]2 tests failed\n" +
		"##[warning]deprecated\n"
	want := "Starting: npm test\n$ npm test\nplain output\nDetails\nerror: 2 tests failed\nwarning: deprecated"
	if got := FormatLog(in, false); got != want {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}
	if got := ansi.Strip(FormatLog("##[error]boom", true)); got != "✘ boom" {
		t.Errorf("styled: %q", got)
	}
}

func TestFormatDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{0: "", 45 * time.Second: "45s", 192 * time.Second: "3m12s", 64 * time.Minute: "1h04m"} {
		if got := FormatDuration(d); got != want {
			t.Errorf("%v: %q", d, got)
		}
	}
}

func TestFormatAge(t *testing.T) {
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]string{30 * time.Second: "now", 5 * time.Minute: "5m", 3 * time.Hour: "3h", 50 * time.Hour: "2d"} {
		if got := FormatAge(now.Add(-d), now); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
	if got := FormatAge(time.Time{}, now); got != "" {
		t.Errorf("zero time: %q", got)
	}
}

func TestGroupName(t *testing.T) {
	for in, want := range map[string]string{
		`[Portal]\Web Team`: "Web Team", `[DefaultCollection]\Reviewers`: "Reviewers",
		"Web Team": "Web Team", `CONTOSO\devs`: `CONTOSO\devs`, `[Portal]\`: `[Portal]\`,
	} {
		if got := GroupName(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestPullRequestTitle(t *testing.T) {
	for _, c := range []struct {
		pr   domain.PullRequest
		want string
		red  bool
	}{
		{domain.PullRequest{Title: "Fix", MergeStatus: "succeeded"}, "Fix", false},
		{domain.PullRequest{Title: "Fix", MergeStatus: "queued", IsDraft: true}, "[draft] Fix", false},
		{domain.PullRequest{Title: "Fix", MergeStatus: "conflicts"}, "[conflicts] Fix", true},
		{domain.PullRequest{Title: "Fix", MergeStatus: "Conflicts", IsDraft: true}, "[draft] [conflicts] Fix", true},
		{domain.PullRequest{Title: "Fix", MergeStatus: "conflicts", Status: "completed"}, "Fix", false},
	} {
		title, style := PullRequestTitle(c.pr)
		if red := style.GetForeground() == Danger.GetForeground(); title != c.want || red != c.red {
			t.Errorf("%+v: %q, red %v", c.pr, title, red)
		}
	}
}

func TestRenderPullRequestMarks(t *testing.T) {
	pr := domain.PullRequest{ID: 5, Title: "Fix login", Status: "active", IsDraft: true, MergeStatus: "conflicts"}
	if got := ansi.Strip(RenderPullRequest(pr, 80, false)); !strings.HasPrefix(got, "!5 Fix login [draft] [conflicts]\n") {
		t.Errorf("got:\n%s", got)
	}
	pr.IsDraft, pr.MergeStatus = false, "succeeded"
	if got := ansi.Strip(RenderPullRequest(pr, 80, false)); !strings.HasPrefix(got, "!5 Fix login\n") {
		t.Errorf("got:\n%s", got)
	}
}

func TestRenderPullRequestComments(t *testing.T) {
	pr := domain.PullRequest{ID: 7, Title: "T", Repository: "R"}
	if out := ansi.Strip(RenderPullRequest(pr, 80, false)); strings.Contains(out, "Comments") {
		t.Errorf("comments section without --comments:\n%s", out)
	}

	pr.Threads = []domain.CommentThread{
		{ID: 1, Status: "active", FilePath: "/src/main.go", Line: 42, Comments: []domain.Comment{
			{Author: "Alice", Text: "Why this?", Type: "text"},
			{Author: "Bob", Text: "Because.", Type: "text", ParentID: 1},
		}},
		{ID: 2, Status: "fixed", Comments: []domain.Comment{{Author: "Carol", Text: "General note", Type: "text"}}},
		{ID: 3, Comments: []domain.Comment{{Author: "System", Text: "voted approve", Type: "system"}}},
	}
	out := ansi.Strip(RenderPullRequest(pr, 80, false))
	for _, want := range []string{"Comments (2)", "/src/main.go:42 · active", "Alice", "Why this?", "Bob", "Because.", "General · fixed", "General note"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "voted approve") {
		t.Errorf("system comment rendered:\n%s", out)
	}

	pr.Threads = []domain.CommentThread{}
	if out := ansi.Strip(RenderPullRequest(pr, 80, false)); !strings.Contains(out, "Comments (0)") || !strings.Contains(out, "No comments.") {
		t.Errorf("empty comments:\n%s", out)
	}
}

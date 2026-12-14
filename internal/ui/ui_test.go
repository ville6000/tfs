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
	// The build's own colors and escapes are dropped, so its output cannot drive the terminal.
	in = "\x1b[32mok\x1b[0m \x1b]52;c;ZQ==\x07copy\x1b]0;title\x1b\\ bell\x07 c1\u009b2J\r\n"
	if got := FormatLog(in, true); got != "ok copy bell c12J" {
		t.Errorf("controls: %q", got)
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
	if got := ansi.Strip(RenderPullRequest(pr, 80, false, false)); !strings.HasPrefix(got, "!5 Fix login [draft] [conflicts]\n") {
		t.Errorf("got:\n%s", got)
	}
	pr.IsDraft, pr.MergeStatus = false, "succeeded"
	if got := ansi.Strip(RenderPullRequest(pr, 80, false, false)); !strings.HasPrefix(got, "!5 Fix login\n") {
		t.Errorf("got:\n%s", got)
	}
}

func TestRenderPullRequestComments(t *testing.T) {
	const guid = "ae5d2e8c-1a2b-4c3d-9e8f-0123456789ab"
	dana := []domain.User{{GUID: guid, DisplayName: "Dana"}}
	pr := domain.PullRequest{ID: 7, Title: "T", Repository: "R", Description: "cc @<AE5D2E8C-1A2B-4C3D-9E8F-0123456789AB>", Mentions: dana}
	if out := ansi.Strip(RenderPullRequest(pr, 80, false, false)); strings.Contains(out, "Comments") || !strings.Contains(out, "cc @Dana") {
		t.Errorf("without threads:\n%s", out)
	}

	pr.Threads = []domain.CommentThread{
		{ID: 1, Status: "active", FilePath: "/src/main.go", Line: 42, Comments: []domain.Comment{
			{ID: 1, Author: "Alice", Text: "Why this?", Type: "text"},
			{ID: 2, Author: "Bob", Text: "Because.\nSecond line.", Type: "text", ParentID: 1},
			{ID: 3, Author: "Alice", Text: "Thanks @<" + guid + ">", Type: "text", ParentID: 2, Mentions: dana},
			{ID: 4, Author: "Eve", Text: "Orphan", Type: "text", ParentID: 9},
		}},
		{ID: 2, Status: "fixed", Resolved: true, Comments: []domain.Comment{{ID: 1, Author: "Carol", Text: "General note", Type: "text"}}},
		{ID: 3, Comments: []domain.Comment{{ID: 1, Author: "System", Text: "voted approve", Type: "system"}}},
	}
	out := ansi.Strip(RenderPullRequest(pr, 80, false, false))
	for _, want := range []string{
		"Comments (2)", "### `/src/main.go:42` · Active", "**Alice**\n\nWhy this?",
		"> **Bob**\n>\n> Because.\n> Second line.", ">> **Alice**\n>>\n>> Thanks @Dana",
		"\n**Eve**\n\nOrphan", "### General · Resolved", "General note",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "voted approve") {
		t.Errorf("system comment rendered:\n%s", out)
	}

	collapsed := ansi.Strip(RenderPullRequest(pr, 80, false, true))
	if !strings.Contains(collapsed, "### General · Resolved\n\n_1 comment hidden_") || strings.Contains(collapsed, "General note") || !strings.Contains(collapsed, "Why this?") {
		t.Errorf("collapsed resolved thread:\n%s", collapsed)
	}

	// Styled output runs the Markdown renderer, which must not read a path as emphasis.
	pr.Threads = []domain.CommentThread{{ID: 1, FilePath: "/pkg/__init__.py", Line: 3, Comments: []domain.Comment{{ID: 1, Author: "A", Text: "x"}}}}
	if out := ansi.Strip(RenderPullRequest(pr, 80, true, false)); !strings.Contains(out, "/pkg/__init__.py:3") {
		t.Errorf("styled path mangled:\n%s", out)
	}
	// A backtick in the path must not close the code span early.
	pr.Threads[0].FilePath = "/docs/a`b.md"
	if out := ansi.Strip(RenderPullRequest(pr, 80, true, false)); !strings.Contains(out, "/docs/a`b.md:3") {
		t.Errorf("backticked path mangled:\n%s", out)
	}

	pr.Threads = []domain.CommentThread{}
	if out := ansi.Strip(RenderPullRequest(pr, 80, false, false)); !strings.Contains(out, "Comments (0)") || !strings.Contains(out, "No comments.") {
		t.Errorf("empty comments:\n%s", out)
	}
}

func TestRenderStripsTerminalControls(t *testing.T) {
	osc52 := "\x1b]52;c;ZWNobyBwd25lZA==\x07" // clipboard write
	title := "\x1b]0;owned\x07"               // window title
	clear := "\x1b[2J"                        // clear screen
	pr := domain.PullRequest{ID: 1, Title: "T" + title, CreatedBy: "Eve" + clear, Description: "d" + osc52,
		Reviewers: []domain.Reviewer{{Name: "R" + osc52}},
		Threads: []domain.CommentThread{{ID: 1, FilePath: "/a" + title + ".go", Comments: []domain.Comment{
			{ID: 1, Author: "Mallory" + clear, Text: "hello " + osc52 + " world\r\nnext"},
		}}}}
	for _, styled := range []bool{false, true} {
		out := RenderPullRequest(pr, 80, styled, false)
		for _, bad := range []string{"\x1b]", "\x07", "\x1b[2J", "\r"} {
			if strings.Contains(out, bad) {
				t.Errorf("styled=%v: output contains %q", styled, bad)
			}
		}
		if plain := ansi.Strip(out); !strings.Contains(plain, "hello ]52;c;ZWNobyBwd25lZA== world") || !strings.Contains(plain, "Mallory[2J") {
			t.Errorf("styled=%v: text around the controls should remain:\n%s", styled, plain)
		}
	}

	// glamour decodes character references after controls are removed, so an encoded control must not
	// come back either. Go's decoder accepts a missing ';' and wraps &#4294967323; around to ESC.
	enc := "a&#x1b;]52;c;eA==&#7;b &#27[2J c&#4294967323;[2J `&#x1B;]0;x&#x07;` d&&#27;#27;[2J e&\\#27;[2J"
	pr = domain.PullRequest{ID: 1, Title: "T", Description: enc,
		Threads: []domain.CommentThread{{ID: 1, Comments: []domain.Comment{{ID: 1, Author: "A", Text: enc}}}}}
	out := RenderPullRequest(pr, 120, true, false)
	for _, bad := range []string{"\x1b]", "\x07", "\x1b[2J"} {
		if strings.Contains(out, bad) {
			t.Errorf("an encoded control decoded to %q:\n%q", bad, out)
		}
	}
	if plain := ansi.Strip(out); !strings.Contains(plain, "a&#x1b;]52;c;eA==&#7;b") {
		t.Errorf("encoded controls should show as written:\n%s", plain)
	}
	if plain := RenderPullRequest(pr, 120, false, false); !strings.Contains(plain, enc) {
		t.Errorf("unstyled output should keep the text as written:\n%s", plain)
	}

	w := domain.WorkItem{ID: 1, Title: "W" + title, AssignedTo: "A" + clear, Tags: "t" + osc52}
	if out := WorkItemHeader(w); strings.Contains(out, "\x1b]") || strings.Contains(out, "\x07") || strings.Contains(out, "\x1b[2J") {
		t.Errorf("work item header keeps control sequences: %q", out)
	}
}

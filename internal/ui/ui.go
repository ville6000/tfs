// Package ui holds the styles and rendering helpers shared by the static printers and the TUI.
package ui

import (
	"fmt"
	"html"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"charm.land/glamour/v2"
	"charm.land/lipgloss/v2"
	htmltomarkdown "github.com/JohannesKaufmann/html-to-markdown/v2"
	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/charmbracelet/x/term"

	"github.com/ville6000/tfs/internal/domain"
)

// ANSI palette colors follow the user's terminal theme, so they read well on light and dark
// backgrounds alike.
var (
	ColorAccent  = lipgloss.Color("4")
	ColorMuted   = lipgloss.Color("8")
	ColorOK      = lipgloss.Color("2")
	ColorWarn    = lipgloss.Color("3")
	ColorDanger  = lipgloss.Color("1")
	ColorSpecial = lipgloss.Color("5")
	ColorInfo    = lipgloss.Color("6")
)

// Common styles.
var (
	Bold   = lipgloss.NewStyle().Bold(true)
	Muted  = lipgloss.NewStyle().Foreground(ColorMuted)
	Accent = lipgloss.NewStyle().Foreground(ColorAccent)
	OK     = lipgloss.NewStyle().Foreground(ColorOK)
	Warn   = lipgloss.NewStyle().Foreground(ColorWarn)
	Danger = lipgloss.NewStyle().Foreground(ColorDanger)
	Header = lipgloss.NewStyle().Bold(true).Foreground(ColorAccent)
	ID     = lipgloss.NewStyle().Foreground(ColorInfo)
)

// StateStyle colors a work item state by its category.
func StateStyle(state string) lipgloss.Style {
	switch strings.ToLower(state) {
	case "new", "to do", "proposed", "approved":
		return lipgloss.NewStyle().Foreground(ColorAccent)
	case "active", "in progress", "committed", "doing", "open":
		return lipgloss.NewStyle().Foreground(ColorWarn)
	case "resolved", "closed", "done", "completed":
		return lipgloss.NewStyle().Foreground(ColorOK)
	case "removed", "cut", "abandoned":
		return Muted
	}
	return lipgloss.NewStyle()
}

// TypeStyle colors a work item type.
func TypeStyle(t string) lipgloss.Style {
	switch strings.ToLower(t) {
	case "epic":
		return lipgloss.NewStyle().Foreground(ColorWarn).Bold(true)
	case "feature":
		return lipgloss.NewStyle().Foreground(ColorSpecial)
	case "user story", "product backlog item", "requirement":
		return lipgloss.NewStyle().Foreground(ColorAccent)
	case "bug", "issue", "impediment":
		return lipgloss.NewStyle().Foreground(ColorDanger)
	case "task":
		return lipgloss.NewStyle().Foreground(ColorInfo)
	}
	return lipgloss.NewStyle()
}

// ApprovalStyle colors a pull request approval.
func ApprovalStyle(a domain.Approval) lipgloss.Style {
	switch a {
	case domain.ApprovalApproved:
		return OK
	case domain.ApprovalApprovedWithSuggestions:
		return lipgloss.NewStyle().Foreground(ColorInfo)
	case domain.ApprovalWaitingForAuthor:
		return Warn
	case domain.ApprovalRejected:
		return Danger
	}
	return Muted
}

// VoteLabel renders a reviewer vote.
func VoteLabel(vote int) string {
	switch {
	case vote >= 10:
		return OK.Render("✔ approved")
	case vote >= 5:
		return lipgloss.NewStyle().Foreground(ColorInfo).Render("✔ approved with suggestions")
	case vote == -5:
		return Warn.Render("… waiting for author")
	case vote <= -10:
		return Danger.Render("✘ rejected")
	}
	return Muted.Render("· no vote")
}

// OrDash returns s, or a dash when blank.
func OrDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}

var (
	darkOnce sync.Once
	dark     = true
)

// IsDark reports whether the terminal has a dark background (true when unknown).
func IsDark() bool {
	darkOnce.Do(func() {
		if term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd()) {
			dark = lipgloss.HasDarkBackground(os.Stdin, os.Stdout)
		}
	})
	return dark
}

// HTMLToMarkdown converts the HTML stored in rich-text fields and comments to Markdown.
// domain resolves relative links (e.g. attachments) against the collection URL.
func HTMLToMarkdown(html, domainURL string) string {
	if strings.TrimSpace(html) == "" {
		return ""
	}
	var opts []converter.ConvertOptionFunc
	if domainURL != "" {
		opts = append(opts, converter.WithDomain(domainURL))
	}
	md, err := htmltomarkdown.ConvertString(html, opts...)
	if err != nil {
		return html
	}
	return strings.TrimSpace(md)
}

// sanitize drops C0 and C1 control characters, keeping newline and tab, from text that came from
// the server. Titles, comments, names and paths are written by other users, and an ESC or BEL
// left in them drives the viewer's terminal: it can rewrite what is on screen, retitle the
// window, or replace the clipboard through OSC 52. Styling is added after sanitizing, so the
// escape sequences lipgloss and glamour emit are unaffected.
func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			return -1
		}
		return r
	}, s)
}

// charRef matches a numeric character reference the way html.UnescapeString reads one: every
// digit is taken and the closing ';' is optional.
var charRef = regexp.MustCompile(`&#(?:[xX][0-9a-fA-F]+|[0-9]+);?`)

// RenderMarkdown renders Markdown for the terminal at the given width. When styled is false the
// Markdown is returned as plain text. Control characters are removed first (see sanitize), and
// when styled, a character reference that decodes to one is shown as written.
func RenderMarkdown(md string, width int, styled bool) string {
	md = sanitize(md)
	if !styled {
		return md
	}
	// glamour runs html.UnescapeString on text and code spans, which would turn &#x1b; back into
	// ESC. A reference that decodes to a control has its '&' escaped, so it shows as written.
	md = charRef.ReplaceAllStringFunc(md, func(ref string) string {
		if s := html.UnescapeString(ref); sanitize(s) != s {
			return "&amp;" + ref[1:]
		}
		return ref
	})
	style := "dark"
	if s := os.Getenv("GLAMOUR_STYLE"); s != "" {
		style = s
	} else if !IsDark() {
		style = "light"
	}
	r, err := glamour.NewTermRenderer(glamour.WithStandardStyle(style), glamour.WithWordWrap(max(20, width-2)), glamour.WithPreservedNewLines())
	if err != nil {
		return md
	}
	out, err := r.Render(md)
	if err != nil {
		return md
	}
	return strings.Trim(out, "\n")
}

// WorkItemHeader renders the title and metadata lines of a work item.
func WorkItemHeader(w domain.WorkItem) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s\n", ID.Render(fmt.Sprintf("#%d", w.ID)), Bold.Render(sanitize(w.Title)))
	meta := []string{
		TypeStyle(w.Type).Render(sanitize(w.Type)),
		StateStyle(w.State).Render(sanitize(w.State)),
		"assigned: " + OrDash(sanitize(w.AssignedTo)),
	}
	if w.HasParent() {
		meta = append(meta, fmt.Sprintf("parent: #%d", w.ParentID))
	}
	if w.Tags != "" {
		meta = append(meta, "tags: "+sanitize(w.Tags))
	}
	b.WriteString(strings.Join(meta, Muted.Render("  ·  ")) + "\n")
	b.WriteString(Muted.Render(sanitize(w.URL)))
	return b.String()
}

// WorkItemMarkdown renders description, repro steps, acceptance criteria and comments as Markdown.
func WorkItemMarkdown(d domain.WorkItemDetail, collection string) string {
	var b strings.Builder
	section := func(title, html string) {
		b.WriteString("## " + title + "\n\n")
		if md := HTMLToMarkdown(html, collection); md != "" {
			b.WriteString(md + "\n\n")
		} else {
			b.WriteString("_none_\n\n")
		}
	}
	section("Description", d.Description)
	if strings.TrimSpace(d.ReproSteps) != "" {
		section("Repro steps", d.ReproSteps)
	}
	if strings.TrimSpace(d.AcceptanceCriteria) != "" {
		section("Acceptance criteria", d.AcceptanceCriteria)
	}
	fmt.Fprintf(&b, "## Comments (%d)\n\n", len(d.Comments))
	for i, c := range d.Comments {
		if i > 0 {
			b.WriteString("---\n\n")
		}
		fmt.Fprintf(&b, "**%s** · %s\n\n%s\n\n", c.Author, FormatTime(c.Created), HTMLToMarkdown(c.Text, collection))
	}
	return b.String()
}

// RenderWorkItem renders a full work item view.
func RenderWorkItem(d domain.WorkItemDetail, collection string, width int, styled bool) string {
	return WorkItemHeader(d.WorkItem) + "\n\n" + RenderMarkdown(WorkItemMarkdown(d, collection), width, styled)
}

// RenderPullRequest renders a full pull request view; collapseResolved shows resolved comment
// threads as their heading only.
func RenderPullRequest(pr domain.PullRequest, width int, styled, collapseResolved bool) string {
	var b strings.Builder
	title := Bold.Render(sanitize(pr.Title))
	if pr.IsDraft {
		title += Muted.Render(" [draft]")
	}
	if pr.HasConflicts() {
		title += Danger.Render(" [conflicts]")
	}
	fmt.Fprintf(&b, "%s %s\n", ID.Render(fmt.Sprintf("!%d", pr.ID)), title)
	fmt.Fprintf(&b, "%s  %s → %s\n", Accent.Render(sanitize(pr.Repository)), sanitize(pr.SourceBranch), sanitize(pr.TargetBranch))
	fmt.Fprintf(&b, "%s  ·  %s  ·  by %s  ·  %s\n", sanitize(pr.Status), ApprovalStyle(pr.Approval).Render(pr.Approval.String()), sanitize(pr.CreatedBy), FormatTime(pr.Created))
	if pr.HasAutoComplete() {
		fmt.Fprintf(&b, "%s %s  ·  set by %s\n", OK.Render("auto-complete:"), sanitize(pr.CompletionOptions.Summary()), sanitize(pr.AutoCompleteSetBy))
	}
	b.WriteString(Muted.Render(sanitize(pr.URL)) + "\n")
	if len(pr.Reviewers) > 0 {
		b.WriteString("\n" + Header.Render("Reviewers") + "\n")
		for _, r := range pr.Reviewers {
			req := ""
			if r.IsRequired {
				req = Muted.Render(" (required)")
			}
			fmt.Fprintf(&b, "  %s%s  %s\n", sanitize(r.Name), req, VoteLabel(r.Vote))
		}
	}
	desc := strings.TrimSpace(domain.ReplaceMentions(pr.Description, pr.Mentions))
	if desc == "" {
		desc = "_No description._"
	}
	if pr.Threads != nil {
		desc += "\n\n" + ThreadsMarkdown(pr.Threads, collapseResolved)
	}
	b.WriteString("\n" + RenderMarkdown(desc, width, styled))
	return b.String()
}

// threadStatusLabels are the web UI's names for thread statuses.
var threadStatusLabels = map[string]string{
	"active": "Active", "pending": "Pending", "fixed": "Resolved", "wontFix": "Won't fix",
	"closed": "Closed", "byDesign": "By design",
}

// ThreadsMarkdown renders the visible pull request comment threads as Markdown, each reply quoted
// under the comment it answers. collapseResolved shows resolved threads as their heading only.
func ThreadsMarkdown(threads []domain.CommentThread, collapseResolved bool) string {
	visible := domain.VisibleThreads(threads)
	var b strings.Builder
	fmt.Fprintf(&b, "## Comments (%d)\n\n", len(visible))
	if len(visible) == 0 {
		b.WriteString("_No comments._\n")
	}
	for i, t := range visible {
		if i > 0 {
			b.WriteString("---\n\n")
		}
		where := "General"
		if t.FilePath != "" {
			where = t.FilePath
			if t.Line > 0 {
				where += fmt.Sprintf(":%d", t.Line)
			}
			// A code span keeps Markdown from reading __init__ or *b* in a path as emphasis.
			where = codeSpan(where)
		}
		if t.Status != "" && t.Status != "unknown" {
			label := threadStatusLabels[t.Status]
			if label == "" {
				label = t.Status
			}
			where += " · " + label
		}
		b.WriteString("### " + where + "\n\n")
		if collapseResolved && t.Resolved {
			if n := len(t.Comments); n == 1 {
				b.WriteString("_1 comment hidden_\n\n")
			} else {
				fmt.Fprintf(&b, "_%d comments hidden_\n\n", n)
			}
			continue
		}
		writeComments(&b, t.Comments)
	}
	return b.String()
}

// codeSpan wraps s in a Markdown code span whose fence is one backtick longer than the longest
// backtick run inside s. CommonMark closes a span at the first run matching its fence, so a fixed
// single backtick broke on a path such as a`b.md; the spaces added around such content are
// stripped by the renderer.
func codeSpan(s string) string {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	if longest > 0 {
		return fence + " " + s + " " + fence
	}
	return fence + s + fence
}

// writeComments writes a thread's comments as a reply tree, each reply quoted one level deeper
// than the comment it answers. A reply whose parent is hidden (deleted or system) starts a branch.
func writeComments(b *strings.Builder, comments []domain.Comment) {
	shown := make(map[int]bool, len(comments))
	for _, c := range comments {
		if c.ID != 0 {
			shown[c.ID] = true
		}
	}
	children := map[int][]domain.Comment{}
	for _, c := range comments {
		p := c.ParentID
		if !shown[p] || p == c.ID {
			p = 0
		}
		children[p] = append(children[p], c)
	}
	var walk func(parent, depth int)
	walk = func(parent, depth int) {
		for _, c := range children[parent] {
			head := "**" + c.Author + "**"
			if at := FormatTime(c.Created); at != "" {
				head += " · " + at
			}
			text := strings.TrimSpace(domain.ReplaceMentions(c.Text, c.Mentions))
			b.WriteString(quote(head+"\n\n"+text, depth) + "\n\n")
			if c.ID != 0 {
				walk(c.ID, depth+1)
			}
		}
	}
	walk(0, 0)
}

// quote prefixes every line of s with depth Markdown blockquote markers.
func quote(s string, depth int) string {
	if depth == 0 {
		return s
	}
	prefix := strings.Repeat(">", depth) + " "
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(prefix+l, " ")
	}
	return strings.Join(lines, "\n")
}

// FormatTime renders a timestamp in local time, or "" for the zero time.
func FormatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("2006-01-02 15:04")
}

// FormatAge renders how long ago t was compactly: 5m, 3h, 2d; "" for the zero time.
func FormatAge(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	switch d := now.Sub(t); {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// Println writes s to w, downsampling colors to what w supports (none when piped).
func Println(w io.Writer, s string) { lipgloss.Fprintln(w, s) }

// StageSymbol renders a one-character symbol for a release stage state.
func StageSymbol(s domain.StageState) string {
	switch s {
	case domain.StageSucceeded:
		return OK.Render("✔")
	case domain.StagePartiallySucceeded:
		return Warn.Render("◐")
	case domain.StageDeploying:
		return lipgloss.NewStyle().Foreground(ColorInfo).Render("●")
	case domain.StageAwaitingApproval:
		return Warn.Bold(true).Render("⏸")
	case domain.StageQueued:
		return Muted.Render("◷")
	case domain.StageFailed:
		return Danger.Render("✘")
	case domain.StageCanceled:
		return Muted.Render("⊘")
	}
	return Muted.Render("○")
}

// StageLabel renders a stage state as a symbol and words, e.g. "⏸ awaiting approval".
func StageLabel(s domain.StageState) string {
	text := s.String()
	switch s {
	case domain.StageSucceeded:
		text = OK.Render(text)
	case domain.StageAwaitingApproval, domain.StagePartiallySucceeded:
		text = Warn.Render(text)
	case domain.StageFailed:
		text = Danger.Render(text)
	case domain.StageDeploying:
		text = lipgloss.NewStyle().Foreground(ColorInfo).Render(text)
	case domain.StageNotStarted, domain.StageQueued, domain.StageCanceled:
		text = Muted.Render(text)
	}
	return StageSymbol(s) + " " + text
}

// ReleaseStages renders a release's stages on one line: "Dev ✔  Test ●  Prod ○".
func ReleaseStages(r domain.Release) string {
	parts := make([]string, len(r.Stages))
	for i, s := range r.Stages {
		parts[i] = s.Name + " " + StageSymbol(s.State())
	}
	return strings.Join(parts, "  ")
}

// ReleaseArtifacts renders what a release deploys on one line: "_frontend-ci 20261016.3 (main)".
func ReleaseArtifacts(r domain.Release) string {
	parts := make([]string, len(r.Artifacts))
	for i, a := range r.Artifacts {
		parts[i] = a.Alias + " " + Bold.Render(OrDash(a.Version))
		if a.Branch != "" {
			parts[i] += Muted.Render(" (" + a.Branch + ")")
		}
	}
	return strings.Join(parts, Muted.Render("  ·  "))
}

// StageDeployments renders what is deployed where: "Dev ● Release-12  Prod ✔ Release-10".
func StageDeployments(ds []domain.StageDeployment) string {
	parts := make([]string, len(ds))
	for i, d := range ds {
		if d.Release == nil {
			parts[i] = d.Stage.Name + " " + StageSymbol(domain.StageNotStarted)
			continue
		}
		parts[i] = d.Stage.Name + " " + StageSymbol(d.State.State()) + " " + Muted.Render(d.Release.Name)
	}
	return strings.Join(parts, "  ")
}

// BuildSymbol renders a one-character symbol for a build or timeline state.
func BuildSymbol(s domain.BuildState) string {
	switch s {
	case domain.BuildSucceeded:
		return OK.Render("✔")
	case domain.BuildPartiallySucceeded:
		return Warn.Render("◐")
	case domain.BuildFailed:
		return Danger.Render("✘")
	case domain.BuildRunning:
		return lipgloss.NewStyle().Foreground(ColorInfo).Render("●")
	case domain.BuildCancelling, domain.BuildCanceled:
		return Muted.Render("⊘")
	case domain.BuildSkipped:
		return Muted.Render("–")
	}
	return Muted.Render("◷")
}

// BuildLabel renders a build state as a symbol and words.
func BuildLabel(s domain.BuildState) string {
	text := s.String()
	switch s {
	case domain.BuildSucceeded:
		text = OK.Render(text)
	case domain.BuildPartiallySucceeded:
		text = Warn.Render(text)
	case domain.BuildFailed:
		text = Danger.Render(text)
	case domain.BuildRunning:
		text = lipgloss.NewStyle().Foreground(ColorInfo).Render(text)
	default:
		text = Muted.Render(text)
	}
	return BuildSymbol(s) + " " + text
}

// FormatDuration renders a duration compactly: 45s, 3m12s, 1h04m.
func FormatDuration(d time.Duration) string {
	switch {
	case d <= 0:
		return ""
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

var logTimestamp = regexp.MustCompile(`^\x{FEFF}?\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z ?`)

// FormatLog prepares a build log for reading: timestamps are dropped and the agent's
// ##[error], ##[warning], ##[section] and ##[command] markers become colors. With styled false
// the markers become plain prefixes.
func FormatLog(text string, styled bool) string {
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n"), "\n")
	out := lines[:0]
	for _, l := range lines {
		l = logTimestamp.ReplaceAllString(l, "")
		marker, rest := "", l
		if strings.HasPrefix(l, "##[") {
			if i := strings.Index(l, "]"); i > 0 {
				marker, rest = l[3:i], l[i+1:]
			}
		}
		switch marker {
		case "endgroup":
			continue
		case "error":
			l = "error: " + rest
			if styled {
				l = Danger.Bold(true).Render("✘ " + rest)
			}
		case "warning":
			l = "warning: " + rest
			if styled {
				l = Warn.Render("! " + rest)
			}
		case "section", "group":
			l = rest
			if styled {
				l = Bold.Render(rest)
			}
		case "command":
			l = "$ " + rest
			if styled {
				l = Accent.Render("$ " + rest)
			}
		case "debug":
			l = rest
			if styled {
				l = Muted.Render(rest)
			}
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// HomeSection names a section of the home screen and says what it shows when empty.
type HomeSection struct{ Title, None string }

// The home screen's sections, shared by the interactive view and the static output.
var (
	HomeReviews      = HomeSection{"Waiting for your review", "nothing waiting"}
	HomeApprovals    = HomeSection{"Release approvals", "nothing waiting"}
	HomePullRequests = HomeSection{"Your pull requests", "none active"}
	HomeBuilds       = HomeSection{"Your builds", fmt.Sprintf("none in the last %d days", domain.HomeBuildDays)}
	HomeWorkItems    = HomeSection{"Your user stories", "none open"}
)

// PullRequestTitle is a pull request's title for a table row, with the style to show it in:
// marked when it is a draft, and in red when it has merge conflicts, which only its author can
// resolve.
func PullRequestTitle(p domain.PullRequest) (string, lipgloss.Style) {
	title, style := p.Title, lipgloss.NewStyle()
	if p.HasConflicts() {
		title, style = "[conflicts] "+title, Danger
	}
	if p.IsDraft {
		title = "[draft] " + title
	}
	return title, style
}

// ReviewVia renders whom a review was requested from: the user ("you") or one of their groups.
func ReviewVia(r domain.ReviewRequest) string {
	if r.Via == "" {
		return Bold.Render("you")
	}
	return GroupName(r.Via)
}

// GroupName drops the "[Project]\" scope the server puts before the names of groups and teams.
func GroupName(name string) string {
	if strings.HasPrefix(name, "[") {
		if i := strings.Index(name, "]\\"); i > 0 && i+2 < len(name) {
			return name[i+2:]
		}
	}
	return name
}

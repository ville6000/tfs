package output

import (
	"fmt"
	"io"
	"strconv"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/ville6000/tfs/internal/domain"
	"github.com/ville6000/tfs/internal/ui"
)

// Home prints the home screen's sections one after another. A section that could not be loaded
// shows its error.
func Home(w io.Writer, h domain.Home, now time.Time, width int) {
	first := true
	section := func(s ui.HomeSection, n int, errKey string, table func()) {
		if !first {
			lipgloss.Fprintln(w)
		}
		first = false
		if msg, failed := h.Errors[errKey]; failed {
			lipgloss.Fprintln(w, ui.Bold.Render(s.Title))
			lipgloss.Fprintln(w, "  "+ui.Danger.Render("error: "+msg))
			return
		}
		if n == 0 {
			lipgloss.Fprintln(w, ui.Bold.Render(s.Title)+": "+ui.Muted.Render(s.None))
			return
		}
		lipgloss.Fprintln(w, ui.Bold.Render(fmt.Sprintf("%s (%d)", s.Title, n)))
		table()
	}

	section(ui.HomeReviews, len(h.ReviewRequests), "pullRequests", func() {
		rows := make([][]Cell, len(h.ReviewRequests))
		for i, r := range h.ReviewRequests {
			rows[i] = []Cell{
				{Text: strconv.Itoa(r.ID), Style: ui.ID}, {Text: r.Repository, Style: ui.Accent}, {Text: r.CreatedBy, Style: ui.Muted},
				{Text: ui.ReviewVia(r)}, {Text: ui.FormatAge(r.Created, now), Style: ui.Muted}, {Text: r.Title},
			}
		}
		Table(w, []string{"ID", "REPO", "AUTHOR", "FOR", "AGE", "TITLE"}, rows, width)
	})
	for _, note := range h.Notes {
		lipgloss.Fprintln(w, ui.Warn.Render("note: "+note))
	}

	section(ui.HomePullRequests, len(h.PullRequests), "pullRequests", func() {
		rows := make([][]Cell, len(h.PullRequests))
		for i, p := range h.PullRequests {
			title, style := ui.PullRequestTitle(p)
			rows[i] = []Cell{
				{Text: strconv.Itoa(p.ID), Style: ui.ID}, {Text: p.Repository, Style: ui.Accent},
				{Text: p.Approval.String(), Style: ui.ApprovalStyle(p.Approval)}, {Text: p.TargetBranch, Style: ui.Muted},
				{Text: ui.FormatAge(p.Created, now), Style: ui.Muted}, {Text: title, Style: style},
			}
		}
		Table(w, []string{"ID", "REPO", "APPROVAL", "TARGET", "AGE", "TITLE"}, rows, width)
	})

	section(ui.HomeWorkItems, len(h.WorkItems), "workItems", func() {
		rows := make([][]Cell, len(h.WorkItems))
		for i, it := range h.WorkItems {
			rows[i] = []Cell{
				{Text: strconv.Itoa(it.ID), Style: ui.ID}, {Text: it.Type, Style: ui.TypeStyle(it.Type)},
				{Text: it.State, Style: ui.StateStyle(it.State)}, {Text: it.Title},
			}
		}
		Table(w, []string{"ID", "TYPE", "STATE", "TITLE"}, rows, width)
	})

	section(ui.HomeApprovals, len(h.Approvals), "approvals", func() { Approvals(w, h.Approvals, width) })

	section(ui.HomeBuilds, len(h.Builds), "builds", func() { Builds(w, h.Builds, now, width) })
}

// Activity prints what the user did in a section per kind: work items, pull requests, builds,
// each with its count or why it could not be loaded, then what may be missing.
func Activity(w io.Writer, a domain.Activity, width int) {
	for i, s := range ui.ActivitySections(a) {
		if i > 0 {
			lipgloss.Fprintln(w)
		}
		switch {
		case s.Err != "":
			lipgloss.Fprintln(w, ui.Bold.Render(s.Title))
			lipgloss.Fprintln(w, "  "+ui.Danger.Render("error: "+s.Err))
			continue
		case len(s.Entries) == 0:
			lipgloss.Fprintln(w, ui.Bold.Render(s.Title)+": "+ui.Muted.Render(s.None))
			continue
		}
		lipgloss.Fprintln(w, ui.Bold.Render(fmt.Sprintf("%s (%d)", s.Title, len(s.Entries))))
		rows := make([][]Cell, len(s.Entries))
		for i, e := range s.Entries {
			rows[i] = make([]Cell, len(e.Cells))
			for j, text := range e.Cells {
				rows[i][j] = Cell{Text: text, Style: e.Styles[j]}
			}
		}
		Table(w, s.Columns, rows, width)
	}
	for _, n := range a.Notes {
		lipgloss.Fprintln(w, ui.Warn.Render("note: "+n))
	}
}

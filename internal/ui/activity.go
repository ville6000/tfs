package ui

import (
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/ville6000/tfs/internal/domain"
)

// ActivityColumns are the column titles of ActivityEntries' cells.
var ActivityColumns = []string{"WHEN", "ID", "TYPE", "WHAT", "TITLE"}

// ActivityEntry is one line of the activity view: what it shows (a domain.WorkItem,
// domain.PullRequest or domain.Build) and its styled cells.
type ActivityEntry struct {
	Item   any
	Cells  []string
	Styles []lipgloss.Style
}

// ActivityEntries lays out an activity: the work items, then the pull requests, then the builds.
func ActivityEntries(a domain.Activity) []ActivityEntry {
	oneDay := a.Since.AddDate(0, 0, 1).Equal(a.Until)
	when := func(t time.Time) string {
		if oneDay && !t.IsZero() {
			return t.Local().Format("15:04")
		}
		return FormatTime(t)
	}
	var out []ActivityEntry
	for _, w := range a.WorkItems {
		out = append(out, ActivityEntry{Item: w.WorkItem,
			Cells:  []string{when(w.Last), strconv.Itoa(w.ID), w.Type, strings.Join(w.Changes, ", "), w.Title},
			Styles: []lipgloss.Style{Muted, ID, TypeStyle(w.Type), {}, {}}})
	}
	for _, p := range a.PullRequests {
		out = append(out, ActivityEntry{Item: p.PullRequest,
			Cells:  []string{when(p.Last), strconv.Itoa(p.ID), "Pull request", strings.Join(p.Changes, ", "), p.Repository + ": " + p.Title},
			Styles: []lipgloss.Style{Muted, ID, Accent, {}, {}}})
	}
	for _, b := range a.Builds {
		title := b.Pipeline
		if b.Branch != "" {
			title += " · " + b.Branch
		}
		out = append(out, ActivityEntry{Item: b,
			Cells:  []string{when(b.Queued), strconv.Itoa(b.ID), "Build", BuildLabel(b.State()), title},
			Styles: []lipgloss.Style{Muted, ID, Accent, {}, {}}})
	}
	return out
}

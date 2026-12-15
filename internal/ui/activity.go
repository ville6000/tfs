package ui

import (
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/ville6000/tfs/internal/domain"
)

// ActivityEntry is one line of the activity view: what it shows (a domain.WorkItem,
// domain.PullRequest or domain.Build), its id and its styled cells.
type ActivityEntry struct {
	Item   any
	ID     int
	Cells  []string
	Styles []lipgloss.Style
}

// ActivitySection is one kind of activity: its title, column titles, entries and, when it could
// not be loaded, why.
type ActivitySection struct {
	HomeSection
	Columns []string
	Entries []ActivityEntry
	Err     string
}

// ActivitySections lays out an activity in three sections, always in this order: the work items,
// the pull requests and the builds.
func ActivitySections(a domain.Activity) []ActivitySection {
	oneDay := a.Since.AddDate(0, 0, 1).Equal(a.Until)
	when := func(t time.Time) string {
		if oneDay && !t.IsZero() {
			return t.Local().Format("15:04")
		}
		return FormatTime(t)
	}
	items := ActivitySection{HomeSection: HomeSection{"Work items", "none"}, Err: a.Errors["workItems"],
		Columns: []string{"WHEN", "ID", "TYPE", "WHAT", "TITLE"}}
	for _, w := range a.WorkItems {
		items.Entries = append(items.Entries, ActivityEntry{Item: w.WorkItem, ID: w.ID,
			Cells:  []string{when(w.Last), strconv.Itoa(w.ID), w.Type, strings.Join(w.Changes, ", "), w.Title},
			Styles: []lipgloss.Style{Muted, ID, TypeStyle(w.Type), {}, {}}})
	}
	prs := ActivitySection{HomeSection: HomeSection{"Pull requests", "none"}, Err: a.Errors["pullRequests"],
		Columns: []string{"WHEN", "ID", "REPO", "WHAT", "TITLE"}}
	for _, p := range a.PullRequests {
		prs.Entries = append(prs.Entries, ActivityEntry{Item: p.PullRequest, ID: p.ID,
			Cells:  []string{when(p.Last), strconv.Itoa(p.ID), p.Repository, strings.Join(p.Changes, ", "), p.Title},
			Styles: []lipgloss.Style{Muted, ID, Accent, {}, {}}})
	}
	builds := ActivitySection{HomeSection: HomeSection{"Builds", "none"}, Err: a.Errors["builds"],
		Columns: []string{"WHEN", "ID", "RESULT", "PIPELINE", "BRANCH"}}
	for _, b := range a.Builds {
		builds.Entries = append(builds.Entries, ActivityEntry{Item: b, ID: b.ID,
			Cells:  []string{when(b.Queued), strconv.Itoa(b.ID), BuildLabel(b.State()), b.Pipeline, b.Branch},
			Styles: []lipgloss.Style{Muted, ID, {}, Accent, Muted}})
	}
	return []ActivitySection{items, prs, builds}
}

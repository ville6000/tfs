package domain

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Activity is what the user did from Since up to, not including, Until: the work items they
// changed, the pull requests they created or that were closed, and the builds they queued.
type Activity struct {
	Project      string                `json:"project"`
	Since        time.Time             `json:"since"`
	Until        time.Time             `json:"until"`
	WorkItems    []WorkItemActivity    `json:"workItems"`
	PullRequests []PullRequestActivity `json:"pullRequests"`
	Builds       []Build               `json:"builds"`
	// Notes say what may be missing, such as items past a limit.
	Notes []string `json:"notes,omitempty"`
	// Errors holds why a section could not be loaded, under its JSON name.
	Errors map[string]string `json:"errors,omitempty"`
}

// Failures lists the sections that could not be loaded, as "work items: <why>", in the order
// they are shown.
func (a Activity) Failures() []string {
	var out []string
	for _, s := range [][2]string{{"workItems", "work items"}, {"pullRequests", "pull requests"}, {"builds", "builds"}} {
		if msg, ok := a.Errors[s[0]]; ok {
			out = append(out, s[1]+": "+msg)
		}
	}
	return out
}

// WorkItemActivity is a work item and what the user did to it, oldest first, such as "created",
// "Active → Resolved" or "commented". Last is when they last changed it.
type WorkItemActivity struct {
	WorkItem
	Changes []string  `json:"changes"`
	Last    time.Time `json:"last"`
}

// PullRequestActivity is one of the user's pull requests and what happened to it: "created",
// "completed" or "abandoned". Last is when the latest of those happened.
type PullRequestActivity struct {
	PullRequest
	Changes []string  `json:"changes"`
	Last    time.Time `json:"last"`
}

// PullRequestActivities picks the pull requests created or closed from since up to until, the
// most recent first.
func PullRequestActivities(prs []PullRequest, since, until time.Time) []PullRequestActivity {
	in := func(t time.Time) bool { return !t.Before(since) && t.Before(until) }
	var out []PullRequestActivity
	for _, p := range prs {
		a := PullRequestActivity{PullRequest: p}
		if in(p.Created) {
			a.Changes, a.Last = append(a.Changes, "created"), p.Created
		}
		if p.IsClosed() && in(p.Closed) {
			a.Changes, a.Last = append(a.Changes, strings.ToLower(p.Status)), p.Closed
		}
		if len(a.Changes) > 0 {
			out = append(out, a)
		}
	}
	slices.SortStableFunc(out, func(a, b PullRequestActivity) int { return b.Last.Compare(a.Last) })
	return out
}

// ActivityRange returns the days from since through until as local midnight to the midnight
// after until. Each is "today", "yesterday" or a YYYY-MM-DD date.
func ActivityRange(since, until string, now time.Time) (from, to time.Time, err error) {
	if from, err = parseDay(since, now); err != nil {
		return
	}
	last, err := parseDay(until, now)
	if err != nil {
		return
	}
	if last.Before(from) {
		return time.Time{}, time.Time{}, errors.New("the range ends before it starts")
	}
	return from, last.AddDate(0, 0, 1), nil
}

func parseDay(s string, now time.Time) (time.Time, error) {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch s = strings.ToLower(strings.TrimSpace(s)); s {
	case "today":
		return today, nil
	case "yesterday":
		return today.AddDate(0, 0, -1), nil
	}
	d, err := time.ParseInLocation(time.DateOnly, s, now.Location())
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid day %q: use today, yesterday or YYYY-MM-DD", s)
	}
	return d, nil
}

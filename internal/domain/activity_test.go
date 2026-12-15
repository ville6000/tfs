package domain

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestActivityRange(t *testing.T) {
	loc := time.FixedZone("EET", 2*3600)
	now := time.Date(2026, 12, 15, 1, 30, 0, 0, loc)
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, loc) }
	cases := []struct {
		since, until string
		from, to     time.Time
		err          string
	}{
		{"today", "today", day(15), day(16), ""},
		{"Yesterday", "yesterday", day(14), day(15), ""},
		{"2026-12-07", "2026-12-11", day(7), day(12), ""},
		{"2026-12-10", "today", day(10), day(16), ""},
		{"2026-12-11", "2026-12-07", time.Time{}, time.Time{}, "ends before it starts"},
		{"monday", "today", time.Time{}, time.Time{}, `invalid day "monday"`},
	}
	for _, c := range cases {
		from, to, err := ActivityRange(c.since, c.until, now)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s..%s: error %v, want %q", c.since, c.until, err, c.err)
			}
			continue
		}
		if err != nil || !from.Equal(c.from) || !to.Equal(c.to) {
			t.Errorf("%s..%s: %v – %v, %v; want %v – %v", c.since, c.until, from, to, err, c.from, c.to)
		}
	}
}

func TestPullRequestActivities(t *testing.T) {
	since := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	until := since.AddDate(0, 0, 1)
	at := func(h int) time.Time { return since.Add(time.Duration(h) * time.Hour) }
	prs := []PullRequest{
		{ID: 1, Status: "active", Created: at(9)},
		{ID: 2, Status: "completed", Created: at(-48), Closed: at(15)},
		{ID: 3, Status: "abandoned", Created: at(10), Closed: at(11)},
		{ID: 4, Status: "completed", Created: at(-48), Closed: at(-24)}, // before the range
		{ID: 5, Status: "active", Created: at(24)},                      // after it
	}
	var got []string
	for _, a := range PullRequestActivities(prs, since, until) {
		got = append(got, strings.Join(append([]string{strconv.Itoa(a.ID)}, a.Changes...), " "))
	}
	if want := "2 completed|3 created abandoned|1 created"; strings.Join(got, "|") != want {
		t.Errorf("got %q, want %q", strings.Join(got, "|"), want)
	}
}

func TestActivityFailures(t *testing.T) {
	a := Activity{Errors: map[string]string{"builds": "no scope", "workItems": "boom"}}
	if got := strings.Join(a.Failures(), "|"); got != "work items: boom|builds: no scope" {
		t.Errorf("failures %q", got)
	}
}

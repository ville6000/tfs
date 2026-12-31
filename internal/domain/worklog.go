package domain

import (
	"cmp"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Worklog is time logged on a work item.
type Worklog struct {
	ID         string    `json:"id"`
	Start      time.Time `json:"start"`
	Seconds    int       `json:"seconds"`
	WorkItemID int       `json:"workItemId,omitempty"`
	TypeID     string    `json:"typeId,omitempty"`
	Type       string    `json:"type,omitempty"`
	Comment    string    `json:"comment,omitempty"`
}

// Describe returns the worklog in words, such as "1:30 of Development on #42 at 2026-12-02 09:30".
func (w Worklog) Describe() string {
	s := FormatWorklogLength(w.Seconds)
	if w.Type != "" {
		s += " of " + w.Type
	}
	if w.WorkItemID != 0 {
		s += fmt.Sprintf(" on #%d", w.WorkItemID)
	}
	return s + " at " + w.Start.Format("2006-01-02 15:04")
}

// WorklogEntry is a worklog with what is known about its work item: nothing when it has none, or
// one that cannot be read.
type WorklogEntry struct {
	Worklog
	Title   string
	Project string
	URL     string
}

// WorklogType is a kind of work time can be logged as, such as Development or Meeting.
type WorklogType struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

var clockLength = regexp.MustCompile(`^(\d{1,2}):([0-5]\d)$`)

// ParseWorklogLength parses a length of time such as 1:30, 45m, 1h30m or 1.5h. It must be whole
// minutes, more than zero and at most a day.
func ParseWorklogLength(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	var d time.Duration
	if m := clockLength.FindStringSubmatch(s); m != nil {
		hours, _ := strconv.Atoi(m[1])
		minutes, _ := strconv.Atoi(m[2])
		d = time.Duration(hours)*time.Hour + time.Duration(minutes)*time.Minute
	} else {
		var err error
		if d, err = time.ParseDuration(s); err != nil {
			return 0, fmt.Errorf("invalid length %q: use a length like 45m, 1h30m, 1.5h or 1:30", s)
		}
	}
	switch {
	case d <= 0:
		return 0, fmt.Errorf("invalid length %q: must be more than zero", s)
	case d > 24*time.Hour:
		return 0, fmt.Errorf("invalid length %q: must be at most 24h", s)
	case d%time.Minute != 0:
		return 0, fmt.Errorf("invalid length %q: must be whole minutes", s)
	}
	return d, nil
}

// FormatWorklogLength formats seconds as hours and minutes, such as 1:30.
func FormatWorklogLength(seconds int) string {
	return fmt.Sprintf("%d:%02d", seconds/3600, seconds/60%60)
}

// WorklogStart returns when work of the given length started. day is "today" (the default),
// "yesterday" or a YYYY-MM-DD date, and at is a time like 09:30. Without at, work logged for
// today ended just now, and work logged for another day started at noon.
func WorklogStart(day, at string, length time.Duration, now time.Time) (time.Time, error) {
	date, err := parseDay(cmp.Or(day, "today"), now)
	if err != nil {
		return time.Time{}, err
	}
	hour, minute := 12, 0
	if at != "" {
		t, err := time.Parse("15:04", strings.TrimSpace(at))
		if err != nil {
			return time.Time{}, fmt.Errorf("invalid time %q: use a time like 09:30", at)
		}
		hour, minute = t.Hour(), t.Minute()
	} else if today, _ := parseDay("today", now); date.Equal(today) {
		start := now.Add(-length)
		if start.Before(today) {
			return today, nil
		}
		hour, minute = start.Hour(), start.Minute()
	}
	return time.Date(date.Year(), date.Month(), date.Day(), hour, minute, 0, 0, now.Location()), nil
}

// Timeframe is a span of days, seen from today, such as "last week". Weeks start on Monday.
type Timeframe string

// Timeframes are all timeframes there are.
var Timeframes = []Timeframe{"today", "yesterday", "this week", "last week", "this month", "last month", "this year", "last year"}

// Range returns the timeframe's first midnight and the midnight after its last day. An unknown
// timeframe is today.
func (t Timeframe) Range(now time.Time) (from, to time.Time) {
	day := func(year int, month time.Month, day int) time.Time {
		return time.Date(year, month, day, 0, 0, 0, 0, now.Location()) // also for day 0, month 13 and so on
	}
	y, m, d := now.Date()
	monday := d - (int(now.Weekday())+6)%7
	switch t {
	case "yesterday":
		return day(y, m, d-1), day(y, m, d)
	case "this week":
		return day(y, m, monday), day(y, m, monday+7)
	case "last week":
		return day(y, m, monday-7), day(y, m, monday)
	case "this month":
		return day(y, m, 1), day(y, m+1, 1)
	case "last month":
		return day(y, m-1, 1), day(y, m, 1)
	case "this year":
		return day(y, 1, 1), day(y+1, 1, 1)
	case "last year":
		return day(y-1, 1, 1), day(y, 1, 1)
	}
	return day(y, m, d), day(y, m, d+1)
}

// DefaultWorklogType returns the first of the names that is a type, or none ("") when no name is.
func DefaultWorklogType(types []WorklogType, names ...string) WorklogType {
	for _, name := range names {
		if t, err := FindWorklogType(types, name); err == nil && strings.TrimSpace(name) != "" {
			return t
		}
	}
	return WorklogType{}
}

// FindWorklogType finds a type by its name, slug ("code-review") or id, ignoring case.
func FindWorklogType(types []WorklogType, name string) (WorklogType, error) {
	names := make([]string, len(types))
	for i, t := range types {
		if strings.EqualFold(t.ID, strings.TrimSpace(name)) || Slugify(t.Name) == Slugify(name) {
			return t, nil
		}
		names[i] = t.Name
	}
	problem := fmt.Sprintf("no worklog type %q", name)
	if strings.TrimSpace(name) == "" {
		problem = "a worklog type is required"
	}
	return WorklogType{}, fmt.Errorf("%s (types: %s)", problem, strings.Join(names, ", "))
}

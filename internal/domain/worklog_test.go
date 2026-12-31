package domain

import (
	"strings"
	"testing"
	"time"
)

func TestParseWorklogLength(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"45m": 45 * time.Minute, "1h30m": 90 * time.Minute, "1.5h": 90 * time.Minute, "1:30": 90 * time.Minute,
		"0:05": 5 * time.Minute, "24h": 24 * time.Hour, "24:00": 24 * time.Hour,
	} {
		if got, err := ParseWorklogLength(in); err != nil || got != want {
			t.Errorf("ParseWorklogLength(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for in, want := range map[string]string{
		"1234": "use a length like", "": "use a length like", "1:60": "use a length like", "an hour": "use a length like",
		"0:00": "more than zero", "0m": "more than zero", "-1h": "more than zero",
		"25h": "at most 24h", "24:01": "at most 24h", "90s": "whole minutes",
	} {
		if got, err := ParseWorklogLength(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ParseWorklogLength(%q) = %v, %v; want an error with %q", in, got, err, want)
		}
	}
}

func TestFormatWorklogLength(t *testing.T) {
	for in, want := range map[int]string{0: "0:00", 300: "0:05", 5400: "1:30", 36000: "10:00", 90: "0:01"} {
		if got := FormatWorklogLength(in); got != want {
			t.Errorf("FormatWorklogLength(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestWorklogStart(t *testing.T) {
	zone := time.FixedZone("EET", 2*3600)
	afternoon := time.Date(2026, 12, 31, 15, 20, 45, 0, zone)
	afterMidnight := time.Date(2026, 12, 31, 0, 10, 0, 0, zone)
	for _, tc := range []struct {
		name, day, at string
		now           time.Time
		want          string
	}{
		{"today ends now", "", "", afternoon, "2026-12-31T13:50:00+02:00"},
		{"today does not start yesterday", "today", "", afterMidnight, "2026-12-31T00:00:00+02:00"},
		{"today at a time", "", "9:05", afternoon, "2026-12-31T09:05:00+02:00"},
		{"another day starts at noon", "yesterday", "", afternoon, "2026-12-30T12:00:00+02:00"},
		{"another day at a time", "2026-12-02", "09:31", afternoon, "2026-12-02T09:31:00+02:00"},
	} {
		got, err := WorklogStart(tc.day, tc.at, 90*time.Minute, tc.now)
		if err != nil || got.Format(time.RFC3339) != tc.want {
			t.Errorf("%s: %v, %v; want %s", tc.name, got, err, tc.want)
		}
	}
	for _, tc := range [][2]string{{"tomorrowish", ""}, {"", "25:00"}, {"", "noon"}, {"2026-13-01", ""}} {
		if got, err := WorklogStart(tc[0], tc[1], time.Hour, afternoon); err == nil {
			t.Errorf("WorklogStart(%q, %q) = %v, want an error", tc[0], tc[1], got)
		}
	}
}

func TestTimeframes(t *testing.T) {
	helsinki, err := time.LoadLocation("Europe/Helsinki")
	if err != nil {
		t.Skip(err)
	}
	at := func(day string) time.Time {
		d, err := time.ParseInLocation("2006-01-02 15:04", day+" 15:20", helsinki)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	for _, tc := range []struct {
		now  string
		want map[Timeframe]string // first day and the day after the last
	}{
		{"2026-12-31", map[Timeframe]string{ // a Thursday
			"today": "2026-12-31 2027-01-01", "yesterday": "2026-12-30 2026-12-31",
			"this week": "2026-12-28 2027-01-04", "last week": "2026-12-21 2026-12-28",
			"this month": "2026-12-01 2027-01-01", "last month": "2026-11-01 2026-12-01",
			"this year": "2026-01-01 2027-01-01", "last year": "2025-01-01 2026-01-01"}},
		{"2027-01-01", map[Timeframe]string{
			"yesterday": "2026-12-31 2027-01-01", "this week": "2026-12-28 2027-01-04", "last week": "2026-12-21 2026-12-28",
			"last month": "2026-12-01 2027-01-01", "last year": "2026-01-01 2027-01-01"}},
		{"2026-12-28", map[Timeframe]string{"this week": "2026-12-28 2027-01-04", "last week": "2026-12-21 2026-12-28"}}, // a Monday
		{"2026-12-27", map[Timeframe]string{"this week": "2026-12-21 2026-12-28", "last week": "2026-12-14 2026-12-21"}}, // a Sunday
		{"2028-03-01", map[Timeframe]string{"yesterday": "2028-02-29 2028-03-01", "last month": "2028-02-01 2028-03-01"}},
		{"2026-03-31", map[Timeframe]string{"last month": "2026-02-01 2026-03-01"}}, // February has no 31st
		// The clocks change on these days, which then have 23 and 25 hours.
		{"2026-03-29", map[Timeframe]string{"today": "2026-03-29 2026-03-30", "this week": "2026-03-23 2026-03-30"}},
		{"2026-10-25", map[Timeframe]string{"today": "2026-10-25 2026-10-26", "this month": "2026-10-01 2026-11-01"}},
	} {
		for frame, want := range tc.want {
			from, to := frame.Range(at(tc.now))
			if got := from.Format(time.DateOnly) + " " + to.Format(time.DateOnly); got != want || from.Format("15:04")+to.Format("15:04") != "00:0000:00" {
				t.Errorf("%s: %s = %v to %v, want %s", tc.now, frame, from, to, want)
			}
		}
	}
	// Each name in the list is known: the unknown ones are today.
	for _, frame := range Timeframes[1:] {
		from, to := frame.Range(at("2026-12-31"))
		if f, t2 := Timeframe("today").Range(at("2026-12-31")); from.Equal(f) && to.Equal(t2) {
			t.Errorf("%s is the same as today", frame)
		}
	}
}

func TestDefaultWorklogType(t *testing.T) {
	types := []WorklogType{{ID: "AB-1", Name: "Development"}, {ID: "AB-2", Name: "Code Review"}}
	for want, names := range map[string][]string{"AB-2": {"code review", "Development"}, "AB-1": {"Gone", "Development"}, "": {"", "Gone"}} {
		if got := DefaultWorklogType(types, names...); got.ID != want {
			t.Errorf("DefaultWorklogType(%q) = %+v, want %q", names, got, want)
		}
	}
}

func TestFindWorklogType(t *testing.T) {
	types := []WorklogType{{ID: "AB-1", Name: "Development"}, {ID: "AB-2", Name: "Code Review"}}
	for in, want := range map[string]string{
		"development": "AB-1", "Code Review": "AB-2", "code-review": "AB-2", " code review ": "AB-2", "ab-1": "AB-1",
	} {
		if got, err := FindWorklogType(types, in); err != nil || got.ID != want {
			t.Errorf("FindWorklogType(%q) = %+v, %v; want %s", in, got, err, want)
		}
	}
	for _, in := range []string{"Meetings", ""} {
		if _, err := FindWorklogType(types, in); err == nil || !strings.Contains(err.Error(), "Development, Code Review") {
			t.Errorf("FindWorklogType(%q): %v, want the types listed", in, err)
		}
	}
}

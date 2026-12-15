package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/ville6000/tfs/internal/domain"
)

func TestActivityView(t *testing.T) {
	since := time.Date(2026, 12, 14, 0, 0, 0, 0, time.Local)
	a := domain.Activity{Since: since, Until: since.AddDate(0, 0, 1),
		WorkItems: []domain.WorkItemActivity{{WorkItem: domain.WorkItem{ID: 7, Type: "Task", Title: "Reset endpoint"},
			Changes: []string{"Active → Resolved", "commented"}, Last: since.Add(9 * time.Hour)}},
		PullRequests: []domain.PullRequestActivity{{PullRequest: domain.PullRequest{ID: 40, Repository: "web", Title: "Login fix"},
			Changes: []string{"created"}, Last: since.Add(10 * time.Hour)}},
		Builds: []domain.Build{{ID: 9, Pipeline: "web-ci", Branch: "main", Status: "completed", Result: "failed", Queued: since.Add(11 * time.Hour)}},
		Notes:  []string{"only your newest 200 builds were read"},
	}
	v := NewActivity("Activity", &Actions{}, &Builds{}, func(context.Context) domain.Activity { return a })
	v.SetSize(140, 20)
	_, cmd := v.Update(activityLoadedMsg{screen: v.id, act: a})
	if st, ok := run(cmd).(StatusMsg); !ok || st.Err || st.Text != a.Notes[0] {
		t.Errorf("status %#v", run(cmd))
	}
	view := ansi.Strip(v.View())
	at := -1
	for _, want := range []string{"Work items  1", "09:00  7  Task  Active → Resolved, commented  Reset endpoint",
		"Pull requests  1", "10:00  40  web  created  Login fix", "Builds  1", "11:00  9  ✘ failed  web-ci  main"} {
		i := strings.Index(view, want)
		if i < 0 || i < at {
			t.Fatalf("%q missing or out of order in\n%s", want, view)
		}
		at = i
	}
	// enter opens what the row shows.
	for i, screen := range []string{"*tui.WorkItemDetail", "*tui.PullRequestDetail", "*tui.BuildView"} {
		if i > 0 {
			v.Update(press("down"))
		}
		_, cmd := v.Update(press("enter"))
		if push, ok := run(cmd).(PushMsg); !ok || fmt.Sprintf("%T", push.Screen) != screen {
			t.Errorf("row %d: enter gave %#v, want %s", i, run(cmd), screen)
		}
	}
	// A section that failed shows why; the others still show.
	a.Builds, a.Errors = nil, map[string]string{"builds": "no scope"}
	v.Update(activityLoadedMsg{screen: v.id, act: a})
	if view := ansi.Strip(v.View()); !strings.Contains(view, "Builds\n  no scope") || !strings.Contains(view, "Login fix") {
		t.Errorf("failed builds:\n%s", view)
	}
}

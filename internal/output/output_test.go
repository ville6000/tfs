package output

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/ville6000/tfs/internal/domain"
)

func TestWorkItemsTablePlain(t *testing.T) {
	var buf bytes.Buffer
	WorkItems(&buf, []domain.WorkItem{{ID: 1, Type: "Bug", State: "New", Title: "A very long title indeed"}, {ID: 1234, Type: "User Story", State: "Active", AssignedTo: "Al", Title: "B"}}, 50)
	got := buf.String()
	want := "ID    TYPE        STATE   ASSIGNED  TITLE\n" +
		"1     Bug         New     —         A very long t…\n" +
		"1234  User Story  Active  Al        B\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestTreePlain(t *testing.T) {
	tree := domain.BuildForest([]domain.WorkItem{
		{ID: 1, Type: "Epic", State: "New", Title: "E"},
		{ID: 2, Type: "Feature", State: "New", Title: "F", ParentID: 1},
		{ID: 3, Type: "Task", State: "New", Title: "T", ParentID: 2},
		{ID: 4, Type: "Task", State: "New", Title: "T2", ParentID: 1},
		{ID: 5, Type: "Bug", State: "New", Title: "B"},
	}, domain.NewFilter(nil, nil, nil, nil))
	var buf bytes.Buffer
	Tree(&buf, tree)
	want := strings.Join([]string{
		"#1 Epic [New] E",
		"├── #2 Feature [New] F",
		"│   └── #3 Task [New] T",
		"└── #4 Task [New] T2",
		"No parent",
		"└── #5 Bug [New] B",
		"",
	}, "\n")
	if buf.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", buf.String(), want)
	}
}

func TestTreeAssignee(t *testing.T) {
	tree := domain.BuildForest([]domain.WorkItem{
		{ID: 1, Type: "Epic", State: "New", Title: "E", AssignedTo: "Alice Smith"},
		{ID: 2, Type: "Task", State: "New", Title: "T", ParentID: 1},
	}, domain.NewFilter(nil, nil, nil, nil))
	var buf bytes.Buffer
	Tree(&buf, tree)
	want := "#1 Epic [New] E · Alice Smith\n└── #2 Task [New] T\n"
	if buf.String() != want {
		t.Errorf("got:\n%q\nwant:\n%q", buf.String(), want)
	}
}

func TestTreeProgress(t *testing.T) {
	tree := domain.BuildForest([]domain.WorkItem{
		{ID: 1, Type: "Epic", State: "Active", Title: "Login", AssignedTo: "Alice"},
		{ID: 2, Type: "Feature", State: "Active", Title: "Sign in with SSO", ParentID: 1},
		{ID: 3, Type: "Feature", State: "New", Title: "Reset", ParentID: 1},
		{ID: 4, Type: "Feature", State: "New", Title: "Orphan"},
	}, domain.NewFilter(nil, nil, nil, nil))
	tree.SetProgress(map[int]domain.Progress{
		1: {Done: 2, Total: 5, Unit: "features"},
		2: {Done: 7, Total: 7, Unit: "stories"},
		3: {Unit: "stories"},
		4: {Done: 1, Total: 20, Unit: "stories"},
	})
	var buf bytes.Buffer
	Tree(&buf, tree)
	want := strings.Join([]string{
		"#1 Epic [Active] Login                    ████░░░░░░ 2/5 features · Alice",
		"├── #2 Feature [Active] Sign in with SSO  ██████████ 7/7 stories",
		"└── #3 Feature [New] Reset                no stories",
		"No parent",
		"└── #4 Feature [New] Orphan               █░░░░░░░░░ 1/20 stories",
		"",
	}, "\n")
	if buf.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", buf.String(), want)
	}

	// Almost done still shows a gap.
	n := &domain.TreeNode{Item: domain.WorkItem{ID: 5}, Matches: true, Progress: &domain.Progress{Done: 19, Total: 20, Unit: "stories"}}
	if got := ansi.Strip(TreeProgress(n)); got != "█████████░ 19/20 stories" {
		t.Errorf("19/20: %q", got)
	}
	if TreeProgress(&domain.TreeNode{}) != "" {
		t.Error("no progress renders nothing")
	}
}

func TestReleaseChangesPlain(t *testing.T) {
	var buf bytes.Buffer
	ReleaseChanges(&buf, domain.ReleaseChanges{Stage: "Prod", SinceID: 9, Since: "Release-9", Notes: []string{"_scripts: Git artifacts are not compared"},
		WorkItems: []domain.WorkItem{{ID: 501, Type: "Bug", State: "Resolved", Title: "Fix login"}}}, 80)
	want := "\nWork items new to Prod since Release-9: 1\n" +
		"_scripts: Git artifacts are not compared\n" +
		"ID   TYPE  STATE     ASSIGNED  TITLE\n" +
		"501  Bug   Resolved  —         Fix login\n"
	if got := buf.String(); got != want {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}

	buf.Reset()
	ReleaseChanges(&buf, domain.ReleaseChanges{Stage: "Prod"}, 80)
	if got := buf.String(); !strings.Contains(got, "no earlier deployment to Prod found): 0") || !strings.Contains(got, "No new work items.") {
		t.Errorf("empty: %q", got)
	}
}

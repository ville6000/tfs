package domain

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

func TestResolveSlug(t *testing.T) {
	cases := map[string]string{
		"user-story":  "User Story",
		"in_progress": "In Progress",
		"bug":         "Bug",
		"User Story":  "User Story",
		"Bug":         "Bug",
		"  task  ":    "Task",
		"":            "",
		"to-do":       "To Do",
	}
	for in, want := range cases {
		if got := ResolveSlug(in); got != want {
			t.Errorf("ResolveSlug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestResolveSlugsDedupes(t *testing.T) {
	got := ResolveSlugs([]string{"bug", "Bug", " ", "task"})
	if strings.Join(got, ",") != "Bug,Task" {
		t.Fatalf("got %v", got)
	}
}

func TestScopeFromFlags(t *testing.T) {
	if _, err := ScopeFromFlags(true, true, false, nil, nil); err == nil {
		t.Error("expected conflict error")
	}
	if _, err := ScopeFromFlags(false, true, false, []string{"New"}, nil); err == nil {
		t.Error("expected combination error")
	}
	if s, _ := ScopeFromFlags(false, false, true, nil, nil); s != ScopeResolved {
		t.Errorf("got %v", s)
	}
}

func TestResolveStateFilters(t *testing.T) {
	inc, exc := ResolveStateFilters(ScopeDefault, nil, nil, true)
	if len(inc) != 0 || strings.Join(exc, ",") != "Closed,Removed" {
		t.Errorf("default: %v %v", inc, exc)
	}
	inc, exc = ResolveStateFilters(ScopeDefault, []string{"active"}, nil, true)
	if strings.Join(inc, ",") != "Active" || len(exc) != 0 {
		t.Errorf("explicit: %v %v", inc, exc)
	}
	inc, exc = ResolveStateFilters(ScopeDefault, nil, nil, false)
	if len(inc) != 0 || len(exc) != 0 {
		t.Errorf("no default: %v %v", inc, exc)
	}
	inc, exc = ResolveStateFilters(ScopeOpen, nil, nil, true)
	if len(inc) != 0 || len(exc) != len(NotOpenStates) {
		t.Errorf("open: %v %v", inc, exc)
	}
	inc, _ = ResolveStateFilters(ScopeResolved, nil, nil, true)
	if len(inc) != len(ResolvedStates) {
		t.Errorf("resolved: %v", inc)
	}
}

func TestFilter(t *testing.T) {
	f := NewFilter([]string{"user-story"}, nil, nil, []string{"closed"})
	if !f.Matches(WorkItem{Type: "User Story", State: "Active"}) {
		t.Error("should match")
	}
	if f.Matches(WorkItem{Type: "User Story", State: "Closed"}) {
		t.Error("closed should be excluded")
	}
	if f.Matches(WorkItem{Type: "Bug", State: "Active"}) {
		t.Error("bug not in allow-list")
	}
}

func TestBuildForest(t *testing.T) {
	items := []WorkItem{
		{ID: 1, Type: "Epic", State: "Active"},
		{ID: 2, Type: "Feature", State: "Closed", ParentID: 1},
		{ID: 3, Type: "Task", State: "Active", ParentID: 2},
		{ID: 4, Type: "Task", State: "Closed", ParentID: 1},
		{ID: 5, Type: "Bug", State: "Active"},
		{ID: 6, Type: "Task", State: "Active", ParentID: 999}, // parent not fetched
	}
	tree := BuildForest(items, NewFilter(nil, nil, nil, []string{"Closed"}))
	if len(tree.Roots) != 1 || tree.Roots[0].Item.ID != 1 {
		t.Fatalf("roots: %+v", tree.Roots)
	}
	epic := tree.Roots[0]
	if len(epic.Children) != 1 || epic.Children[0].Item.ID != 2 {
		t.Fatalf("closed task 4 should be pruned, feature 2 kept: %+v", epic.Children)
	}
	if epic.Children[0].Matches {
		t.Error("feature 2 is an unmatched ancestor")
	}
	if len(tree.Orphans) != 2 || tree.Orphans[0].Item.ID != 5 || tree.Orphans[1].Item.ID != 6 {
		t.Fatalf("orphans: %+v", tree.Orphans)
	}
}

func TestBuildForestCycle(t *testing.T) {
	items := []WorkItem{{ID: 1, Type: "Epic", ParentID: 2}, {ID: 2, Type: "Epic", ParentID: 1}}
	tree := BuildForest(items, NewFilter(nil, nil, nil, nil))
	if !tree.IsEmpty() {
		t.Errorf("cycle without a top-level item yields nothing: %+v", tree)
	}
}

func TestBuildFocus(t *testing.T) {
	chain := []WorkItem{{ID: 2, Type: "Feature", State: "Closed", ParentID: 1}, {ID: 1, Type: "Epic"}}
	desc := []WorkItem{
		{ID: 4, Type: "Task", State: "Closed", ParentID: 3},
		{ID: 3, Type: "User Story", State: "Active", ParentID: 2},
		{ID: 5, Type: "User Story", State: "Closed", ParentID: 2},
	}
	tree := BuildFocus(chain, desc, NewFilter(nil, nil, nil, []string{"Closed"}))
	epic := tree.Roots[0]
	if epic.Item.ID != 1 || tree.Focus != 2 {
		t.Fatalf("root %+v focus %d", epic.Item, tree.Focus)
	}
	feature := epic.Children[0]
	if feature.Matches || len(feature.Children) != 1 || feature.Children[0].Item.ID != 3 || len(feature.Children[0].Children) != 0 {
		t.Fatalf("closed items below the focus should be pruned: %+v", feature)
	}
	if !tree.Below(2, 3) || tree.Below(2, 2) || tree.Below(2, 1) || tree.Below(3, 2) {
		t.Error("Below")
	}

	// The focus item stays even when it and everything below it are filtered out.
	tree = BuildFocus(chain, []WorkItem{desc[0]}, NewFilter(nil, nil, nil, []string{"Closed"}))
	if f := tree.Roots[0].Children[0]; f.Item.ID != 2 || len(f.Children) != 0 {
		t.Fatalf("focus: %+v", f)
	}
}

func TestTitleSlugAndBranch(t *testing.T) {
	cases := map[string]string{
		"[UI][Web] Fix login: button!": "fix-login-button",
		":  Hello   World ":            "hello-world",
		"Ääkköset ok":                  "ääkköset-ok",
		"[only tag]":                   "",
	}
	for in, want := range cases {
		if got := TitleSlug(in); got != want {
			t.Errorf("TitleSlug(%q) = %q, want %q", in, got, want)
		}
	}
	w := WorkItem{ID: 42, Type: "User Story", Title: "Add thing"}
	if got := BranchName("", w); got != "feature/42-add-thing" {
		t.Errorf("default: %s", got)
	}
	if got := BranchName("{type}/{id}", w); got != "user-story/42" {
		t.Errorf("custom: %s", got)
	}
}

func TestHasConflicts(t *testing.T) {
	for status, want := range map[string]bool{"active": true, "": true, "completed": false, "Abandoned": false} {
		if got := (PullRequest{Status: status, MergeStatus: "conflicts"}).HasConflicts(); got != want {
			t.Errorf("%q: %v", status, got)
		}
	}
	if (PullRequest{Status: "active", MergeStatus: "succeeded"}).HasConflicts() {
		t.Error("succeeded merge has no conflicts")
	}
}

func TestComputeApproval(t *testing.T) {
	cases := []struct {
		name string
		in   []Reviewer
		want Approval
	}{
		{"none", nil, ApprovalPending},
		{"reject wins", []Reviewer{{Vote: 10}, {Vote: -10}}, ApprovalRejected},
		{"waiting", []Reviewer{{Vote: 10}, {Vote: -5}}, ApprovalWaitingForAuthor},
		{"required all approve", []Reviewer{{Vote: 10, IsRequired: true}, {Vote: 0}}, ApprovalApproved},
		{"required one missing", []Reviewer{{Vote: 10, IsRequired: true}, {Vote: 0, IsRequired: true}}, ApprovalPending},
		{"required suggestions", []Reviewer{{Vote: 5, IsRequired: true}, {Vote: 10, IsRequired: true}}, ApprovalApprovedWithSuggestions},
		{"optional max", []Reviewer{{Vote: 0}, {Vote: 5}}, ApprovalApprovedWithSuggestions},
	}
	for _, c := range cases {
		if got := ComputeApproval(c.in); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

func TestRepositoryRefIs(t *testing.T) {
	for _, c := range []struct {
		remote, project, repo string
		want                  bool
	}{
		{"https://h/Col/Proj/_git/web", "Proj", "web", true},
		{"https://h/Col/proj/_git/Web", "Proj", "web", true},
		{"https://h/Col/My%20Proj/_git/My%20Repo", "My Proj", "My Repo", true},
		{"https://h/Col/Proj/_git/web", "Proj", "api", false},
		{"https://h/Col/Proj/_git/web", "Other", "web", false},
		// The project is left out of the URL of a repository named like it.
		{"https://h/Col/_git/Portal", "Portal", "Portal", true},
		{"https://h/Col/_git/Portal", "Portal", "api", false},
	} {
		ref, err := ParseRemote(c.remote)
		if err != nil {
			t.Fatal(err)
		}
		if got := ref.Is(c.project, c.repo); got != c.want {
			t.Errorf("%s is %s/%s: %v, want %v", c.remote, c.project, c.repo, got, c.want)
		}
	}
}

func TestParseRemote(t *testing.T) {
	cases := map[string]RepositoryRef{
		"https://ado.example.com/DefaultCollection/My%20Proj/_git/Repo":     {"My Proj", "Repo"},
		"https://ado.example.com/tfs/Col/Proj/_git/Repo.git":                {"Proj", "Repo"},
		"ssh://ado.example.com:22/DefaultCollection/Proj/_git/Repo":         {"Proj", "Repo"},
		"git@ado.example.com:DefaultCollection/Proj/_git/Repo":              {"Proj", "Repo"},
		"https://user@ado.example.com/DefaultCollection/Proj/_git/Repo?x=1": {"Proj", "Repo"},
	}
	for in, want := range cases {
		got, err := ParseRemote(in)
		if err != nil || got != want {
			t.Errorf("ParseRemote(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "https://github.com/a/b.git", "https://h/_git/Repo"} {
		if _, err := ParseRemote(bad); err == nil {
			t.Errorf("ParseRemote(%q) should fail", bad)
		}
	}
}

func TestPullRequestCreateURL(t *testing.T) {
	got := PullRequestCreateURL("https://h/Col/", RepositoryRef{"My Proj", "Repo"}, "feature/a b", "main", "abc")
	want := "https://h/Col/My%20Proj/_git/Repo/pullrequestcreate?sourceRef=feature/a%20b&targetRef=main&sourceRepositoryId=abc&targetRepositoryId=abc"
	if got != want {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
}

func TestDraftValidate(t *testing.T) {
	d := WorkItemDraft{Project: "P", Type: "User Story", Title: "x"}
	if err := d.Validate(nil); err != nil {
		t.Errorf("no rule configured: %v", err)
	}
	if err := d.Validate([]string{"user-story"}); err == nil {
		t.Error("rule configured: expected error")
	}
	d.ParentID = 1
	if err := d.Validate([]string{"user-story"}); err != nil {
		t.Errorf("with parent: %v", err)
	}
}

func TestPullRequestQueryValidate(t *testing.T) {
	q := PullRequestQuery{Project: "P", Status: "active", Top: 10}
	if err := q.Validate(); err != nil || q.Status != "Active" {
		t.Errorf("got %v %q", err, q.Status)
	}
	q.Status = "bogus"
	if err := q.Validate(); err == nil {
		t.Error("expected status error")
	}
}

func scrumCategories() []TypeCategory {
	return []TypeCategory{
		{RefName: CategoryEpic, Default: "Epic", Types: []string{"Epic"}},
		{RefName: CategoryFeature, Default: "Feature", Types: []string{"Feature"}},
		{RefName: CategoryRequirement, Default: "Product Backlog Item", Types: []string{"Product Backlog Item"}},
		{RefName: CategoryBug, Default: "Bug", Types: []string{"Bug"}},
		{RefName: CategoryTask, Default: "Task", Types: []string{"Task"}},
		{RefName: "Microsoft.TestCaseCategory", Default: "Test Case", Types: []string{"Test Case"}},
		{RefName: categoryHidden, Default: "Code Review Request", Types: []string{"Code Review Request", "Shared Steps"}},
		{RefName: "Custom.1234", Default: "Initiative", Types: []string{"Initiative"}},
	}
}

func TestRequirementTypes(t *testing.T) {
	if got := strings.Join(RequirementTypes(scrumCategories()), ","); got != "Product Backlog Item" {
		t.Errorf("scrum: %s", got)
	}
	if got := strings.Join(RequirementTypes(nil), ","); got != "User Story,Product Backlog Item,Requirement" {
		t.Errorf("fallback: %s", got)
	}
}

func TestChildTypeOptions(t *testing.T) {
	cats := scrumCategories()
	cases := map[string]string{
		"Initiative":           "Epic",
		"Epic":                 "Feature",
		"Feature":              "Product Backlog Item",
		"product backlog item": "Task",
		"Bug":                  "Task",
		"Task":                 "Task",
		"Unknown":              "Task",
	}
	for parent, want := range cases {
		got := ChildTypeOptions(cats, parent)
		if got[0] != want {
			t.Errorf("parent %s: default %q, want %q (%v)", parent, got[0], want, got)
		}
	}
	got := strings.Join(ChildTypeOptions(cats, "Epic"), ",")
	if got != "Feature,Initiative,Epic,Product Backlog Item,Bug,Task" {
		t.Errorf("options: %s", got)
	}
	if got := ChildTypeOptions(nil, "Feature"); got[0] != "User Story" || len(got) != len(FallbackTypes) {
		t.Errorf("fallback: %v", got)
	}
}

func ids(nodes []*TreeNode) string {
	var s []string
	for _, n := range nodes {
		s = append(s, strconv.Itoa(n.Item.ID))
	}
	return strings.Join(s, ",")
}

func TestForestUsesBacklogOrder(t *testing.T) {
	tree := BuildForest([]WorkItem{
		{ID: 1, Type: "Epic", Order: 30},
		{ID: 2, Type: "Epic", Order: 10},
		{ID: 3, Type: "Epic"}, // unranked: last
		{ID: 4, Type: "Epic", Order: 20},
	}, NewFilter(nil, nil, nil, nil))
	if got := ids(tree.Roots); got != "2,4,1,3" {
		t.Errorf("roots = %s", got)
	}
}

func TestMoveSibling(t *testing.T) {
	mk := func(id, parent int, typ string) *TreeNode {
		return &TreeNode{Item: WorkItem{ID: id, ParentID: parent, Type: typ}}
	}
	nodes := []*TreeNode{mk(1, 9, "Task"), mk(2, 9, "Task"), mk(3, 9, "Task")}

	op, err := MoveSibling(nodes, 3, -1, false)
	if err != nil || ids(nodes) != "1,3,2" {
		t.Fatalf("move up: %s %v", ids(nodes), err)
	}
	if op.ParentID != 9 || op.PreviousID != 1 || op.NextID != 2 || op.IDs[0] != 3 {
		t.Errorf("op = %+v", op)
	}
	op, _ = MoveSibling(nodes, 3, -1, false)
	if ids(nodes) != "3,1,2" || op.PreviousID != 0 || op.NextID != 1 {
		t.Errorf("to top: %s %+v", ids(nodes), op)
	}
	if _, err := MoveSibling(nodes, 3, -1, false); err == nil {
		t.Error("moving the first item up should fail")
	}
	op, _ = MoveSibling(nodes, 1, 1, false)
	if ids(nodes) != "3,2,1" || op.PreviousID != 2 || op.NextID != 0 {
		t.Errorf("to bottom: %s %+v", ids(nodes), op)
	}

	// The "No parent" group only reorders among the same type, skipping others in between.
	mixed := []*TreeNode{mk(1, 0, "Bug"), mk(2, 0, "Feature"), mk(3, 0, "Bug")}
	op, err = MoveSibling(mixed, 3, -1, true)
	if err != nil || ids(mixed) != "3,1,2" || op.PreviousID != 0 || op.NextID != 1 {
		t.Errorf("mixed: %s %+v %v", ids(mixed), op, err)
	}
	if _, err := MoveSibling(mixed, 2, 1, true); err == nil {
		t.Error("the only Feature has no peer to move past")
	}
}

func TestTreeSiblings(t *testing.T) {
	tree := BuildForest([]WorkItem{
		{ID: 1, Type: "Epic"}, {ID: 2, Type: "Feature", ParentID: 1}, {ID: 3, Type: "Feature", ParentID: 1},
		{ID: 4, Type: "Bug"}, {ID: 5, Type: "Task", ParentID: 4},
	}, NewFilter(nil, nil, nil, nil))
	if ns, orphan, ok := tree.Siblings(3); !ok || orphan || ids(ns) != "2,3" {
		t.Errorf("children: %s %v %v", ids(ns), orphan, ok)
	}
	if ns, orphan, _ := tree.Siblings(4); !orphan || ids(ns) != "4" {
		t.Errorf("orphan: %s %v", ids(ns), orphan)
	}
	if ns, orphan, _ := tree.Siblings(5); orphan || ids(ns) != "5" {
		t.Errorf("orphan child: %s %v", ids(ns), orphan)
	}
	if _, _, ok := tree.Siblings(99); ok {
		t.Error("unknown id")
	}
}

func TestWorkItemIDFromBranch(t *testing.T) {
	cases := []struct {
		template, branch string
		want             int
	}{
		{"", "feature/42-add-thing", 42},
		{"", "feature/42-", 42},
		{"", "feature/add-thing", 0},
		{"", "release/2024", 0},
		{"", "xfeature/42-a", 0},
		{"{type}/{id}", "user-story/7", 7},
		{"{type}/{id}", "user-story/7/x", 0},
		{"wi.{id}+{slug}", "wi.9+a", 9},
		{"wi.{id}+{slug}", "wiX9+a", 0},
		{"{slug}", "feature/42-x", 0},
		{"", "feature/99999999999999999999-x", 0},
	}
	for _, c := range cases {
		got, ok := WorkItemIDFromBranch(c.template, c.branch)
		if got != c.want || ok != (c.want > 0) {
			t.Errorf("WorkItemIDFromBranch(%q, %q) = %d, %v; want %d", c.template, c.branch, got, ok, c.want)
		}
	}
}

func TestPullRequestDraftValidate(t *testing.T) {
	ok := PullRequestDraft{Project: "P", RepositoryID: "r", SourceBranch: "f", TargetBranch: "main", Title: " T ",
		Description: strings.Repeat("é", MaxPullRequestDescription)}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid draft: %v", err)
	}
	for name, mut := range map[string]func(*PullRequestDraft){
		"no title":         func(d *PullRequestDraft) { d.Title = "  " },
		"same branch":      func(d *PullRequestDraft) { d.TargetBranch = "f" },
		"same branch ref":  func(d *PullRequestDraft) { d.TargetBranch = "refs/heads/f" },
		"no repo":          func(d *PullRequestDraft) { d.RepositoryID = "" },
		"bad work item":    func(d *PullRequestDraft) { d.WorkItemIDs = []int{0} },
		"long description": func(d *PullRequestDraft) { d.Description += "x" },
		"long in UTF-16":   func(d *PullRequestDraft) { d.Description = strings.Repeat("😀", MaxPullRequestDescription/2+1) },
	} {
		d := ok
		mut(&d)
		if err := d.Validate(); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestParseWorkItemIDs(t *testing.T) {
	if ids, err := ParseWorkItemIDs(" #1, 2 3 "); err != nil || len(ids) != 3 || ids[0] != 1 || ids[2] != 3 {
		t.Errorf("ids %v %v", ids, err)
	}
	if ids, err := ParseWorkItemIDs(""); err != nil || ids != nil {
		t.Errorf("empty: %v %v", ids, err)
	}
	for _, bad := range []string{"1, x", "0"} {
		if _, err := ParseWorkItemIDs(bad); err == nil {
			t.Errorf("%q: expected error", bad)
		}
	}
}

func TestPullRequestTitleFromBranch(t *testing.T) {
	cases := []struct{ template, branch, want string }{
		{"", "feature/42-add-reset-endpoint", "Add reset endpoint"},
		{"", "feature/42-", ""},
		{"{type}/{id}", "user-story/7", ""},
		{"", "bugfix/fix_login-button", "Fix login button"},
		{"", "users/v/123-ääkköset-ok", "Ääkköset ok"},
		{"", "hotfix", "Hotfix"},
		{"{id}/{slug}", "5/x", "X"},
		{"", "release/2024-11", ""},
		{"", "hotfix/2.0.1", ""},
		{"", "feature/42-v2", "V2"},
	}
	for _, c := range cases {
		if got := PullRequestTitleFromBranch(c.template, c.branch); got != c.want {
			t.Errorf("PullRequestTitleFromBranch(%q, %q) = %q, want %q", c.template, c.branch, got, c.want)
		}
	}
}

func TestCommitListMarkdown(t *testing.T) {
	if got := CommitListMarkdown([]string{"Add x", " ", "Fix y "}); got != "- Add x\n- Fix y" {
		t.Errorf("got %q", got)
	}
	if got := CommitListMarkdown(nil); got != "" {
		t.Errorf("empty: %q", got)
	}
}

func TestJoinDescription(t *testing.T) {
	for _, c := range [][3]string{
		{"Body ", "- a", "Body\n\n- a"},
		{"", "- a", "- a"},
		{"Body", "", "Body"},
		{" ", " ", ""},
	} {
		if got := JoinDescription(c[0], c[1]); got != c[2] {
			t.Errorf("JoinDescription(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}

	// A list that would not fit is cut short, keeping the description within the limit.
	subjects := make([]string, 200)
	for i := range subjects {
		subjects[i] = fmt.Sprintf("Commit number %03d with a subject of about fifty chars", i)
	}
	body := strings.Repeat("b", 1000)
	got := JoinDescription(body, CommitListMarkdown(subjects))
	lines := strings.Split(got, "\n")
	if n := textLength(got); n > MaxPullRequestDescription || n < MaxPullRequestDescription-100 {
		t.Errorf("length %d, want just under %d", n, MaxPullRequestDescription)
	}
	kept := len(lines) - 3 // the body, the blank line and the "more" line
	if !strings.HasPrefix(got, body+"\n\n- Commit number 000") || lines[len(lines)-1] != fmt.Sprintf("- … and %d more commits", 200-kept) {
		t.Errorf("cut list ends %q after %d commits", lines[len(lines)-1], kept)
	}
	if err := (PullRequestDraft{Project: "P", RepositoryID: "r", SourceBranch: "f", TargetBranch: "main", Title: "T", Description: got}).Validate(); err != nil {
		t.Error(err)
	}
	// When the description leaves no room, the list is added whole for Validate to report.
	full := strings.Repeat("b", MaxPullRequestDescription)
	if got := JoinDescription(full, "- a\n- b"); got != full+"\n\n- a\n- b" {
		t.Errorf("no room: %q", got[len(got)-10:])
	}
}

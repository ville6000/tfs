package domain

import (
	"reflect"
	"strings"
	"testing"
)

func TestProgressLevels(t *testing.T) {
	levels := ProgressLevels(scrumCategories())
	want := []ProgressLevel{
		{Types: []string{"Epic"}, ChildTypes: []string{"Feature"}, Unit: "features"},
		{Types: []string{"Feature"}, ChildTypes: []string{"Product Backlog Item"}, Unit: "items"},
	}
	if !reflect.DeepEqual(levels, want) {
		t.Errorf("scrum:\n got %+v\nwant %+v", levels, want)
	}
	if got := strings.Join(ProgressTypes(levels, false), ","); got != "Epic,Feature" {
		t.Errorf("types %s", got)
	}
	if got := strings.Join(ProgressTypes(levels, true), ","); got != "Epic,Feature,Product Backlog Item" {
		t.Errorf("types with children %s", got)
	}

	// Agile: stories.
	agile := []TypeCategory{
		{RefName: CategoryEpic, Default: "Epic", Types: []string{"Epic"}},
		{RefName: CategoryFeature, Default: "Feature", Types: []string{"Feature"}},
		{RefName: CategoryRequirement, Default: "User Story", Types: []string{"User Story"}},
	}
	if l := ProgressLevels(agile); len(l) != 2 || l[1].Unit != "stories" {
		t.Errorf("agile %+v", l)
	}

	// Basic has no features: epics are counted by their issues.
	basic := []TypeCategory{
		{RefName: CategoryEpic, Default: "Epic", Types: []string{"Epic"}},
		{RefName: CategoryRequirement, Default: "Issue", Types: []string{"Issue"}},
		{RefName: CategoryTask, Default: "Task", Types: []string{"Task"}},
	}
	want = []ProgressLevel{{Types: []string{"Epic"}, ChildTypes: []string{"Issue"}, Unit: "issues"}}
	if got := ProgressLevels(basic); !reflect.DeepEqual(got, want) {
		t.Errorf("basic:\n got %+v\nwant %+v", got, want)
	}

	// Without categories: the standard names.
	want = []ProgressLevel{
		{Types: []string{"Epic"}, ChildTypes: []string{"Feature"}, Unit: "features"},
		{Types: []string{"Feature"}, ChildTypes: []string{"User Story", "Product Backlog Item", "Requirement"}, Unit: "stories"},
	}
	if got := ProgressLevels(nil); !reflect.DeepEqual(got, want) {
		t.Errorf("fallback:\n got %+v\nwant %+v", got, want)
	}
	if !want[1].Has("feature") || want[1].Has("Epic") {
		t.Error("Has should match the level's types, ignoring case")
	}
}

func TestPlural(t *testing.T) {
	for in, want := range map[string]string{"story": "stories", "feature": "features", "key": "keys", "box": "boxes", "issue": "issues"} {
		if got := plural(in); got != want {
			t.Errorf("plural(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSplitStates(t *testing.T) {
	s := SplitStates(map[string]string{"New": "Proposed", "Active": "InProgress", "Resolved": "Resolved", "Closed": "Completed", "Shipped": "Completed", "Removed": "Removed"})
	if !reflect.DeepEqual(s, StateSplit{Done: []string{"Closed", "Shipped"}, Removed: []string{"Removed"}}) {
		t.Errorf("split %+v", s)
	}
	if fb := SplitStates(nil); !reflect.DeepEqual(fb.Done, []string{"Closed", "Done", "Completed"}) || !reflect.DeepEqual(fb.Removed, []string{"Removed"}) {
		t.Errorf("fallback %+v", fb)
	}
	splits := StateSplits{"epic": s, "feature": {Done: []string{"Done"}, Removed: []string{"Removed"}}}
	if got := splits.Of("EPIC"); !reflect.DeepEqual(got, s) {
		t.Errorf("Of should ignore case: %+v", got)
	}
	if got := splits.Of("Unknown"); !reflect.DeepEqual(got, SplitStates(nil)) {
		t.Errorf("unknown type should fall back: %+v", got)
	}
	if got := strings.Join(splits.Finished([]string{"Epic", "Feature"}), ","); got != "Closed,Shipped,Removed,Done" {
		t.Errorf("finished %s", got)
	}
}

func TestTreeSetProgress(t *testing.T) {
	tree := BuildForest([]WorkItem{
		{ID: 1, Type: "Epic"},
		{ID: 2, Type: "Feature", ParentID: 1},
		{ID: 3, Type: "Feature"},
	}, NewFilter(nil, nil, nil, nil))
	if tree.HasProgress() {
		t.Fatal("no progress yet")
	}
	tree.SetProgress(map[int]Progress{2: {Done: 1, Total: 2, Unit: "stories"}, 3: {Unit: "stories"}})
	if !tree.HasProgress() || tree.Roots[0].Progress != nil {
		t.Error("only the items given get progress")
	}
	if p := tree.Roots[0].Children[0].Progress; p == nil || *p != (Progress{Done: 1, Total: 2, Unit: "stories"}) {
		t.Errorf("child progress %+v", p)
	}
	if tree.Orphans[0].Progress == nil {
		t.Error("orphans get progress too")
	}
	var ids []int
	for _, w := range tree.Items() {
		ids = append(ids, w.ID)
	}
	if !reflect.DeepEqual(ids, []int{1, 2, 3}) {
		t.Errorf("items %v", ids)
	}
}

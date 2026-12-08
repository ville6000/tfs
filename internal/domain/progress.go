package domain

import (
	"slices"
	"strings"
)

// Progress counts how many of a work item's children at the next backlog level are done, as
// the web backlog's "Progress by Features" and "Progress by User Stories" rollups do. Removed
// children are left out of Total.
type Progress struct {
	Done  int `json:"done"`
	Total int `json:"total"`
	// Unit names the children counted, plural and lowercase: "features", "stories".
	Unit string `json:"unit"`
}

// ProgressLevel is a backlog level whose items' progress is counted by their children of the
// level below it, e.g. Epics by their Features.
type ProgressLevel struct {
	Types      []string
	ChildTypes []string
	Unit       string
}

// Has reports whether typ is one of the level's types.
func (l ProgressLevel) Has(typ string) bool { return containsFold(l.Types, typ) }

// ProgressLevels returns the levels the progress view counts: Epics by their Features and
// Features by their requirements (User Stories, Product Backlog Items, …). A process without
// Features, such as Basic, counts Epics by their requirements (Issues). Without categories the
// standard processes' names are used.
func ProgressLevels(cats []TypeCategory) []ProgressLevel {
	epics := categoryTypes(cats, CategoryEpic, "Epic")
	features := categoryTypes(cats, CategoryFeature, "Feature")
	if len(cats) > 0 && !hasCategory(cats, CategoryFeature) {
		features = nil
	}
	reqs := RequirementTypes(cats)
	reqUnit := "stories"
	if len(cats) > 0 {
		reqUnit = unitOf(cats, CategoryRequirement, reqs)
	}
	if len(features) == 0 {
		return []ProgressLevel{{Types: epics, ChildTypes: reqs, Unit: reqUnit}}
	}
	return []ProgressLevel{
		{Types: epics, ChildTypes: features, Unit: unitOf(cats, CategoryFeature, features)},
		{Types: features, ChildTypes: reqs, Unit: reqUnit},
	}
}

// ProgressTypes returns the types of every level, which the progress view lists, and with
// children, also the types the levels count.
func ProgressTypes(levels []ProgressLevel, children bool) []string {
	var out []string
	add := func(types []string) {
		for _, t := range types {
			if !containsFold(out, t) {
				out = append(out, t)
			}
		}
	}
	for _, l := range levels {
		add(l.Types)
		if children {
			add(l.ChildTypes)
		}
	}
	return out
}

func hasCategory(cats []TypeCategory, ref string) bool {
	return slices.ContainsFunc(cats, func(c TypeCategory) bool { return c.RefName == ref && len(c.Types) > 0 })
}

func categoryTypes(cats []TypeCategory, ref, fallback string) []string {
	for _, c := range cats {
		if c.RefName == ref && len(c.Types) > 0 {
			return c.Types
		}
	}
	return []string{fallback}
}

// unitOf names a category's items by the last word of its default type, pluralized: "User
// Story" → "stories", "Product Backlog Item" → "items".
func unitOf(cats []TypeCategory, ref string, types []string) string {
	name := ""
	for _, c := range cats {
		if c.RefName == ref {
			name = c.Default
		}
	}
	if name == "" && len(types) > 0 {
		name = types[0]
	}
	words := strings.Fields(strings.ToLower(name))
	if len(words) == 0 {
		return "items"
	}
	return plural(words[len(words)-1])
}

func plural(w string) string {
	switch {
	case strings.HasSuffix(w, "y") && len(w) > 1 && !strings.ContainsAny(w[len(w)-2:len(w)-1], "aeiou"):
		return w[:len(w)-1] + "ies"
	case strings.HasSuffix(w, "s"), strings.HasSuffix(w, "x"), strings.HasSuffix(w, "ch"), strings.HasSuffix(w, "sh"):
		return w + "es"
	}
	return w + "s"
}

// State categories, which map each process's state names onto the same workflow stages.
const (
	StateCategoryCompleted = "Completed"
	StateCategoryRemoved   = "Removed"
)

// Used when the server cannot list a type's state categories.
var (
	fallbackDoneStates    = []string{"Closed", "Done", "Completed"}
	fallbackRemovedStates = []string{"Removed"}
)

// StateSplit is the states of a work item type that count as done (the Completed category) and
// those left out of progress (the Removed category).
type StateSplit struct {
	Done    []string
	Removed []string
}

// SplitStates splits a type's states, given as name → category. Without categories it falls
// back to the standard processes' names.
func SplitStates(categories map[string]string) StateSplit {
	if len(categories) == 0 {
		return StateSplit{Done: fallbackDoneStates, Removed: fallbackRemovedStates}
	}
	var s StateSplit
	for name, cat := range categories {
		switch {
		case strings.EqualFold(cat, StateCategoryCompleted):
			s.Done = append(s.Done, name)
		case strings.EqualFold(cat, StateCategoryRemoved):
			s.Removed = append(s.Removed, name)
		}
	}
	slices.Sort(s.Done)
	slices.Sort(s.Removed)
	return s
}

// StateSplits holds the split states of work item types by lowercase name.
type StateSplits map[string]StateSplit

// Of returns the split states of typ, or the standard processes' names for a type not in s.
func (s StateSplits) Of(typ string) StateSplit {
	if v, ok := s[strings.ToLower(typ)]; ok {
		return v
	}
	return SplitStates(nil)
}

// Finished returns the done and removed states of types, which the progress view hides
// unless asked to show every state.
func (s StateSplits) Finished(types []string) []string {
	var out []string
	for _, t := range types {
		v := s.Of(t)
		for _, st := range slices.Concat(v.Done, v.Removed) {
			if !containsFold(out, st) {
				out = append(out, st)
			}
		}
	}
	return out
}

// TypeStates selects work items of one type by state: those in States, or with Exclude, those
// not in States. Empty States with Exclude selects every state.
type TypeStates struct {
	Type    string
	States  []string
	Exclude bool
}

// SetProgress attaches progress to the nodes whose ids are in p.
func (t *Tree) SetProgress(p map[int]Progress) {
	var walk func([]*TreeNode)
	walk = func(nodes []*TreeNode) {
		for _, n := range nodes {
			if pr, ok := p[n.Item.ID]; ok {
				n.Progress = &pr
			}
			walk(n.Children)
		}
	}
	walk(t.Roots)
	walk(t.Orphans)
}

// Items returns every work item in the tree.
func (t Tree) Items() []WorkItem {
	var out []WorkItem
	var walk func([]*TreeNode)
	walk = func(nodes []*TreeNode) {
		for _, n := range nodes {
			out = append(out, n.Item)
			walk(n.Children)
		}
	}
	walk(t.Roots)
	walk(t.Orphans)
	return out
}

// HasProgress reports whether any node carries progress.
func (t Tree) HasProgress() bool {
	var has func([]*TreeNode) bool
	has = func(nodes []*TreeNode) bool {
		return slices.ContainsFunc(nodes, func(n *TreeNode) bool { return n.Progress != nil || has(n.Children) })
	}
	return has(t.Roots) || has(t.Orphans)
}

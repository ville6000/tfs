package tui

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ville6000/tfs/internal/domain"
)

func press(s string) tea.KeyPressMsg {
	switch s {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "pgup":
		return tea.KeyPressMsg{Code: tea.KeyPgUp}
	case "pgdown":
		return tea.KeyPressMsg{Code: tea.KeyPgDown}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "backspace":
		return tea.KeyPressMsg{Code: tea.KeyBackspace}
	case "ctrl+f":
		return tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl}
	case "ctrl+s":
		return tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}
	}
	r := []rune(s)[0]
	return tea.KeyPressMsg{Code: r, Text: s}
}

func typeText(t Table, s string) Table {
	for _, r := range s {
		t, _ = t.Update(press(string(r)))
	}
	return t
}

// recorder is a screen that keeps the messages it gets.
type recorder struct {
	Confirm
	got []tea.Msg
}

func (r *recorder) Update(msg tea.Msg) (Screen, tea.Cmd) {
	r.got = append(r.got, msg)
	return r, nil
}

// A form says "next field" without saying whose. In every form that is open, it would fill in and
// submit those below the one the user sees.
func TestAppMessagesForTheTop(t *testing.T) {
	below, top := &recorder{}, &recorder{}
	app := NewApp(below)
	app.stack = append(app.stack, top)
	form := huh.NewForm(huh.NewGroup(huh.NewConfirm()))
	_, cmd := form.Update(huh.NextField())
	filledIn := collect(cmd) // the group is done
	if len(filledIn) == 0 {
		t.Fatal("the form says nothing at its end")
	}
	msgs := append([]tea.Msg{huh.NextField(), huh.PrevField(), tea.PasteMsg{Content: "x"}, press("a")}, filledIn...)
	for _, msg := range msgs {
		app.Update(msg)
	}
	if len(top.got) != len(msgs) || len(below.got) != 0 {
		t.Errorf("top got %T, the one below it %T", top.got, below.got)
	}
	app.Update(workItemChangedMsg{}) // data is for every screen
	if len(top.got) != len(msgs)+1 || len(below.got) != 1 {
		t.Errorf("top got %v, the one below it %v", top.got, below.got)
	}
}

func TestTableMovesWhileFiltering(t *testing.T) {
	tb := NewTable([]Column{{Title: "TITLE", Flex: true}})
	tb.SetSize(60, 12) // ten rows, below the header and above the footer
	rows := make([]Row, 25)
	for i := range rows {
		rows[i] = Row{Key: i + 1, Cells: []string{"row"}}
	}
	tb.SetRows(rows)
	tb, _ = tb.Update(press("/"))
	tb = typeText(tb, "row")
	for _, step := range []struct {
		key  string
		want int
	}{{"pgdown", 11}, {"down", 12}, {"pgdown", 22}, {"pgdown", 25}, {"pgup", 15}, {"up", 14}, {"pgup", 4}, {"pgup", 1}} {
		tb, _ = tb.Update(press(step.key))
		if r, _ := tb.Selected(); r.Key != step.want || !tb.Filtering() || tb.filter.Value() != "row" {
			t.Errorf("%s: on row %d, want %d; filtering %v for %q", step.key, r.Key, step.want, tb.Filtering(), tb.filter.Value())
		}
	}
}

func TestTableFilter(t *testing.T) {
	tb := NewTable([]Column{{Title: "ID"}, {Title: "TITLE", Flex: true}})
	tb.SetSize(60, 10)
	tb.SetRows([]Row{
		{Key: 1, Cells: []string{"1", "Login page"}},
		{Key: 2, Cells: []string{"2", "Billing"}},
		{Key: 3, Cells: []string{"3", "Login API"}},
	})
	tb, _ = tb.Update(press("/"))
	if !tb.Filtering() {
		t.Fatal("expected filtering")
	}
	tb = typeText(tb, "login api")
	if len(tb.rows) != 1 || tb.rows[0].Key != 3 {
		t.Fatalf("rows = %+v", tb.rows)
	}
	tb, _ = tb.Update(press("enter"))
	if tb.Filtering() {
		t.Error("enter should leave filter input")
	}
	tb, _ = tb.Update(tea.PasteMsg{Content: "x"}) // the filter does not have the keyboard
	if len(tb.rows) != 1 {
		t.Errorf("paste outside of the filter: rows = %+v", tb.rows)
	}
	tb, _ = tb.Update(press("esc"))
	tb, _ = tb.Update(press("/"))
	tb, _ = tb.Update(tea.PasteMsg{Content: "billing\n"})
	if len(tb.rows) != 1 || tb.rows[0].Key != 2 {
		t.Errorf("paste: rows = %+v", tb.rows)
	}
	tb, _ = tb.Update(press("esc"))
	if len(tb.rows) != 3 {
		t.Errorf("esc should clear the filter: %d rows", len(tb.rows))
	}
	tb, _ = tb.Update(press("G"))
	if r, _ := tb.Selected(); r.Key != 3 {
		t.Errorf("G should select last, got %d", r.Key)
	}
	// Reload keeps the selection on the same key.
	tb.SetRows([]Row{{Key: 3, Cells: []string{"3", "x"}}, {Key: 1, Cells: []string{"1", "y"}}})
	if r, _ := tb.Selected(); r.Key != 3 {
		t.Errorf("selection lost after reload: %d", r.Key)
	}
	view := ansi.Strip(tb.View())
	if !strings.Contains(view, "TITLE") || !strings.Contains(view, "1/2") {
		t.Errorf("view:\n%s", view)
	}
}

func TestTableFuzzyFilter(t *testing.T) {
	rows := []Row{
		{Key: 1, Cells: []string{"8009"}, Search: "8009 Release train Went through the steps with the team, then planned the next ones and wrote a page about it"},
		{Key: 2, Cells: []string{"42"}, Search: "42 Status page Fixed the layout"},
		{Key: 3, Cells: []string{"7"}, Search: "7 Daily Stand-up"},
		{Key: 4, Cells: []string{"80"}, Search: "80 Planning meeting for item 8009"},
		{Key: 5, Cells: []string{"5"}, Search: "5 Development of the api, in a library"},
	}
	filter := func(text string, fuzzy bool) (Table, []int) {
		tb := NewTable([]Column{{Title: "ID"}})
		if fuzzy {
			tb.SetFuzzy()
		}
		tb.SetSize(60, 10)
		tb.SetRows(rows)
		tb, _ = tb.Update(press("G"))
		tb, _ = tb.Update(press("/"))
		tb = typeText(tb, text)
		var keys []int
		for _, r := range tb.rows {
			keys = append(keys, r.Key)
		}
		return tb, keys
	}
	for _, tc := range []struct {
		text  string
		exact []int
		fuzzy []int
	}{
		{"8009", []int{1, 4}, []int{1, 4}},
		{"stpg", nil, []int{2}},                          // but not the long text of 1, which has the letters too
		{"daily", []int{3}, []int{3}},                    // 5 has the letters, far apart
		{"page status", []int{2}, []int{2}},              // in any order
		{"pge fixed", nil, []int{2}},                     // each word on its own
		{"mting", nil, []int{4}},                         // a letter left out
		{"plan", []int{1, 4}, []int{1, 4}},               // as typed: the order of the list
		{"zz", nil, nil},                                 //
		{"", []int{1, 2, 3, 4, 5}, []int{1, 2, 3, 4, 5}}, // everything
	} {
		if _, got := filter(tc.text, false); !slices.Equal(got, tc.exact) {
			t.Errorf("%q finds %v, want %v", tc.text, got, tc.exact)
		}
		tb, got := filter(tc.text, true)
		if !slices.Equal(got, tc.fuzzy) {
			t.Errorf("%q finds %v with fuzzy, want %v", tc.text, got, tc.fuzzy)
		}
		if r, ok := tb.Selected(); ok && tc.text != "" && r.Key != tc.fuzzy[0] {
			t.Errorf("%q selects %d, want the best match", tc.text, r.Key)
		}
		if tb, _ = tb.Update(press("esc")); len(tb.rows) != len(rows) || tb.rows[0].Key != 1 {
			t.Errorf("clearing %q does not bring the list back", tc.text)
		}
	}
	// What is written as typed comes before what is only similar.
	tb := NewTable([]Column{{Title: "T"}})
	tb.SetFuzzy()
	tb.SetRows([]Row{{Key: 1, Cells: []string{"dev-op"}}, {Key: 2, Cells: []string{"d.o.p"}}, {Key: 3, Cells: []string{"a very long text about a dop in it"}}})
	tb, _ = tb.Update(press("/"))
	if tb = typeText(tb, "dop"); len(tb.rows) != 3 || tb.rows[0].Key != 3 {
		t.Errorf("rows = %+v", tb.rows)
	}
}

func sampleTree() domain.Tree {
	return domain.BuildForest([]domain.WorkItem{
		{ID: 1, Type: "Epic", Title: "E"},
		{ID: 2, Type: "Feature", Title: "F", ParentID: 1},
		{ID: 3, Type: "Task", Title: "T", ParentID: 2},
		{ID: 4, Type: "Bug", Title: "B"},
	}, domain.NewFilter(nil, nil, nil, nil))
}

func TestTreeCollapseExpand(t *testing.T) {
	tv := NewTreeView("t", &Actions{}, func(context.Context) (domain.Tree, error) { return sampleTree(), nil })
	tv.SetSize(80, 20)
	tree := sampleTree()
	tv.Update(treeLoadedMsg{screen: tv.id, tree: tree})
	if len(tv.entries) != 5 { // 1,2,3, No parent, 4
		t.Fatalf("entries = %d", len(tv.entries))
	}
	tv.Update(press("j")) // on #2
	tv.Update(press("left"))
	if len(tv.entries) != 4 || !tv.collapsed[2] {
		t.Fatalf("collapse #2: %d entries", len(tv.entries))
	}
	tv.Update(press("left")) // already collapsed: jump to parent
	if tv.entries[tv.cursor].key != 1 {
		t.Errorf("cursor should move to parent, at %d", tv.entries[tv.cursor].key)
	}
	tv.Update(press("z"))
	if len(tv.entries) != 2 {
		t.Errorf("collapse all: %d entries", len(tv.entries))
	}
	tv.Update(press("e"))
	if len(tv.entries) != 5 {
		t.Errorf("expand all: %d entries", len(tv.entries))
	}
	view := ansi.Strip(tv.View())
	if !strings.Contains(view, "No parent") || !strings.Contains(view, "└─") {
		t.Errorf("view:\n%s", view)
	}
}

type stubScreen struct {
	title string
	got   []tea.Msg
}

func (s *stubScreen) Init() tea.Cmd                      { return nil }
func (s *stubScreen) Update(m tea.Msg) (Screen, tea.Cmd) { s.got = append(s.got, m); return s, nil }
func (s *stubScreen) View() string                       { return s.title }
func (s *stubScreen) SetSize(int, int)                   {}
func (s *stubScreen) Title() string                      { return s.title }
func (s *stubScreen) Help() []key.Binding                { return nil }
func (s *stubScreen) Capturing() bool                    { return false }

func TestAppStackAndBroadcast(t *testing.T) {
	root, child := &stubScreen{title: "root"}, &stubScreen{title: "child"}
	app := NewApp(root)
	app.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	app.Update(PushMsg{child})
	if app.top() != child {
		t.Fatal("push failed")
	}
	type custom struct{}
	app.Update(custom{})
	if len(root.got) != 1 || len(child.got) != 1 {
		t.Errorf("broadcast: root=%d child=%d", len(root.got), len(child.got))
	}
	app.Update(press("x"))
	if len(root.got) != 1 || len(child.got) != 2 {
		t.Error("keys must only reach the top screen")
	}
	app.Update(press("esc"))
	if app.top() != root {
		t.Error("esc should pop")
	}
	if _, cmd := app.Update(press("q")); cmd == nil {
		t.Error("q should quit")
	}
	view := ansi.Strip(app.View().Content)
	if !strings.Contains(view, "root") {
		t.Errorf("view:\n%s", view)
	}
}

func TestTreeInsertsCreatedChild(t *testing.T) {
	tv := NewTreeView("t", &Actions{}, nil)
	tv.SetSize(80, 20)
	tv.Update(treeLoadedMsg{screen: tv.id, tree: sampleTree()})
	tv.Update(press("z")) // collapse everything; creation must expand the parent
	tv.Update(workItemCreatedMsg{item: domain.WorkItem{ID: 9, Type: "Feature", Title: "New"}, parentID: 1})
	sel, ok := tv.selected()
	if !ok || sel.ID != 9 {
		t.Fatalf("new child should be selected, got %+v", sel)
	}
	if tv.collapsed[1] {
		t.Error("parent should be expanded")
	}
	if !strings.Contains(ansi.Strip(tv.View()), "#9 Feature") {
		t.Errorf("view:\n%s", ansi.Strip(tv.View()))
	}
}

func TestTreeAssigneeColumn(t *testing.T) {
	tree := domain.BuildForest([]domain.WorkItem{
		{ID: 1, Type: "Epic", Title: "Short", AssignedTo: "Alice"},
		{ID: 2, Type: "Feature", Title: "A much longer feature title", ParentID: 1, AssignedTo: "Bob"},
		{ID: 3, Type: "Task", Title: "Unassigned", ParentID: 2},
	}, domain.NewFilter(nil, nil, nil, nil))
	tv := NewTreeView("t", &Actions{}, nil)
	tv.SetSize(100, 10)
	tv.Update(treeLoadedMsg{screen: tv.id, tree: tree})
	lines := strings.Split(ansi.Strip(tv.View()), "\n")
	col := func(line, name string) int { // display column, not byte offset
		i := strings.Index(line, name)
		if i < 0 {
			return -1
		}
		return ansi.StringWidth(line[:i])
	}
	a, b := col(lines[0], "Alice"), col(lines[1], "Bob")
	if a < 0 || a != b {
		t.Fatalf("assignees not aligned (%d, %d):\n%s", a, b, strings.Join(lines, "\n"))
	}
	if !strings.HasSuffix(strings.TrimRight(lines[2], " "), "Unassigned") {
		t.Errorf("unassigned row should end with its title: %q", lines[2])
	}

	// Narrow: titles are truncated before the assignee is dropped.
	tv.SetSize(52, 10)
	lines = strings.Split(ansi.Strip(tv.View()), "\n")
	if !strings.HasSuffix(lines[1], "Bob") || !strings.Contains(lines[1], "…") {
		t.Errorf("narrow line: %q", lines[1])
	}

	// Very narrow: no room for the column at all.
	tv.SetSize(30, 10)
	if strings.Contains(ansi.Strip(tv.View()), "Alice") {
		t.Errorf("assignee should be dropped when too narrow:\n%s", ansi.Strip(tv.View()))
	}
}

func TestTreeProgressColumn(t *testing.T) {
	tree := domain.BuildForest([]domain.WorkItem{
		{ID: 1, Type: "Epic", Title: "Short", AssignedTo: "Alice"},
		{ID: 2, Type: "Feature", Title: "A much longer feature title", ParentID: 1, AssignedTo: "Bob"},
		{ID: 3, Type: "Feature", Title: "Empty", ParentID: 1},
	}, domain.NewFilter(nil, nil, nil, nil))
	tree.SetProgress(map[int]domain.Progress{
		1: {Done: 1, Total: 2, Unit: "features"},
		2: {Done: 3, Total: 12, Unit: "stories"},
		3: {Unit: "stories"},
	})
	tv := NewTreeView("t", &Actions{}, nil)
	tv.SetSize(120, 10)
	tv.Update(treeLoadedMsg{screen: tv.id, tree: tree})
	lines := strings.Split(ansi.Strip(tv.View()), "\n")
	col := func(line, s string) int {
		i := strings.Index(line, s)
		if i < 0 {
			return -1
		}
		return ansi.StringWidth(line[:i])
	}
	if p1, p2, p3 := col(lines[0], "1/2 features"), col(lines[1], "3/12 stories"), col(lines[2], "no stories"); p1 < 0 || p1 != p2 || p3 != col(lines[0], "█") {
		t.Fatalf("progress not aligned (%d, %d, %d):\n%s", p1, p2, p3, strings.Join(lines, "\n"))
	}
	if a, b := col(lines[0], "Alice"), col(lines[1], "Bob"); a < 0 || a != b || a < col(lines[1], "stories") {
		t.Fatalf("assignees should line up after the progress (%d, %d):\n%s", a, b, strings.Join(lines, "\n"))
	}

	// Narrow: titles are truncated first, then the assignees go, and the progress stays.
	tv.SetSize(60, 10)
	lines = strings.Split(ansi.Strip(tv.View()), "\n")
	if !strings.HasSuffix(lines[1], "3/12 stories  Bob") || !strings.Contains(lines[1], "…") {
		t.Errorf("narrow line: %q", lines[1])
	}
	tv.SetSize(50, 10)
	lines = strings.Split(ansi.Strip(tv.View()), "\n")
	if strings.Contains(lines[1], "Bob") || !strings.HasSuffix(lines[1], "3/12 stories") {
		t.Errorf("narrower line: %q", lines[1])
	}
	tv.SetSize(30, 10)
	lines = strings.Split(ansi.Strip(tv.View()), "\n")
	if !strings.Contains(lines[1], "#2") || !strings.Contains(lines[1], "██") {
		t.Errorf("very narrow line should keep the id and some progress: %q", lines[1])
	}
}

func orderedTree() domain.Tree {
	tree := domain.BuildForest([]domain.WorkItem{
		{ID: 1, Type: "Epic", Title: "A", Order: 10, Project: "P"},
		{ID: 2, Type: "Epic", Title: "B", Order: 20, Project: "P"},
		{ID: 3, Type: "Epic", Title: "C", Order: 30, Project: "P"},
	}, domain.NewFilter(nil, nil, nil, nil))
	tree.Ordered = true
	return tree
}

func entryIDs(tv *TreeView) string {
	var s []string
	for _, e := range tv.entries {
		s = append(s, strconv.Itoa(e.key))
	}
	return strings.Join(s, ",")
}

func TestTreeMoveQueuesSaves(t *testing.T) {
	tv := NewTreeView("t", &Actions{}, nil)
	tv.SetSize(80, 20)
	tv.Update(treeLoadedMsg{screen: tv.id, tree: orderedTree()})
	tv.Update(press("G")) // #3

	if _, cmd := tv.Update(press("K")); cmd == nil || entryIDs(tv) != "1,3,2" || !tv.saving {
		t.Fatalf("K: %s saving=%v", entryIDs(tv), tv.saving)
	}
	if sel, _ := tv.selected(); sel.ID != 3 {
		t.Errorf("selection should follow the moved item, got #%d", sel.ID)
	}
	// A second move while the first is saving is applied locally and queued.
	tv.Update(tea.KeyPressMsg{Code: tea.KeyUp, Mod: tea.ModShift})
	if entryIDs(tv) != "3,1,2" || len(tv.pendingMoves) != 1 {
		t.Fatalf("shift+up: %s pending=%v", entryIDs(tv), tv.pendingMoves)
	}
	// First save completes: its order is recorded and the queued move is sent next.
	tv.Update(reorderDoneMsg{screen: tv.id, id: 3, orders: map[int]float64{3: 15}})
	if !tv.saving || len(tv.pendingMoves) != 0 || tv.tree.Roots[0].Item.Order != 15 {
		t.Fatalf("after first save: saving=%v pending=%v order=%v", tv.saving, tv.pendingMoves, tv.tree.Roots[0].Item.Order)
	}
	tv.Update(reorderDoneMsg{screen: tv.id, id: 3, orders: map[int]float64{3: 5}})
	if tv.saving {
		t.Error("queue should be drained")
	}

	tv.Update(press("J"))
	if entryIDs(tv) != "1,3,2" {
		t.Errorf("J: %s", entryIDs(tv))
	}
	tv.Update(press("J"))
	tv.Update(reorderDoneMsg{screen: tv.id, id: 3, err: errors.New("boom")})
	if tv.saving || len(tv.pendingMoves) != 0 {
		t.Errorf("error should clear the queue: saving=%v pending=%v", tv.saving, tv.pendingMoves)
	}
}

// A load that was running while an item moved may have read the old order: its answer must not
// undo the move on screen, and the tree is loaded again once the move is saved.
func TestTreeMoveKeptWhenLoadFinishes(t *testing.T) {
	loads := 0
	setup := func() *TreeView {
		loads = 0
		tv := NewTreeView("t", &Actions{}, func(context.Context) (domain.Tree, error) { loads++; return orderedTree(), nil })
		tv.SetSize(80, 20)
		tv.Update(treeLoadedMsg{screen: tv.id, tree: orderedTree()})
		tv.Update(press("G")) // #3
		return tv
	}
	loaded := func(cmd tea.Cmd) tea.Msg {
		for _, msg := range collect(cmd) {
			if m, ok := msg.(treeLoadedMsg); ok {
				return m
			}
		}
		t.Fatal("no load ran")
		return nil
	}
	saved := reorderDoneMsg{id: 3, orders: map[int]float64{3: 15}}

	// r, K, and the load's answer comes before the move is saved.
	tv := setup()
	_, cmd := tv.Update(press("r"))
	old := loaded(cmd)
	tv.Update(press("K"))
	tv.Update(old)
	if entryIDs(tv) != "1,3,2" {
		t.Errorf("the old order replaced the move: %s", entryIDs(tv))
	}
	saved.screen = tv.id
	_, cmd = tv.Update(saved)
	if tv.Update(loaded(cmd)); loads != 2 {
		t.Errorf("%d loads; want the tree loaded again after the save", loads)
	}

	// r, K, and the move is saved before the load's answer comes.
	tv = setup()
	_, cmd = tv.Update(press("r"))
	old = loaded(cmd)
	tv.Update(press("K"))
	saved.screen = tv.id
	tv.Update(saved)
	_, cmd = tv.Update(old)
	if entryIDs(tv) != "1,3,2" {
		t.Errorf("the old order replaced the saved move: %s", entryIDs(tv))
	}
	// The second load began after the save, so what it read is shown.
	if tv.Update(loaded(cmd)); loads != 2 || entryIDs(tv) != "1,2,3" {
		t.Errorf("%d loads, showing %s; want the second load's answer", loads, entryIDs(tv))
	}
}

func TestTreeMoveNeedsBacklogOrder(t *testing.T) {
	tv := NewTreeView("t", &Actions{}, nil)
	tv.SetSize(80, 20)
	tree := orderedTree()
	tree.Ordered = false
	tv.Update(treeLoadedMsg{screen: tv.id, tree: tree})
	tv.Update(press("j"))
	tv.Update(press("K"))
	if entryIDs(tv) != "1,2,3" || tv.saving {
		t.Errorf("unordered tree must not move: %s", entryIDs(tv))
	}
}

// In a tree built around an item, only the items below it have all their siblings loaded.
func TestFocusTreeMovesOnlyBelowFocus(t *testing.T) {
	tv := NewTreeView("t", &Actions{}, nil)
	tv.SetSize(80, 20)
	tree := domain.BuildFocus(
		[]domain.WorkItem{{ID: 2, Type: "Feature", Order: 1, ParentID: 1}, {ID: 1, Type: "Epic"}},
		[]domain.WorkItem{{ID: 3, Type: "Story", Order: 10, ParentID: 2}, {ID: 4, Type: "Story", Order: 20, ParentID: 2}},
		domain.NewFilter(nil, nil, nil, nil))
	tree.Ordered = true
	tv.Update(treeLoadedMsg{screen: tv.id, tree: tree})
	tv.Update(press("j")) // on #2, the focus item
	if _, cmd := tv.Update(press("K")); cmd == nil || tv.saving {
		t.Error("the focus item does not move")
	}
	tv.Update(press("j"))
	tv.Update(press("j")) // on #4
	tv.Update(press("K"))
	if got := entryIDs(tv); got != "1,2,4,3" {
		t.Errorf("an item below the focus moves: %s", got)
	}
}

func TestBranchKeyInListAndTree(t *testing.T) {
	var got []int
	act := &Actions{Branch: func(_ context.Context, w domain.WorkItem) (string, error) {
		got = append(got, w.ID)
		if w.ID == 3 {
			return "", errors.New("dirty working tree")
		}
		return "Switched to new branch feature/1-e (from origin/main)", nil
	}}

	tv := NewTreeView("t", act, nil)
	tv.SetSize(80, 20)
	tv.Update(treeLoadedMsg{screen: tv.id, tree: sampleTree()})
	if _, cmd := tv.Update(press("b")); cmd == nil {
		t.Fatal("b in the tree should create a branch")
	}
	if msg := act.branchMsg(domain.WorkItem{ID: 1}).(StatusMsg); msg.Err || !strings.Contains(msg.Text, "feature/1-e") {
		t.Errorf("status %+v", msg)
	}
	if msg := act.branchMsg(domain.WorkItem{ID: 3}).(StatusMsg); !msg.Err || msg.Text != "dirty working tree" {
		t.Errorf("error status %+v", msg)
	}

	l := NewWorkItemList("l", act, nil)
	l.SetSize(80, 10)
	l.Update(workItemsLoadedMsg{screen: l.id, items: []domain.WorkItem{{ID: 7, Type: "Task", Title: "x"}}})
	if _, cmd := l.Update(press("b")); cmd == nil {
		t.Fatal("b in the list should create a branch")
	}
	if !strings.Contains(ansi.Strip(strings.Join(func() []string {
		var s []string
		for _, k := range l.Help() {
			s = append(s, k.Help().Key+" "+k.Help().Desc)
		}
		return s
	}(), " ")), "b branch") {
		t.Error("list help should mention b branch")
	}
	if (&Actions{}).branch(domain.WorkItem{ID: 1}) != nil {
		t.Error("no Branch action means nothing to do")
	}
	_ = got
}

// A tree that leaves items out says so in the status line.
func TestTreeNote(t *testing.T) {
	tv := NewTreeView("t", &Actions{}, nil)
	tv.SetSize(80, 20)
	tree := sampleTree()
	tree.Note = "only the 1000 most recently changed items were loaded"
	_, cmd := tv.Update(treeLoadedMsg{screen: tv.id, tree: tree})
	if msg, ok := run(cmd).(StatusMsg); !ok || msg.Err || msg.Text != tree.Note {
		t.Errorf("status %#v", run(cmd))
	}
	if _, cmd := tv.Update(treeLoadedMsg{screen: tv.id, tree: sampleTree()}); cmd != nil {
		t.Errorf("no note, no status: %#v", run(cmd))
	}
}

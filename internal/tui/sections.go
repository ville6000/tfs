package tui

import (
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ville6000/tfs/internal/ui"
)

var (
	keyNextSection = key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab", "next section"))
	keyPrevSection = key.NewBinding(key.WithKeys("shift+tab"), key.WithHelp("shift+tab", "previous section"))
)

// listSection is one titled table of a sectionList.
type listSection struct {
	ui.HomeSection
	table   Table // lays out the rows; the sectionList does the scrolling
	entries []any // what each row shows, such as a PullRequest, Build or WorkItem
	loaded  bool
	err     error
	note    string
}

func newSection(s ui.HomeSection, cols ...Column) *listSection {
	return &listSection{HomeSection: s, table: NewTable(cols)}
}

func (s *listSection) heading() string {
	title := ui.Bold.Render(s.Title)
	switch {
	case !s.loaded && s.err == nil:
		return title + "  " + ui.Muted.Render("loading…")
	case s.err != nil:
		return title
	case len(s.entries) == 0:
		return title + "  " + ui.Muted.Render(s.None)
	}
	return title + "  " + ui.Muted.Render(strconv.Itoa(len(s.entries)))
}

// sectionList shows titled tables one after another in one scrollable list, with one cursor
// across them. The home and activity screens are built on it.
type sectionList struct {
	sections []*listSection
	// sec and row are the selected entry; row is -1 while there is none.
	sec, row int
	// moved is set once the user moves the cursor; until then loads keep it on the first entry.
	moved  bool
	offset int // first visible line
	width  int
	height int
}

func newSectionList(sections ...*listSection) sectionList {
	return sectionList{sections: sections, row: -1}
}

func (l *sectionList) SetSize(w, ht int) {
	l.width, l.height = w, ht
	for _, s := range l.sections {
		s.table.SetSize(w, ht)
	}
	l.follow()
}

func (l *sectionList) selected() (any, bool) {
	if l.row < 0 || l.sec < 0 || l.sec >= len(l.sections) || l.row >= len(l.sections[l.sec].entries) {
		return nil, false
	}
	return l.sections[l.sec].entries[l.row], true
}

// positions lists every selectable entry as (section, row), top to bottom.
func (l *sectionList) positions() [][2]int {
	var out [][2]int
	for si, s := range l.sections {
		for ri := range s.entries {
			out = append(out, [2]int{si, ri})
		}
	}
	return out
}

func (l *sectionList) selectFirst() {
	l.sec, l.row = 0, -1
	if ps := l.positions(); len(ps) > 0 {
		l.sec, l.row = ps[0][0], ps[0][1]
	}
}

// move moves the cursor by delta entries, across sections.
func (l *sectionList) move(delta int) {
	ps := l.positions()
	if len(ps) == 0 {
		return
	}
	cur := 0
	for i, p := range ps {
		if p[0] == l.sec && p[1] == l.row {
			cur = i
		}
	}
	next := max(0, min(len(ps)-1, cur+delta))
	l.sec, l.row = ps[next][0], ps[next][1]
	l.moved = true
}

// jump moves to the first entry of the next (dir 1) or previous (dir -1) section that has any,
// wrapping around.
func (l *sectionList) jump(dir int) {
	n := len(l.sections)
	for i := 1; i <= n; i++ {
		si := ((l.sec+dir*i)%n + n) % n
		if len(l.sections[si].entries) > 0 {
			l.sec, l.row, l.moved = si, 0, true
			return
		}
	}
}

// navigate moves the cursor for the movement keys and reports whether msg was one.
func (l *sectionList) navigate(msg tea.KeyPressMsg) bool {
	switch {
	case key.Matches(msg, keyUp):
		l.move(-1)
	case key.Matches(msg, keyDown):
		l.move(1)
	case key.Matches(msg, keyPgUp):
		l.move(-max(1, l.height-2))
	case key.Matches(msg, keyPgDown):
		l.move(max(1, l.height-2))
	case key.Matches(msg, keyTop):
		l.move(-len(l.positions()))
	case key.Matches(msg, keyBottom):
		l.move(len(l.positions()))
	case key.Matches(msg, keyNextSection):
		l.jump(1)
	case key.Matches(msg, keyPrevSection):
		l.jump(-1)
	default:
		return false
	}
	l.follow()
	return true
}

// fill replaces a section's rows, keeping the cursor on the same entry when it is still there.
func (l *sectionList) fill(si int, rows []Row, entries []any, err error, note string) {
	s := l.sections[si]
	keep, key := false, 0
	if l.moved && l.sec == si && l.row >= 0 && l.row < len(s.table.all) {
		keep, key = true, s.table.all[l.row].Key
	}
	s.loaded, s.err, s.note = true, err, note
	if err != nil {
		rows, entries = nil, nil
	}
	s.table.SetRows(rows)
	s.entries = entries
	switch {
	case !l.moved:
		l.selectFirst()
	case keep && len(entries) == 0:
		l.selectFirst()
	case keep:
		l.row = min(l.row, len(entries)-1)
		for i, r := range rows {
			if r.Key == key {
				l.row = i
			}
		}
	}
	l.follow()
}

// listLine is one line of a sectionList; row is -1 for headings, messages and gaps.
type listLine struct {
	text     string
	sec, row int
}

func (l *sectionList) lines() []listLine {
	var out []listLine
	message := func(si int, st lipgloss.Style, text string) {
		out = append(out, listLine{text: "  " + st.Render(ansi.Truncate(text, max(10, l.width-2), "…")), sec: si, row: -1})
	}
	for si, s := range l.sections {
		if si > 0 {
			out = append(out, listLine{sec: si, row: -1})
		}
		out = append(out, listLine{text: s.heading(), sec: si, row: -1})
		if s.err != nil {
			message(si, ui.Danger, s.err.Error())
		}
		if s.note != "" {
			message(si, ui.Warn, s.note)
		}
		widths := s.table.widths()
		for ri, r := range s.table.all {
			out = append(out, listLine{text: s.table.renderLine(r.Cells, r.Styles, widths, si == l.sec && ri == l.row), sec: si, row: ri})
		}
	}
	return out
}

// follow scrolls so the selected entry is visible, along with its section's heading when it is
// the section's first entry.
func (l *sectionList) follow() {
	lines := l.lines()
	height := max(1, l.height)
	cur, heading := -1, -1
	for i, ln := range lines {
		if ln.sec == l.sec && ln.row == -1 && heading == -1 && ln.text != "" {
			heading = i
		}
		if ln.sec == l.sec && ln.row == l.row && l.row >= 0 {
			cur = i
		}
	}
	if cur == -1 {
		l.offset = 0
		return
	}
	top := cur
	if l.row == 0 && heading >= 0 && cur-heading < height {
		top = heading
	}
	if top < l.offset {
		l.offset = top
	}
	if cur >= l.offset+height {
		l.offset = cur - height + 1
	}
	l.offset = max(0, min(l.offset, len(lines)-height))
}

func (l *sectionList) View() string {
	lines := l.lines()
	end := min(len(lines), l.offset+max(1, l.height))
	texts := make([]string, 0, end-l.offset)
	for _, ln := range lines[min(l.offset, end):end] {
		texts = append(texts, ln.text)
	}
	return strings.Join(texts, "\n")
}
